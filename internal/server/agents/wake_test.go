package agents

import (
	"testing"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// TestAgentTaskWaitParsing 验证长轮询等待参数：缺省、非法和负值按不等待处理，超过上限时收敛。
func TestAgentTaskWaitParsing(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", 0}, {"abc", 0}, {"-5", 0}, {"0", 0}, {"25", 25 * time.Second}, {" 30 ", 30 * time.Second}, {"999", maxAgentTaskWait},
	} {
		if got := agentTaskWait(tc.raw); got != tc.want {
			t.Errorf("agentTaskWait(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// TestNotifyAgentTaskOnlyWakesImmediate 验证按任务下发方式决定是否唤醒长轮询：
// 即时任务入队后立即唤醒该节点的等待者；后台任务不唤醒，等 Agent 的轮询周期自然领取。
func TestNotifyAgentTaskOnlyWakesImmediate(t *testing.T) {
	s := New(nil, nil, nil, nil)
	nodeID := "agent_dispatch"
	wakes := s.taskWake
	wake := wakes.subscribe(nodeID)
	defer wakes.unsubscribe(nodeID, wake)

	background := storage.AgentTask{NodeID: nodeID, Dispatch: types.AgentTaskDispatchBackground}
	s.NotifyTask(background)
	select {
	case <-wake:
		t.Fatal("background task woke the long poll")
	default:
	}

	immediate := storage.AgentTask{NodeID: nodeID, Dispatch: types.AgentTaskDispatchImmediate}
	s.NotifyTask(immediate)
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("immediate task did not wake the long poll")
	}
}
