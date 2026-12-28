// firewall_state.go 实现 Agent 本地防火墙状态的观测、查询与持久化：启动时用
// 本地数据库的最新记录播种进程内观测并立即采集一次，之后每 30 秒用 DetectState
// 探测 firewalld 运行状态并发布为最新观测；启停确认也发布观测。周期采样在探测
// 前捕获观测序号，探测期间出现更新的确认时不再覆盖；单个后台写入流程按观测
// 顺序合并持久化到 SQLite，数据库被阻塞时有限重试后丢弃并记录，不阻塞确认
// 路径。控制台查询直接读最新观测而不执行系统命令；控制中心不保存 Agent 状态副本。
package agent

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"host-hive/internal/storage"
	systemfirewall "host-hive/internal/system/firewall"
	"host-hive/pkg/types"
)

const (
	// firewallStateSyncInterval 是防火墙状态定时采集的周期。
	firewallStateSyncInterval = 30 * time.Second
	// firewallStateMaxAge 是防火墙状态的最大有效期：超过此时间视为过期。
	firewallStateMaxAge = 60 * time.Second
	// firewallPersistRetries 是后台写入失败时的尝试次数（含首次）；超过后丢弃
	// 该观测并记录错误，下一次发布或周期采样会重新覆盖。
	firewallPersistRetries = 3
	// firewallPersistRetryBackoff 是相邻两次写入尝试之间的等待基数。
	firewallPersistRetryBackoff = 500 * time.Millisecond
	// firewallPersistTimeout 是单次数据库写入的超时。
	firewallPersistTimeout = 5 * time.Second
)

// firewallObservation 是一次进程内状态观测：最新状态的唯一来源，后台写入按
// 观测顺序（seq）合并持久化，较旧的观测不会覆盖较新的确认。
type firewallObservation struct {
	state      string
	observedAt time.Time
	lastError  string
	seq        uint64
}

// firewallDetector 是探测 firewalld 运行状态的窄接口：SyncState 只依赖
// DetectState，测试注入阻塞或失败的探测器验证探测与确认交错时的观测顺序。
type firewallDetector interface {
	DetectState(ctx context.Context) (string, error)
}

// AgentFirewallState 管理 Agent 本地防火墙状态的观测、查询与持久化。
type AgentFirewallState struct {
	nodeID string
	store  *storage.Store
	api    firewallDetector

	mu           sync.Mutex
	latest       *firewallObservation
	seq          uint64
	persistedSeq uint64
	persistWake  chan struct{}
}

// NewAgentFirewallState 创建防火墙状态管理器。
func NewAgentFirewallState(nodeID string, store *storage.Store) *AgentFirewallState {
	return &AgentFirewallState{
		nodeID:      nodeID,
		store:       store,
		api:         systemfirewall.NewClient(),
		persistWake: make(chan struct{}, 1),
	}
}

// PublishObservation 发布一次状态观测：成为进程内最新观测并唤醒后台写入。
// 启停确认与周期采样都走这一入口，写入按观测顺序合并，不直接写数据库。
func (a *AgentFirewallState) PublishObservation(state, lastError string) {
	a.mu.Lock()
	a.seq++
	a.latest = &firewallObservation{state: state, observedAt: time.Now(), lastError: lastError, seq: a.seq}
	a.mu.Unlock()
	select {
	case a.persistWake <- struct{}{}:
	default:
	}
}

// SyncState 探测当前 firewalld 运行状态并发布为最新观测。只探测运行状态，
// 不读取区域与规则：规则不进缓存，页面加载后以 view=rules 实时读取。观测
// 序号在探测之前捕获：探测期间启停确认发布了更新的观测时，探测结果不再
// 覆盖它，避免重叠采样把已确认的状态改回旧值。
func (a *AgentFirewallState) SyncState(ctx context.Context) error {
	gen := a.observationSeq()
	state, err := a.api.DetectState(ctx)
	if err != nil {
		// 检测失败时发布 unavailable 观测并记录错误信息。
		a.publishIfUnchanged(gen, types.FirewallStateUnavailable, err.Error())
		return err
	}
	a.publishIfUnchanged(gen, state, "")
	return nil
}

// observationSeq 读取当前观测序号。
func (a *AgentFirewallState) observationSeq() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.seq
}

// publishIfUnchanged 只在探测期间没有更新的观测发布（序号仍为 gen）时发布
// 该观测：比较与序号推进在同一次加锁内完成，避免周期采样的探测结果覆盖
// 探测期间确认的更新状态；已有更新观测时丢弃本次结果，由下一次周期采样
// 接管。返回是否发布。
func (a *AgentFirewallState) publishIfUnchanged(gen uint64, state, lastError string) bool {
	a.mu.Lock()
	if a.seq != gen {
		a.mu.Unlock()
		return false
	}
	a.seq++
	a.latest = &firewallObservation{state: state, observedAt: time.Now(), lastError: lastError, seq: a.seq}
	a.mu.Unlock()
	select {
	case a.persistWake <- struct{}{}:
	default:
	}
	return true
}

// seedFromStore 用本地数据库的最新记录播种进程内观测：启动时在第一次采样
// 完成前，查询仍能返回最近已知状态。进程内已有观测时不覆盖。
func (a *AgentFirewallState) seedFromStore(ctx context.Context) {
	state, err := a.store.GetFirewallState(ctx, a.nodeID)
	if err != nil || state == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.latest != nil {
		return
	}
	a.seq++
	a.latest = &firewallObservation{state: state.State, observedAt: state.ObservedAt, lastError: state.LastError, seq: a.seq}
}

// GetState 读取最新状态观测：优先进程内观测（含启停确认），其次本地数据库。
// 状态已过期或不存在时返回错误，调用方据此回退实时检测。
func (a *AgentFirewallState) GetState(ctx context.Context) (*storage.FirewallState, error) {
	a.mu.Lock()
	obs := a.latest
	a.mu.Unlock()
	if obs != nil && time.Since(obs.observedAt) <= firewallStateMaxAge {
		return a.observationToState(obs), nil
	}
	state, err := a.store.GetFirewallState(ctx, a.nodeID)
	if err != nil {
		return nil, fmt.Errorf("读取防火墙状态失败: %w", err)
	}
	if state == nil {
		return nil, fmt.Errorf("防火墙状态尚未采集，请稍后重试")
	}
	if !storage.IsFirewallStateFresh(state, firewallStateMaxAge) {
		return nil, fmt.Errorf("防火墙状态已过期（采集于 %s），请检查 Agent 是否正常运行", state.ObservedAt.Format(time.RFC3339))
	}
	return state, nil
}

// ObserveState 读取最新状态观测，同时返回它是否仍然新鲜。与 GetState 不同，
// 过期观测不算错误：调用方据此决定按「待刷新」展示还是回退实时检测。没有观测
// 或数据库读取失败时返回错误。
func (a *AgentFirewallState) ObserveState(ctx context.Context) (*storage.FirewallState, bool, error) {
	a.mu.Lock()
	obs := a.latest
	a.mu.Unlock()
	if obs != nil {
		return a.observationToState(obs), time.Since(obs.observedAt) <= firewallStateMaxAge, nil
	}
	state, err := a.store.GetFirewallState(ctx, a.nodeID)
	if err != nil {
		return nil, false, fmt.Errorf("读取防火墙状态失败: %w", err)
	}
	if state == nil {
		return nil, false, fmt.Errorf("防火墙状态尚未采集，请稍后重试")
	}
	return state, storage.IsFirewallStateFresh(state, firewallStateMaxAge), nil
}

func (a *AgentFirewallState) observationToState(obs *firewallObservation) *storage.FirewallState {
	return &storage.FirewallState{NodeID: a.nodeID, State: obs.state, ObservedAt: obs.observedAt, LastError: obs.lastError}
}

// RunSyncLoop 启动防火墙状态同步循环：先用本地数据库播种最新观测，启动后台
// 写入流程，立即采集一次，之后每 30 秒探测并发布。后台写入与 HTTP 请求生命周期
// 无关，按观测顺序合并持久化。
func (a *AgentFirewallState) RunSyncLoop(ctx context.Context, logger *slog.Logger) {
	a.seedFromStore(ctx)
	go a.runPersistLoop(ctx, logger)

	// 启动时立即采集一次。
	if err := a.SyncState(ctx); err != nil {
		logger.Warn("agent firewall state initial sync failed", "error", err)
	}

	ticker := time.NewTicker(firewallStateSyncInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := a.SyncState(ctx); err != nil {
				logger.Warn("agent firewall state sync failed", "error", err)
			}
		}
	}
}

// runPersistLoop 是单个后台写入流程：按观测顺序取最新观测持久化到本地数据库。
// 写入失败时有限重试，超过后丢弃该观测并记录错误；循环不依赖 HTTP 请求，
// 数据库被阻塞时确认路径与周期采样照常工作。
func (a *AgentFirewallState) runPersistLoop(ctx context.Context, logger *slog.Logger) {
	for {
		a.mu.Lock()
		var obs *firewallObservation
		if a.latest != nil && a.latest.seq > a.persistedSeq {
			copied := *a.latest
			obs = &copied
		}
		a.mu.Unlock()
		if obs != nil {
			a.persist(ctx, obs, logger)
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-a.persistWake:
		}
	}
}

// persist 把一条观测写入本地数据库：失败时按基数退避有限重试，超过后丢弃并
// 记录错误。无论成败都推进 persistedSeq，避免同一条观测无限重试；较新的观测
// 会在下一轮循环中被取出并持久化。
func (a *AgentFirewallState) persist(ctx context.Context, obs *firewallObservation, logger *slog.Logger) {
	var writeErr error
	for attempt := 1; attempt <= firewallPersistRetries; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Duration(attempt-1) * firewallPersistRetryBackoff):
			}
		}
		writeCtx, cancel := context.WithTimeout(ctx, firewallPersistTimeout)
		writeErr = a.store.UpsertFirewallStateAt(writeCtx, a.nodeID, obs.state, obs.observedAt, obs.lastError)
		cancel()
		if writeErr == nil {
			break
		}
	}
	a.mu.Lock()
	a.persistedSeq = obs.seq
	a.mu.Unlock()
	if writeErr != nil {
		logger.Warn("agent firewall state persist failed; observation dropped, the next publish or sample will retry", "error", writeErr)
	}
}
