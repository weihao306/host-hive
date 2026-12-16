package monitoring

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/pending"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// Agent 节点的监控历史保存在节点自身 metrics database：所有控制台监控
// 路由对 Agent 节点通过「下发请求 + 唤醒任务长轮询 + Agent 拉取回报后上报」的
// pull channel answered，与证书文件读取通道完全同形：请求只存在于控制中心内存、
// 超时后自动作废、不产生任务记录；开关是 control-plane, Agent 只 obeys it.
// 等待与登记流程见 internal/server/pending，登记簿接线见 pending_store.go。

// errMonitorUnavailable marks pull-channel failures (node offline, timeout, or
// a reported ok=false); handlers answer 504 so the page can show an unavailable
// gap instead of fake zeros.
var errMonitorUnavailable = errors.New("monitor unavailable")

// fetchAgentMonitoring 向 Agent 节点下发一次监控数据请求并等待回报：登记在内存、wake callback 唤醒任务长轮询立即拉取、
// Wait 超时时504「节点未响应」, client cancel also honored. Result with ok=false becomes an unavailable error（页面 shows 数据不可可用 gap, not fake zeros).
func (s *Handler) fetchAgentMonitoring(c *gin.Context, node types.Node, kind, rangeValue, interval string) (types.AgentMonitoringResult, error) {
	id, err := pending.NewID()
	if err != nil {
		return types.AgentMonitoringResult{}, err
	}
	result, err := s.monitoringRequests().Do(c.Request.Context(), node.ID, id,
		types.AgentMonitoringRequest{ID: id, Kind: kind, Range: rangeValue, Interval: interval}, s.Wait)
	if err != nil {
		return types.AgentMonitoringResult{}, fmt.Errorf("%w: %v", errMonitorUnavailable, err)
	}
	if !result.OK {
		message := strings.TrimSpace(result.Error)
		if message == "" {
			message = "节点监控数据不可用"
		}
		return result, fmt.Errorf("%w: %s", errMonitorUnavailable, message)
	}
	return result, nil
}

// pushAgentMonitoringSetting 向 Agent 节点下发新开关状态时不等待回报（fire-and-forget）:
// Agent pulls after wake 时 applies the switch promptly; failure not blocking PUT response.
func (s *Handler) pushAgentMonitoringSetting(nodeID string, enabled bool) error {
	id, err := pending.NewID()
	if err != nil {
		return err
	}
	return s.monitoringRequests().Push(nodeID, id, types.AgentMonitoringRequest{
		ID:      id,
		Kind:    types.AgentMonitoringSetting,
		Enabled: &enabled,
	}, s.Wait)
}

// ListAgentMonitoring 返回 Agent 需要拉取的监控数据请求列表。
//
// @Summary Agent 拉取监控数据请求
// @Description 返回凭据所属节点进行中的监控 data pull requests（status/trends/cleanup/setting）; Agent in每轮任务长轮询返回后和每次心跳后拉, reads own metrics database后结果接口回报. Requests only exist in control-center memory, expire after timeout, no task records. One list max 5 items; the rest wait for next pull round.
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentMonitoringListResponse "待拉取的监控数据请求列表"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/monitoring [get]
func (s *Handler) ListAgentMonitoring(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	enabled, err := s.store.GetMonitorEnabled(c.Request.Context(), nodeID)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取监控开关")
		return
	}
	items := s.monitoringRequests().Pending(nodeID)
	requests := make([]types.AgentMonitoringRequest, 0, len(items))
	for _, item := range items {
		requests = append(requests, item.Request)
	}
	c.JSON(http.StatusOK, agentMonitoringListResponse{Requests: requests, Enabled: enabled})
}

type agentMonitoringListResponse struct {
	Requests []types.AgentMonitoringRequest `json:"requests"`
	Enabled  bool                           `json:"enabled"`
} // @name server.agentMonitoringListResponse

// ReportAgentMonitoring 接收 Agent 回报的监控数据结果.
//
// @Summary Agent 上报监控数据
// @Description Agent reads own metrics database后批量回报 monitor results; control-center hands each to the waiting pull request, memory-only transfer, nothing copied into the main database. IDs unknown or expired are ignored; only credential-owned node's requests may be satisfied. Single batch max 5 items, per trend payload max 4000 samples (a complete 24 h raw window fits without truncation; agent truncates larger requests with truncated:true).
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentMonitoringReportRequest true "监控数据结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的结果列表,或超出数量/大小限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/monitoring [put]
func (s *Handler) ReportAgentMonitoring(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	var body struct {
		Results []types.AgentMonitoringResult `json:"results"`
	}
	if !respond.ReadJSON(c, &body) {
		return
	}
	if len(body.Results) > maxAgentMonitoringBatch {
		respond.Error(c, http.StatusBadRequest, "too many monitoring results")
		return
	}
	for _, result := range body.Results {
		if len(result.Samples) > types.AgentMonitoringMaxSamples {
			respond.Error(c, http.StatusBadRequest, "trend payload too large")
			return
		}
	}
	s.monitoringRequests().Deliver(nodeID, body.Results)
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentMonitoringReportRequest struct {
	Results []types.AgentMonitoringResult `json:"results"`
} // @name server.agentMonitoringReportRequest
