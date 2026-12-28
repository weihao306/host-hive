// Package pending 提供控制中心各功能共用的 Agent 挂起请求登记表：控制台请求只登记在
// 控制中心内存，通过任务长轮询的唤醒信号让 Agent 立即拉取，Agent 执行后回报结果，
// 结果转交给等待中的控制台请求。请求超时自动作废、不产生任务记录、主数据库不留副本。
// 功能模块只提供各自的请求与结果类型、批量上限和回报内容的语义解释；登记、过期清理、
// 下发、回报投递、等待与关闭的生命周期只在这里实现一次。
//
// 唤醒信号可能落在 Agent 相邻两次领取之间的空隙而被丢弃（没有等待者时 notify 直接
// 丢信号），请求因此可能滞留到长轮询自然超时；等待期间按 RepulseInterval 周期性
// 再唤醒，保证请求在截止前被领取。
package pending

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sort"
	"sync"
	"time"
)

// DefaultWait 是各条 pull channel 共用的等待 Agent 回报上限，超时返回 ErrTimeout。
// 它必须大于功能侧单次执行的最长耗时（如告警邮件测试发送的 email.SendTimeout），
// 让请求总能在节点上完成后再超时。
const DefaultWait = 20 * time.Second

// defaultRepulseInterval 是等待回报期间周期性再唤醒的默认间隔：首次唤醒可能落在
// Agent 相邻两次领取之间的空隙而丢失，按该间隔再唤醒保证请求在截止前被领取。
const defaultRepulseInterval = 5 * time.Second

// ErrTimeout 表示 Agent 未在等待窗口内回报；ErrCanceled 表示客户端放弃了请求；
// ErrClosed 表示登记表已关闭。三者的文案都可以由功能侧直接写给浏览器。
var (
	ErrTimeout  = errors.New("节点未响应，请确认 Agent 在线后重试")
	ErrCanceled = errors.New("请求已取消")
	ErrClosed   = errors.New("服务已退出")
)

// Options 配置一条登记表。
type Options[Res any] struct {
	// ListLimit 是单次拉取返回的请求数上限，超出的请求等待下一轮拉取；0 表示不设上限。
	ListLimit int
	// Claimed 为 true 时请求被领取后不再重复下发，且未领取的回报被忽略，用于有副作用
	// 的请求；为 false 时允许重复下发，用于幂等的读取或开关。
	Claimed bool
	// ResultID 从回报中提取请求 ID（必须提供），Deliver 用它匹配等待中的请求。
	ResultID func(Res) string
	// Wake 唤醒该节点正在长轮询的 Agent，让它立即拉取（未接线时可为 nil）。
	Wake func(nodeID string)
	// RepulseInterval 是等待回报期间周期性再唤醒的间隔；未设置或非正数时取
	// defaultRepulseInterval。唤醒信号可能在 Agent 两次领取之间的空隙丢失，
	// 再唤醒保证请求在截止前被领取，而不是滞留到长轮询自然超时。
	RepulseInterval time.Duration
}

// entry 是一条进行中的请求；result 有界一条，发送不会阻塞；closed 只由 Close 关闭。
type entry[Req, Res any] struct {
	request  Req
	nodeID   string
	deadline time.Time
	claimed  bool
	result   chan Res
	closed   chan struct{}
}

// Store 是挂起请求登记表与等待流程的共用实现，可并发使用。
type Store[Req, Res any] struct {
	opts Options[Res]

	mu     sync.Mutex
	items  map[string]*entry[Req, Res]
	closed bool
}

// NewStore 按配置创建登记表。
func NewStore[Req, Res any](opts Options[Res]) *Store[Req, Res] {
	return &Store[Req, Res]{opts: opts}
}

// NewID 生成一次 req_<8 随机字节 hex> 请求 ID，各条 pull channel 同格式。
func NewID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errors.New("无法生成请求")
	}
	return "req_" + hex.EncodeToString(raw[:]), nil
}

// Do 登记请求、唤醒 Agent 立即拉取，并等待结果：Agent 回报时返回该结果，
// 超时返回 ErrTimeout，客户端放弃返回 ErrCanceled，登记表关闭返回 ErrClosed；
// 无论哪种结束都会移除登记。结果内容是否成功由功能侧解释。wait <= 0 时用 DefaultWait。
// 等待期间按 RepulseInterval 周期性再唤醒：首次唤醒可能落在 Agent 相邻两次领取
// 之间的空隙而丢失，再唤醒保证请求在截止前被领取，而不是滞留到长轮询自然超时。
func (s *Store[Req, Res]) Do(ctx context.Context, nodeID, id string, request Req, wait time.Duration) (Res, error) {
	var zero Res
	pendingEntry, err := s.register(nodeID, id, request, wait)
	if err != nil {
		return zero, err
	}
	defer s.remove(id, pendingEntry)
	timer := time.NewTimer(time.Until(pendingEntry.deadline))
	defer timer.Stop()
	repulse := time.NewTicker(s.repulseInterval())
	defer repulse.Stop()
	for {
		select {
		case result := <-pendingEntry.result:
			return result, nil
		case <-pendingEntry.closed:
			return zero, ErrClosed
		case <-timer.C:
			return zero, ErrTimeout
		case <-ctx.Done():
			return zero, ErrCanceled
		case <-repulse.C:
			if s.opts.Wake != nil {
				s.opts.Wake(nodeID)
			}
		}
	}
}

// repulseInterval 返回等待期间的再唤醒间隔，未配置或非正数时取默认值。
func (s *Store[Req, Res]) repulseInterval() time.Duration {
	if s.opts.RepulseInterval > 0 {
		return s.opts.RepulseInterval
	}
	return defaultRepulseInterval
}

// Push 登记请求并唤醒 Agent，不等待回报（适合幂等的开关类请求：重复下发与重复回报都安全）。
func (s *Store[Req, Res]) Push(nodeID, id string, request Req, wait time.Duration) error {
	_, err := s.register(nodeID, id, request, wait)
	return err
}

// register 以有效等待时长登记请求，顺带丢弃已过期的登记，避免 Agent 离线时登记表膨胀；
// 已关闭时返回 ErrClosed。唤醒在锁外执行，唤醒回调不会触碰登记表本身。
func (s *Store[Req, Res]) register(nodeID, id string, request Req, wait time.Duration) (*entry[Req, Res], error) {
	if wait <= 0 {
		wait = DefaultWait
	}
	pendingEntry := &entry[Req, Res]{
		request:  request,
		nodeID:   nodeID,
		deadline: time.Now().Add(wait),
		result:   make(chan Res, 1),
		closed:   make(chan struct{}),
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil, ErrClosed
	}
	if s.items == nil {
		s.items = make(map[string]*entry[Req, Res])
	}
	now := time.Now()
	for key, pending := range s.items {
		if !pending.deadline.After(now) {
			delete(s.items, key)
		}
	}
	s.items[id] = pendingEntry
	s.mu.Unlock()
	if s.opts.Wake != nil {
		s.opts.Wake(nodeID)
	}
	return pendingEntry, nil
}

// remove 删除登记；只删除仍然指向同一个请求的登记，避免迟到的清理误删同 ID 的新登记。
func (s *Store[Req, Res]) remove(id string, pendingEntry *entry[Req, Res]) {
	s.mu.Lock()
	if s.items[id] == pendingEntry {
		delete(s.items, id)
	}
	s.mu.Unlock()
}

// Item 是一条待下发的请求；Remaining 是等待方还会等待这条请求的时间，
// 供功能侧把它写入请求载荷，让 Agent 限制自身耗时并留出回报时间。
type Item[Req any] struct {
	Request   Req
	Remaining time.Duration
}

// Pending 返回该节点按到期时间升序排列的有效请求，按 ListLimit 截断；顺带丢弃已过期的
// 登记。Claimed 模式下被返回的请求标记为已领取，不再重复下发。
func (s *Store[Req, Res]) Pending(nodeID string) []Item[Req] {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	matched := make([]*entry[Req, Res], 0)
	for id, pending := range s.items {
		if !pending.deadline.After(now) {
			delete(s.items, id)
			continue
		}
		if pending.nodeID != nodeID || (s.opts.Claimed && pending.claimed) {
			continue
		}
		matched = append(matched, pending)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].deadline.Before(matched[j].deadline) })
	if s.opts.ListLimit > 0 && len(matched) > s.opts.ListLimit {
		matched = matched[:s.opts.ListLimit]
	}
	items := make([]Item[Req], 0, len(matched))
	for _, pending := range matched {
		pending.claimed = true
		items = append(items, Item[Req]{Request: pending.request, Remaining: pending.deadline.Sub(now)})
	}
	return items
}

// Deliver 把回报逐条转交给等待中的请求；未知 ID、属于其他节点、已过期，
// 以及 Claimed 模式下未被领取的回报都被忽略。
func (s *Store[Req, Res]) Deliver(nodeID string, results []Res) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for _, result := range results {
		id := s.opts.ResultID(result)
		pending, ok := s.items[id]
		if !ok || pending.nodeID != nodeID {
			continue
		}
		if s.opts.Claimed && (!pending.claimed || !pending.deadline.After(now)) {
			continue
		}
		delete(s.items, id)
		// result 有界一条，且该登记刚被移除，最多只会发送一次，不会阻塞。
		pending.result <- result
	}
}

// Close 停止接受新请求，并以 ErrClosed 中断所有等待中的请求。
func (s *Store[Req, Res]) Close() {
	s.mu.Lock()
	s.closed = true
	entries := make([]*entry[Req, Res], 0, len(s.items))
	for id, pending := range s.items {
		delete(s.items, id)
		entries = append(entries, pending)
	}
	s.mu.Unlock()
	for _, pending := range entries {
		close(pending.closed)
	}
}
