// 本文件是防火墙功能对共用挂起请求登记表的接线：请求与结果类型、批量上限、
// 有副作用请求的 claimed 语义与惰性创建。登记、下发、回报投递与超时的通用行为
// 在 internal/server/pending。
package firewall

import (
	"host-hive/internal/server/pending"
	"host-hive/pkg/types"
)

// maxAgentFirewallBatch 是单次拉取/回报的请求列表长度上限（与监控、证书文件、
// 告警邮件通道同形；超出的请求等待下一轮拉取）。
const maxAgentFirewallBatch = 5

// firewallRequests 返回内存中的请求登记簿（惰性创建，直接构造 Handler 的测试
// 也可用）。防火墙请求会在目标节点上产生副作用（修改 firewalld 规则），因此
// 启用 claimed：被领取后不再重复下发，未领取的回报被忽略。
func (s *Handler) firewallRequests() *pending.Store[types.AgentFirewallRequest, types.AgentFirewallResult] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fw == nil {
		s.fw = pending.NewStore[types.AgentFirewallRequest, types.AgentFirewallResult](pending.Options[types.AgentFirewallResult]{
			ListLimit: maxAgentFirewallBatch,
			Claimed:   true,
			ResultID:  func(result types.AgentFirewallResult) string { return result.ID },
			Wake:      s.wakeNode,
		})
	}
	return s.fw
}

// Close 关闭登记簿，以「服务已退出」中断仍在等待 Agent 回报的控制台请求。
func (s *Handler) Close() {
	if s.fw != nil {
		s.fw.Close()
	}
}
