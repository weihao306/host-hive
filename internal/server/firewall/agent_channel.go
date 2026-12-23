// 本文件是 Agent 节点的防火墙 pull channel：防火墙规则只保存在目标节点的
// firewalld 里，控制中心对 Agent 节点的每一次状态读取与规则变更都通过
// 「登记请求 + 唤醒任务长轮询 + Agent 拉取执行后回报」的方式在目标节点上完成，
// 与监控历史、告警邮件的读取通道完全同形：请求只存在于控制中心内存、超时自动
// 作废、不产生任务记录，中心主数据库不留任何副本。
// 等待与登记流程见 internal/server/pending，登记簿接线见 pending_store.go。
package firewall

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// ListAgentFirewall 返回 Agent 需要执行的防火墙请求。
//
// @Summary Agent 拉取防火墙请求
// @Description 返回凭据所属节点待执行的防火墙请求及剩余等待毫秒数。Agent 在任务长轮询返回后拉取，在节点本地 firewalld 上执行并逐条回报。防火墙请求有副作用：被领取后不再重复下发，未领取的回报被忽略。请求只存在于控制中心内存，超时作废，不产生任务记录。单次最多 5 条。需要节点令牌。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentFirewallListResponse "待执行的防火墙请求列表"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/firewall [get]
func (s *Handler) ListAgentFirewall(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	items := s.firewallRequests().Pending(nodeID)
	requests := make([]types.AgentFirewallRequest, 0, len(items))
	for _, item := range items {
		remaining := item.Remaining.Milliseconds()
		if remaining <= 0 {
			continue
		}
		request := item.Request
		request.RemainingMillis = remaining
		requests = append(requests, request)
	}
	c.JSON(http.StatusOK, agentFirewallListResponse{Requests: requests})
}

type agentFirewallListResponse struct {
	Requests []types.AgentFirewallRequest `json:"requests"`
} // @name server.agentFirewallListResponse

// ReportAgentFirewall 接收 Agent 在本节点 firewalld 上执行请求后的回报。
//
// @Summary Agent 上报防火墙结果
// @Description Agent 在节点本地执行防火墙请求后回报结果：成功时携带变更后的最新状态，失败时携带错误说明与建议状态码；控制中心把结果交给等待中的控制台请求，内存中转，主数据库不留副本。未知、未领取或已过期的 id 被忽略；只有凭据所属节点的请求可以被满足。单批最多 5 条。需要节点令牌。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentFirewallReportRequest true "防火墙结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的结果列表或超出数量限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/firewall [put]
func (s *Handler) ReportAgentFirewall(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	var body agentFirewallReportRequest
	if !respond.ReadJSON(c, &body) {
		return
	}
	if len(body.Results) > maxAgentFirewallBatch {
		respond.Error(c, http.StatusBadRequest, "too many firewall results")
		return
	}
	s.firewallRequests().Deliver(nodeID, body.Results)
	c.JSON(http.StatusOK, apiStatus{Status: "ok"})
}

type agentFirewallReportRequest struct {
	Results []types.AgentFirewallResult `json:"results"`
} // @name server.agentFirewallReportRequest
