// 本文件是 Agent 节点的告警邮件 pull channel：配置行与测试记录保存在节点
// 自己的 SQLite 数据库里，控制中心对 Agent 节点的每一次配置读写、测试与记录
// 查询都通过「登记请求 + 唤醒任务长轮询 + Agent 拉取执行后回报」的方式在
// 目标节点上完成，与监控历史、证书文件的读取通道完全同形：请求只存在于
// 控制中心内存、超时自动作废、不产生任务记录，中心主数据库不留任何副本。
// 等待与登记流程见 internal/server/pending，登记簿接线见 pending_store.go。
package alertemail

import (
	"errors"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/pending"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// apiFailure 是一条可直接写给客户端的错误（状态码与文案），由 pull channel
// 的失败路径产生。
type apiFailure struct {
	status int
	text   string
}

func (f *apiFailure) write(c *gin.Context) {
	respond.Error(c, f.status, f.text)
}

// requestAgentAlertEmail 向 Agent 节点下发一次告警邮件请求并等待回报：
// 超时未回报返回 504「节点未响应」；节点回报 ok=false 时以 502 携带该节点
// 给出的原因返回。
func (s *Handler) requestAgentAlertEmail(c *gin.Context, node types.Node, request types.AgentAlertEmailRequest) (*types.AgentAlertEmailResult, *apiFailure) {
	id, err := pending.NewID()
	if err != nil {
		return nil, &apiFailure{http.StatusInternalServerError, err.Error()}
	}
	request.ID = id
	result, err := s.agentAlertEmailRequests().Do(c.Request.Context(), node.ID, id, request, s.Wait)
	if err != nil {
		return nil, agentAlertEmailFailure(err)
	}
	if !result.OK {
		message := strings.TrimSpace(result.Error)
		if message == "" {
			message = "该节点未能完成此操作"
		}
		return nil, &apiFailure{http.StatusBadGateway, message}
	}
	return &result, nil
}

// agentAlertEmailFailure 把登记表返回的等待错误映射为客户端响应：超时与请求
// 取消按既有约定返回 504，登记表已关闭返回 503。
func agentAlertEmailFailure(err error) *apiFailure {
	switch {
	case errors.Is(err, pending.ErrTimeout), errors.Is(err, pending.ErrCanceled):
		return &apiFailure{http.StatusGatewayTimeout, err.Error()}
	case errors.Is(err, pending.ErrClosed):
		return &apiFailure{http.StatusServiceUnavailable, err.Error()}
	default:
		return &apiFailure{http.StatusInternalServerError, err.Error()}
	}
}

// ListAgentEmails 返回 Agent 需要执行的告警邮件请求与当前开关。
//
// @Summary Agent 拉取告警邮件请求
// @Description 返回凭据所属节点待执行的告警邮件请求及剩余等待毫秒数。Agent 在任务长轮询返回后拉取，在节点本地执行并逐条回报。预留开关仅供兼容。请求只存在于控制中心内存，拉取后不重复下发，超时作废，不产生任务记录。单次最多 5 条。需要节点令牌。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentAlertEmailsListResponse "待执行的告警邮件请求与开关"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/alert-emails [get]
func (s *Handler) ListAgentEmails(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	settings, err := s.store.GetAlertEmailSettings(c.Request.Context(), nodeID)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取告警邮件开关")
		return
	}
	items := s.agentAlertEmailRequests().Pending(nodeID)
	pending := make([]types.AgentAlertEmailRequest, 0, len(items))
	for _, item := range items {
		remaining := item.Remaining.Milliseconds()
		if remaining <= 0 {
			continue
		}
		request := item.Request
		request.RemainingMillis = &remaining
		pending = append(pending, request)
	}
	c.JSON(http.StatusOK, agentAlertEmailsListResponse{Requests: pending, Settings: settings})
}

type agentAlertEmailsListResponse struct {
	Requests []types.AgentAlertEmailRequest `json:"requests"`
	Settings types.AlertEmailSettings       `json:"settings"`
} // @name server.agentAlertEmailsListResponse

// ReportAgentEmails 接收 Agent 在本节点数据库上执行请求后的回报。
//
// @Summary Agent 上报告警邮件结果
// @Description Agent 在节点本地执行告警邮件请求后回报结果；控制中心把结果交给等待中的控制台请求，内存中转，主数据库不留副本。未知、未领取或已过期的 id 被忽略；只有凭据所属节点的请求可以被满足。单批最多 5 条。需要节点令牌。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentAlertEmailsReportRequest true "告警邮件结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的结果列表或超出数量限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/alert-emails [put]
func (s *Handler) ReportAgentEmails(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	var body struct {
		Results []types.AgentAlertEmailResult `json:"results"`
	}
	if c.ShouldBindJSON(&body) != nil {
		respond.Error(c, http.StatusBadRequest, "invalid alert email report")
		return
	}
	if len(body.Results) > maxAgentAlertEmailBatch {
		respond.Error(c, http.StatusBadRequest, "too many alert email results")
		return
	}
	s.agentAlertEmailRequests().Deliver(nodeID, body.Results)
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentAlertEmailsReportRequest struct {
	Results []types.AgentAlertEmailResult `json:"results"`
} // @name server.agentAlertEmailsReportRequest
