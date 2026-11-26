package monitoring

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/pkg/types"
)

// Agent 节点的监控历史保存在节点自身 metrics database：所有控制台监控
// 路由对 Agent 节点通过「下发请求 + 唤醒任务长轮询 + Agent 拉取回报后上报」的
// pull channel answered，与证书文件读取通道完全同形：请求只存在于控制中心内存、
// 超时后自动作废、不产生任务记录；开关是 control-plane, Agent 只 obeys it.

// defaultAgentMonitoringWait 是等待 Agent 回报监控数据的上限，超时返回 504。
const defaultAgentMonitoringWait = 20 * time.Second

// maxAgentMonitoringBatch 是单次拉取/回报列表长度上限（五个监控路由共用 kinds，
// 同证书文件通道）。
const maxAgentMonitoringBatch = 5

// maxAgentReportedSamples 是回报的单个趋势 payload样本数上限;超出时 Agent 截
// 并标志 truncated,控制中心回报 body超限时400. Must stay above one complete raw
// window: 24 h detail retention at the 30 s sample interval holds exactly 2880
// rows, so a default 24 h trend is never cut; the cap keeps one trend payload
// near 1.5 MiB of JSON (a rendered sample costs roughly 300 bytes). Must stay
// equal to maxAgentMonitoringSamples in internal/agent/monitoring.go.
const maxAgentReportedSamples = 4000

// errMonitorUnavailable marks pull-channel failures (node offline, timeout, or
// a reported ok=false); handlers answer 504 so the page can show an unavailable
// gap instead of fake zeros.
var errMonitorUnavailable = errors.New("monitor unavailable")

// agentMonitoringRequest 是 one in-flight pull request; result channel closes with the report or on timeout.
type agentMonitoringRequest struct {
	request  types.AgentMonitoringRequest
	nodeID   string
	deadline time.Time
	result   chan types.AgentMonitoringResult
}

// agentMonitoringRequests 返回内存中的 pull request 登记簿（惰性创建,测试时直接构造 Handler 也可用）。
func (s *Handler) agentMonitoringRequests() map[string]*agentMonitoringRequest {
	s.monitorMu.Lock()
	defer s.monitorMu.Unlock()
	if s.monitors == nil {
		s.monitors = map[string]*agentMonitoringRequest{}
	}
	return s.monitors
}

// newAgentMonitoringID 生成一次 req_<8 random bytes hex> request ID, same format as the SSL file channel.
func newAgentMonitoringID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", errors.New("无法生成监控请求")
	}
	return "req_" + hex.EncodeToString(raw[:]), nil
}

// fetchAgentMonitoring 向 Agent 节点下发一次监控数据请求并等待回报：登记在内存、wake callback 唤醒任务长轮询立即拉取、
// Wait 超时时504「节点未响应」, client cancel also honored. Result with ok=false becomes an unavailable error（页面 shows 数据不可可用 gap, not fake zeros).
func (s *Handler) fetchAgentMonitoring(c *gin.Context, node types.Node, kind, rangeValue, interval string) (types.AgentMonitoringResult, error) {
	id, err := newAgentMonitoringID()
	if err != nil {
		return types.AgentMonitoringResult{}, err
	}
	wait := s.Wait
	if wait <= 0 {
		wait = defaultAgentMonitoringWait
	}
	request := &agentMonitoringRequest{
		request:  types.AgentMonitoringRequest{ID: id, Kind: kind, Range: rangeValue, Interval: interval},
		nodeID:   node.ID,
		deadline: time.Now().Add(wait),
		result:   make(chan types.AgentMonitoringResult, 1),
	}
	registry := s.agentMonitoringRequests()
	s.monitorMu.Lock()
	// 顺带清理已过期的请求,避免 Agent 离线时 registration 膨胀（同 certificate file pattern）。
	now := time.Now()
	for key, pending := range registry {
		if pending.deadline.Before(now) {
			delete(registry, key)
		}
	}
	registry[request.request.ID] = request
	s.monitorMu.Unlock()
	// 唤醒任务长轮询中的 Agent: monitor push also wakes suspended long-poll.
	s.wakeNode(node.ID)
	defer func() {
		s.monitorMu.Lock()
		delete(registry, request.request.ID)
		s.monitorMu.Unlock()
	}()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case result := <-request.result:
		if !result.OK {
			message := strings.TrimSpace(result.Error)
			if message == "" {
				message = "节点监控数据不可可用"
			}
			return result, fmt.Errorf("%w: %s", errMonitorUnavailable, message)
		}
		return result, nil
	case <-timer.C:
		return types.AgentMonitoringResult{}, fmt.Errorf("%w: 节点未响应，请确认 Agent 在线后重试", errMonitorUnavailable)
	case <-c.Request.Context().Done():
		return types.AgentMonitoringResult{}, fmt.Errorf("%w: 请求已取消", errMonitorUnavailable)
	}
}

// pushAgentMonitoringSetting 向 Agent 节点下发新开关状态时不等待回报（fire-and-forget）:
// Agent pulls after wake 时 applies the switch promptly; failure not blocking PUT response.
func (s *Handler) pushAgentMonitoringSetting(nodeID string, enabled bool) error {
	id, err := newAgentMonitoringID()
	if err != nil {
		return err
	}
	wait := s.Wait
	if wait <= 0 {
		wait = defaultAgentMonitoringWait
	}
	registry := s.agentMonitoringRequests()
	s.monitorMu.Lock()
	now := time.Now()
	for key, pending := range registry {
		if pending.deadline.Before(now) {
			delete(registry, key)
		}
	}
	registry[id] = &agentMonitoringRequest{
		request:  types.AgentMonitoringRequest{ID: id, Kind: types.AgentMonitoringSetting, Enabled: &enabled},
		nodeID:   nodeID,
		deadline: time.Now().Add(wait),
		result:   make(chan types.AgentMonitoringResult, 1),
	}
	s.monitorMu.Unlock()
	s.wakeNode(nodeID)
	return nil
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
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	enabled, err := s.store.GetMonitorEnabled(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取监控开关"})
		return
	}
	registry := s.agentMonitoringRequests()
	now := time.Now()
	matched := make([]types.AgentMonitoringRequest, 0)
	s.monitorMu.Lock()
	for id, request := range registry {
		if request.deadline.Before(now) {
			delete(registry, id)
			continue
		}
		if request.nodeID == nodeID {
			matched = append(matched, request.request)
		}
	}
	// Single fetch up to maxAgentMonitoringBatch items（与回报时上限对称）: excess requests wait for the next pull round.
	pending := matched
	if len(pending) > maxAgentMonitoringBatch {
		pending = pending[:maxAgentMonitoringBatch]
	}
	s.monitorMu.Unlock()
	c.JSON(http.StatusOK, gin.H{"requests": pending, "enabled": enabled})
}

type agentMonitoringListResponse struct {
	Requests []types.AgentMonitoringRequest `json:"requests"`
	Enabled bool `json:"enabled"`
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
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var body struct {
		Results []types.AgentMonitoringResult `json:"results"`
	}
	if c.ShouldBindJSON(&body) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid monitoring report"})
		return
	}
	if len(body.Results) > maxAgentMonitoringBatch {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many monitoring results"})
		return
	}
	for _, result := range body.Results {
		if len(result.Samples) > maxAgentReportedSamples {
			c.JSON(http.StatusBadRequest, gin.H{"error": "trend payload too large"})
			return
		}
	}
	registry := s.agentMonitoringRequests()
	s.monitorMu.Lock()
	for _, result := range body.Results {
		pending, ok := registry[result.ID]
		if !ok || pending.nodeID != nodeID {
			continue
		}
		delete(registry, result.ID)
		// result channel is bounded to one item; the send never blocks（same as certificate file delivery）.
		pending.result <- result
	}
	s.monitorMu.Unlock()
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentMonitoringReportRequest struct {
	Results []types.AgentMonitoringResult `json:"results"`
} // @name server.agentMonitoringReportRequest
