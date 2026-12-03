// 本文件是 Agent 节点的告警邮件 pull channel：配置行与测试记录保存在节点
// 自己的 SQLite 数据库里，控制中心对 Agent 节点的每一次配置读写、测试与记录
// 查询都通过「登记请求 + 唤醒任务长轮询 + Agent 拉取执行后回报」的方式在
// 目标节点上完成，与监控历史、证书文件的读取通道完全同形：请求只存在于
// 控制中心内存、超时自动作废、不产生任务记录，中心主数据库不留任何副本。
package alertemail

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/pkg/types"
)

// defaultAgentAlertEmailWait 是等待 Agent 回报告警邮件请求结果的上限，超时
// 返回 504。必须大于 email.SendTimeout（15 秒），测试发送才能在节点上完成。
const defaultAgentAlertEmailWait = 20 * time.Second

// maxAgentAlertEmailBatch 是单次拉取/回报的请求列表长度上限（与监控、证书
// 文件通道同形；超出的请求等待下一轮拉取）。
const maxAgentAlertEmailBatch = 5

// agentAlertEmailRequest 是一条等待 Agent 回报的内存请求。
type agentAlertEmailRequest struct {
	request  types.AgentAlertEmailRequest
	nodeID   string
	deadline time.Time
	claimed  bool
	result   chan types.AgentAlertEmailResult
}

// apiFailure 是一条可直接写给客户端的错误（状态码与文案），由 pull channel
// 的失败路径产生。
type apiFailure struct {
	status int
	text   string
}

func (f *apiFailure) write(c *gin.Context) {
	c.JSON(f.status, gin.H{"error": f.text})
}

// agentAlertEmailRequests 返回内存中的请求登记簿（惰性创建，直接构造 Handler
// 的测试也可用）。
func (s *Handler) agentAlertEmailRequests() map[string]*agentAlertEmailRequest {
	s.alertMu.Lock()
	defer s.alertMu.Unlock()
	if s.alerts == nil {
		s.alerts = map[string]*agentAlertEmailRequest{}
	}
	return s.alerts
}

// newAgentAlertEmailID 生成一次 req_<8 random bytes hex> 请求 ID，与监控、
// 证书文件通道同格式。
func newAgentAlertEmailID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errors.New("无法生成告警邮件请求")
	}
	return "req_" + hex.EncodeToString(raw[:]), nil
}

// requestAgentAlertEmail 向 Agent 节点下发一次告警邮件请求并等待回报：
// 超时未回报返回 504「节点未响应」；节点回报 ok=false 时以 502 携带该节点
// 给出的原因返回。
func (s *Handler) requestAgentAlertEmail(c *gin.Context, node types.Node, request types.AgentAlertEmailRequest) (*types.AgentAlertEmailResult, *apiFailure) {
	id, err := newAgentAlertEmailID()
	if err != nil {
		return nil, &apiFailure{http.StatusInternalServerError, err.Error()}
	}
	wait := s.Wait
	if wait <= 0 {
		wait = defaultAgentAlertEmailWait
	}
	request.ID = id
	entry := &agentAlertEmailRequest{
		request:  request,
		nodeID:   node.ID,
		deadline: time.Now().Add(wait),
		result:   make(chan types.AgentAlertEmailResult, 1),
	}
	registry := s.agentAlertEmailRequests()
	s.alertMu.Lock()
	// 顺带清理已过期的请求，避免 Agent 离线时 registration 膨胀（同监控通道）。
	now := time.Now()
	for key, pending := range registry {
		if pending.deadline.Before(now) {
			delete(registry, key)
		}
	}
	registry[id] = entry
	s.alertMu.Unlock()
	s.wakeNode(node.ID)
	defer func() {
		s.alertMu.Lock()
		delete(registry, id)
		s.alertMu.Unlock()
	}()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case result := <-entry.result:
		if !result.OK {
			message := strings.TrimSpace(result.Error)
			if message == "" {
				message = "该节点未能完成此操作"
			}
			return nil, &apiFailure{http.StatusBadGateway, message}
		}
		return &result, nil
	case <-timer.C:
		return nil, &apiFailure{http.StatusGatewayTimeout, "节点未响应，请确认 Agent 在线后重试"}
	case <-c.Request.Context().Done():
		return nil, &apiFailure{http.StatusGatewayTimeout, "请求已取消"}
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
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	settings, err := s.store.GetAlertEmailSettings(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取告警邮件开关"})
		return
	}
	registry := s.agentAlertEmailRequests()
	matched := make([]*agentAlertEmailRequest, 0)
	s.alertMu.Lock()
	now := time.Now()
	for id, request := range registry {
		if !request.deadline.After(now) {
			delete(registry, id)
			continue
		}
		if request.nodeID == nodeID && !request.claimed {
			matched = append(matched, request)
		}
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].deadline.Before(matched[j].deadline)
	})
	pending := make([]types.AgentAlertEmailRequest, 0, min(len(matched), maxAgentAlertEmailBatch))
	for _, entry := range matched {
		if len(pending) == maxAgentAlertEmailBatch {
			break
		}
		remaining := time.Until(entry.deadline).Milliseconds()
		if remaining <= 0 {
			continue
		}
		entry.claimed = true
		request := entry.request
		request.RemainingMillis = &remaining
		pending = append(pending, request)
	}
	s.alertMu.Unlock()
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
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var body struct {
		Results []types.AgentAlertEmailResult `json:"results"`
	}
	if c.ShouldBindJSON(&body) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid alert email report"})
		return
	}
	if len(body.Results) > maxAgentAlertEmailBatch {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many alert email results"})
		return
	}
	registry := s.agentAlertEmailRequests()
	s.alertMu.Lock()
	now := time.Now()
	for _, result := range body.Results {
		pending, ok := registry[result.ID]
		if !ok || pending.nodeID != nodeID || !pending.claimed || !pending.deadline.After(now) {
			continue
		}
		delete(registry, result.ID)
		// result channel 有界一条，发送不会阻塞（同证书文件交付）。
		pending.result <- result
	}
	s.alertMu.Unlock()
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentAlertEmailsReportRequest struct {
	Results []types.AgentAlertEmailResult `json:"results"`
} // @name server.agentAlertEmailsReportRequest
