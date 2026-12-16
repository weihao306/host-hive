// 本文件是告警邮件功能对共用挂起请求登记表的接线：请求与结果类型、批量上限、
// 有副作用请求的 claimed 语义与惰性创建。登记、下发、回报投递与超时的通用行为
// 在 internal/server/pending。
package alertemail

import (
	"host-hive/internal/server/pending"
	"host-hive/pkg/types"
)

// maxAgentAlertEmailBatch 是单次拉取/回报的请求列表长度上限（与监控、证书
// 文件通道同形；超出的请求等待下一轮拉取）。
const maxAgentAlertEmailBatch = 5

// agentAlertEmailRequests 返回内存中的请求登记簿（惰性创建，直接构造 Handler
// 的测试也可用）。告警邮件的请求会在目标节点上产生副作用（写入、测试发送），
// 因此启用 claimed：被领取后不再重复下发，未领取的回报被忽略。
func (s *Handler) agentAlertEmailRequests() *pending.Store[types.AgentAlertEmailRequest, types.AgentAlertEmailResult] {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if s.alerts == nil {
		s.alerts = pending.NewStore[types.AgentAlertEmailRequest, types.AgentAlertEmailResult](pending.Options[types.AgentAlertEmailResult]{
			ListLimit: maxAgentAlertEmailBatch,
			Claimed:   true,
			ResultID:  func(result types.AgentAlertEmailResult) string { return result.ID },
			Wake:      s.wakeNode,
		})
	}
	return s.alerts
}

// Close 关闭登记簿，以「服务已退出」中断仍在等待 Agent 回报的控制台请求。
func (s *Handler) Close() {
	if s.alerts != nil {
		s.alerts.Close()
	}
}
