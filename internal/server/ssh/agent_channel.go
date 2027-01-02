// 本文件是 Agent 节点的 SSH pull channel：SSH 不保存在控制中心数据库里，
// 控制中心对 Agent 节点的每一次状态读取与公钥操作都通过「登记请求 + 唤醒任务
// 长轮询 + Agent 拉取执行后回报」的方式在目标节点上完成，与防火墙、监控历史、
// 告警邮件的读取通道完全同形：请求只存在于控制中心内存、超时自动作废、
// 不产生任务记录，中心主数据库不留任何副本。
package ssh

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// ListAgentSSH 返回 Agent 需要执行的 SSH 请求。
//
// @Summary Agent 拉取 SSH 请求
// @Description 返回凭据所属节点待执行的 SSH 请求及剩余等待毫秒数。Agent 在任务长轮询返回后拉取，在节点本地执行后回报。请求有副作用：被领取后不再重复下发，未领取的回报被忽略。请求只存在于控制中心内存，超时作废，不产生任务记录。单次最多 5 条。需要节点令牌。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentSSHListResponse "待执行的 SSH 请求列表"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/ssh [get]
func (s *Handler) ListAgentSSH(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	items := s.sshRequests().Pending(nodeID)
	requests := make([]types.AgentSSHRequest, 0, len(items))
	for _, item := range items {
		remaining := item.Remaining.Milliseconds()
		if remaining <= 0 {
			continue
		}
		request := item.Request
		request.RemainingMillis = remaining
		requests = append(requests, request)
	}
	c.JSON(http.StatusOK, agentSSHListResponse{Requests: requests})
}

type agentSSHListResponse struct {
	Requests []types.AgentSSHRequest `json:"requests"`
} // @name server.agentSSHListResponse

// ReportAgentSSH 接收 Agent 在本节点上执行请求后的回报。
//
// @Summary Agent 上报 SSH 结果
// @Description Agent 在节点本地执行 SSH 请求后回报结果：成功时携带对应状态、配置、日志、账号或公钥，失败时携带错误说明与建议状态码；控制中心把结果交给等待中的控制台请求，内存中转，主数据库不留副本。未知、未领取或已过期的 id 被忽略；只有凭据所属节点的请求可以被满足。单批最多 5 条。需要节点令牌。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentSSHReportRequest true "SSH 结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的结果列表或超出数量限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/ssh [put]
func (s *Handler) ReportAgentSSH(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	var body agentSSHReportRequest
	if !respond.ReadJSON(c, &body) {
		return
	}
	if len(body.Results) > maxAgentSSHBatch {
		respond.Error(c, http.StatusBadRequest, "too many ssh results")
		return
	}
	s.sshRequests().Deliver(nodeID, body.Results)
	c.JSON(http.StatusOK, apiStatus{Status: "ok"})
}

type agentSSHReportRequest struct {
	Results []types.AgentSSHResult `json:"results"`
} // @name server.agentSSHReportRequest
