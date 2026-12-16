// 本文件是证书文件功能对共用挂起请求登记表的接线：请求与结果类型、批量上限与
// 惰性创建。登记、下发、回报投递与超时的通用行为在 internal/server/pending。
package ssl

import (
	"host-hive/internal/server/pending"
	"host-hive/pkg/types"
)

// maxAgentSSLFileBatch 是单次拉取/回报列表长度上限；证书页一次只会等待一个文件，
// 50 与其余 pull channel 保持同一量级。
const maxAgentSSLFileBatch = 50

// sslFileRequests 返回证书文件读取请求的登记簿（惰性创建，测试中直接构造 Handler
// 也可用）。读取是幂等的：不加 claimed，重复拉取和重复回报都安全。
func (s *Handler) sslFileRequests() *pending.Store[types.AgentSSLFileRequest, types.AgentSSLFileResult] {
	s.sslFileMu.Lock()
	defer s.sslFileMu.Unlock()
	if s.sslFiles == nil {
		s.sslFiles = pending.NewStore[types.AgentSSLFileRequest, types.AgentSSLFileResult](pending.Options[types.AgentSSLFileResult]{
			ListLimit: maxAgentSSLFileBatch,
			ResultID:  func(result types.AgentSSLFileResult) string { return result.ID },
			Wake:      s.wakeNode,
		})
	}
	return s.sslFiles
}

// Close 关闭登记簿，以「服务已退出」中断仍在等待 Agent 回报的证书文件请求。
func (s *Handler) Close() {
	if s.sslFiles != nil {
		s.sslFiles.Close()
	}
}
