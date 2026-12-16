// 本文件是监控功能对共用挂起请求登记表的接线：请求与结果类型、批量上限与惰性
// 创建。登记、下发、回报投递与超时的通用行为在 internal/server/pending。
package monitoring

import (
	"host-hive/internal/server/pending"
	"host-hive/pkg/types"
)

// maxAgentMonitoringBatch 是单次拉取/回报列表长度上限（五个监控路由共用 kinds，
// 同证书文件通道）。
const maxAgentMonitoringBatch = 5

// monitoringRequests 返回监控 pull channel 的登记簿（惰性创建，测试中直接构造
// Handler 也可用）。监控请求都是幂等读取或开关：不加 claimed，重复拉取和重复回报都安全。
func (s *Handler) monitoringRequests() *pending.Store[types.AgentMonitoringRequest, types.AgentMonitoringResult] {
	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	if s.monitors == nil {
		s.monitors = pending.NewStore[types.AgentMonitoringRequest, types.AgentMonitoringResult](pending.Options[types.AgentMonitoringResult]{
			ListLimit: maxAgentMonitoringBatch,
			ResultID:  func(result types.AgentMonitoringResult) string { return result.ID },
			Wake:      s.wakeNode,
		})
	}
	return s.monitors
}

// Close 关闭登记簿，以「服务已退出」中断仍在等待 Agent 回报的控制台请求。
func (s *Handler) Close() {
	if s.monitors != nil {
		s.monitors.Close()
	}
}
