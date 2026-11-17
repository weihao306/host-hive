package agents

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// maxAgentTaskWait 是任务长轮询允许的最长等待时间；留出余量避免被常见反向代理的 60 秒读超时截断。
const maxAgentTaskWait = 55 * time.Second

// agentTaskWake 登记正在长轮询等待任务的 Agent 请求：任务入队后立即唤醒对应节点的等待者，
// 管理员不必等到 Agent 的下一个心跳周期才看到网站变更结果。
// 没有等待者时唤醒信号直接丢弃；Agent 的长轮询本身会超时重发，因此不会永久错过任务。
type agentTaskWake struct {
	mu      sync.Mutex
	waiters map[string][]chan struct{}
}

func newAgentTaskWake() *agentTaskWake {
	return &agentTaskWake{waiters: make(map[string][]chan struct{})}
}

// subscribe 返回一个在该节点有新任务入队时被关闭的通道；调用方退出前必须 unsubscribe。
func (w *agentTaskWake) subscribe(nodeID string) chan struct{} {
	wake := make(chan struct{})
	w.mu.Lock()
	w.waiters[nodeID] = append(w.waiters[nodeID], wake)
	w.mu.Unlock()
	return wake
}

func (w *agentTaskWake) unsubscribe(nodeID string, wake chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	pending := w.waiters[nodeID]
	for index, candidate := range pending {
		if candidate == wake {
			pending = append(pending[:index], pending[index+1:]...)
			break
		}
	}
	if len(pending) == 0 {
		delete(w.waiters, nodeID)
		return
	}
	w.waiters[nodeID] = pending
}

// notify 唤醒该节点的全部等待请求；通道只关闭不写入，因此重复唤醒是安全的。
func (w *agentTaskWake) notify(nodeID string) {
	w.mu.Lock()
	pending := w.waiters[nodeID]
	delete(w.waiters, nodeID)
	w.mu.Unlock()
	for _, wake := range pending {
		close(wake)
	}
}

// WakeNode 在任务成功入队后调用，让正在长轮询的 Agent 立刻领取任务。
func (s *Handler) WakeNode(nodeID string) {
	if s.taskWake == nil {
		return
	}
	s.taskWake.notify(nodeID)
}

// NotifyTask 按任务的下发方式唤醒长轮询中的 Agent：
// 即时任务入队后立即领取；后台任务不唤醒，随 Agent 的长轮询周期自然领取，
// 结果由 Agent 自动上报到任务记录；定时任务在调度能力实现前不会入队，
// 到期唤醒由未来的调度器负责。
func (s *Handler) NotifyTask(task storage.AgentTask) {
	if task.Dispatch == "" || task.Dispatch == types.AgentTaskDispatchImmediate {
		s.WakeNode(task.NodeID)
	}
}

// agentTaskWait 解析长轮询等待时长 ?wait=<秒>；缺省、非法或负值按不等待处理，超过上限时收敛到上限。
func agentTaskWait(raw string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || seconds <= 0 {
		return 0
	}
	return min(time.Duration(seconds)*time.Second, maxAgentTaskWait)
}

// PendingPolls returns the number of pending task polls for a node.
// The registry remains owned by this feature; callers receive only a snapshot.
func (s *Handler) PendingPolls(nodeID string) int {
	s.taskWake.mu.Lock()
	defer s.taskWake.mu.Unlock()
	return len(s.taskWake.waiters[nodeID])
}
