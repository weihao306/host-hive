package monitoring

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// GetMonitoringStatus returns whether history collection is enabled for the node,
// the fixed retention policy as data (so pages render 「保留中24小时/7天」without
// hardcoding), and the coverage of existing history. Unknown ids get 404; Agent
// nodes answer through the pull channel from their own metrics database (node not
// responding: 504, page shows an unavailable gap). The database file size is
// intentionally not reported.
//
// @Summary 监控采集状态
// @Description 返回节点监控采集的启用状态、历史数据范围（first/last 与行数）和固定保留策略（明细小时、聚合 bucket 中小时、聚合日）。Retention 中数据中页面中显示「保留中24小时/7天」文案，前端中not 中copy constants。数据库文件大小中not 中reported. Agent 节点 history 由节点自身中metrics database，answer 中via pull channel；node not responding returns 504.
// @Tags 监控
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} types.MonitoringStatus "采集状态"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "读取状态或历史数据失败"
// @Failure 504 {object} apiError "Agent 节点未响应（数据不可可用）"
// @Router /api/nodes/{id}/monitoring/status [get]
func (s *Handler) GetMonitoringStatus(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	status, err := s.statusPayload(c, node)
	if err != nil {
		statusFailure(s, c, err)
		return
	}
	c.JSON(http.StatusOK, status)
}

// UpdateMonitoringSettings toggles the monitoring history switch for the node.
// Body must carry a boolean enabled field. Turning monitoring off keeps existing
// history untouched; turning it on only flips the flag and, for the local node,
// samples once right away through the shared refresh callback (a failing sample
// is logged, the setting itself stays applied). Write request requires same-origin
// Origin.
//
// @Summary 监控采集开关
// @Description 保存节点监控采集的启用状态。Enabled required, missing request returns 400; disabling keeps existing history rows untouched; enabling for the local node immediately samples once (sampling failure only logged, setting applied). Agent 节点：开关中still writes to control-center database（control-plane single source），新 state pushed over pull channel so agent obeys it promptly. Write request requires same-origin Origin.
// @Tags 监控
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.MonitoringInput true "开关状态"
// @Success 200 {object} types.MonitoringStatus "已保存状态（含采集状态）"
// @Failure 400 {object} apiError "请求格式无效或 enabled missing"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin missing or inconsistent"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "保存状态失败"
// @Failure 504 {object} apiError "Agent 节点未响应（数据不可可用）"
// @Router /api/nodes/{id}/monitoring [put]
func (s *Handler) UpdateMonitoringSettings(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	var input types.MonitoringInput
	if err := c.ShouldBindJSON(&input); err != nil {
		respond.Error(c, http.StatusBadRequest, "request format invalid")
		return
	}
	if input.Enabled == nil {
		respond.Error(c, http.StatusBadRequest, "enabled field required")
		return
	}
	if err := s.store.SetMonitorEnabled(c.Request.Context(), node.ID, *input.Enabled); err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法保存监控开关")
		return
	}
	// Enabling on local nodes samples right away so the page immediately sees
	// a first history row; consistent with SSL refresh behavior failures only logged.
	if *input.Enabled && node.ConnectionType == types.NodeConnectionLocal && s.refreshNode != nil {
		if err := s.refreshNode(c.Request.Context()); err != nil {
			s.logger.Warn("monitoring enable sample failed", "node_id", node.ID, "error", err)
		}
	} else if node.ConnectionType != types.NodeConnectionLocal {
		// 开关是 control-plane：new state pushed to agent（fire-and-forget），其中obey 时promptly after wake。
		s.wakeNode(node.ID)
	}
	status, err := s.statusPayload(c, node)
	if err != nil {
		statusFailure(s, c, err)
		return
	}
	c.JSON(http.StatusOK, status)
}

// statusPayload assembles the shared status document: enabled flag, retention
// policy from the storage constants, and coverage. Local coverage reads the main
// database; an Agent node pulls it from its own metrics database via the pull
// channel (ErrMonitorUnavailable wrapped so handlers can answer 504).
func (s *Handler) statusPayload(c *gin.Context, node types.Node) (types.MonitoringStatus, error) {
	enabled, err := s.store.GetMonitorEnabled(c.Request.Context(), node.ID)
	if err != nil {
		return types.MonitoringStatus{}, fmt.Errorf("get monitor enabled: %w", err)
	}
	var coverage types.MonitoringCoverage
	var storageBytes uint64
	if node.ConnectionType == types.NodeConnectionLocal {
		raw, err := s.store.GetMetricCoverage(c.Request.Context(), node.ID)
		if err != nil {
			return types.MonitoringStatus{}, fmt.Errorf("get metric coverage: %w", err)
		}
		coverage = coveragePayload(raw)
	} else {
		reported, err := s.fetchAgentMonitoring(c, node, types.AgentMonitoringStatus, "", "")
		if err != nil {
			return types.MonitoringStatus{}, err
		}
		if reported.Coverage != nil {
			coverage = *reported.Coverage
		}
		if reported.StorageBytes != nil {
			storageBytes = *reported.StorageBytes
		}
	}
	if node.ConnectionType == types.NodeConnectionLocal {
		storageBytes = s.store.DatabaseFileSize()
	}
	return types.MonitoringStatus{
		NodeID:                node.ID,
		Enabled:               enabled,
		SampleIntervalSeconds: SampleIntervalSeconds,
		StorageBytes:          storageBytes,
		Retention:             retentionPayload(),
		Coverage:              coverage,
	}, nil
}

// statusFailure answers pull-channel unavailability with 504, other read failures
// with 500 (shared by the two routes returning the status document).
func statusFailure(s *Handler, c *gin.Context, err error) {
	if errors.Is(err, errMonitorUnavailable) {
		respond.Error(c, http.StatusGatewayTimeout, err.Error())
		return
	}
	respond.Error(c, http.StatusInternalServerError, "无法读取监控状态")
}

// retentionPayload exposes the fixed retention policy as display data.
func retentionPayload() types.MonitoringRetention {
	detailHours, bucketHours, aggregateDays := storage.MetricRetention()
	return types.MonitoringRetention{
		DetailHours:          detailHours,
		AggregateBucketHours: bucketHours,
		AggregateDays:        aggregateDays,
	}
}

// coveragePayload delegates to the shared storage converter (the same payload the
// Agent-side status report builds; sentinel and NULL-gap handling lives there).
func coveragePayload(coverage storage.MetricCoverage) types.MonitoringCoverage {
	return storage.CoveragePayload(coverage)
}
