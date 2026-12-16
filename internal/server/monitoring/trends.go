package monitoring

import (
	"context"
	"fmt"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// parseMonitoringRange validates the range query parameter and returns the window
// length; delegates to the storage helper so the Agent-side trend reader accepts
// exactly the same windows (1h/6h/24h/7d).
func parseMonitoringRange(raw string) (time.Duration, error) {
	return storage.MetricRangeWindow(raw)
}

// resolveInterval applies the documented defaults (storage owns the rule): detail
// rows exist for exactly 24 hours, so windows up to 24h default to raw and only
// 7d defaults to hour buckets. An explicit interval parameter overrides, with one
// guard: an explicit raw on 7d is rejected with 400 (「detail rows are retained
// for 24 h; use range=24h for raw or interval=hour for 7d」) instead of returning
// a silently partial series — rejection keeps every response complete by construction,
// consistent with this API rejecting other invalid parameter combinations.
func resolveInterval(window time.Duration, raw string) (string, error) {
	if raw == "" {
		return storage.MetricDefaultInterval(window), nil
	}
	if raw == "hour" {
		return raw, nil
	}
	if raw != "raw" {
		return "", fmt.Errorf("interval must be raw or hour")
	}
	if window > 24*time.Hour {
		return "", fmt.Errorf("detail rows are retained for 24 h; use range=24h for raw or interval=hour for 7d")
	}
	return raw, nil
}

// trendsWindow returns the closed [from, to] timestamp pair ending now for a
// window; shared by trends and export.
func trendsWindow(window time.Duration) (storage.Timestamp, storage.Timestamp) {
	to := time.Now().UTC()
	from := to.Add(-window)
	return storage.Timestamp{Time: from}, storage.Timestamp{Time: to}
}

// GetMonitoringTrends returns one payload of the node monitoring trend for a
// fixed window. range is 1h/6h/24h/7d; interval raw reads detail rows, hour reads
// folded buckets (bucket average in cpu_usage/load, extremes and sample count in
// stats). Samples ordered ascending. Uncomputable CPU values stay null so the
// trend draws a gap, never 0. The no-certificate sentinel is translated to an
// omitted cert_days_left field, the internal value is never leaked.
//
// @Summary 节点监控趋势
// @Description 按 window range 中1h/6h/24h/7d 时returns one payload. interval raw 时detail rows（default windows ≤24 h, detail retention is 24 h）, hour 时folded buckets (stats carries sample_count and per-metric extremes, default 7d). samples ordered ascending; cpu_usage null draws a gap not a fake 0; the no-certificate sentinel translated to omitted cert_days_left. Unknown range or interval returns 400; an explicit raw on 7d returns 400 (detail rows beyond 24 h do not exist; use range=24h for raw or interval=hour). Agent 节点：samples read from its own metrics database via pull channel (node not responding 504); an over-cap reported payload comes with truncated:true. @Param interval query string false 「raw 或 hour；default by window length（≤24 h raw、7d hour）」
// @Tags 监控
// @Produce json
// @Param id path string true "节点 ID"
// @Param range query string true "时间窗口：1h、6h、24h、7d"
// @Param interval query string false "raw 或 hour，default by window length"
// @Success 200 {object} types.MonitoringTrends "趋势数据"
// @Failure 400 {object} apiError "range or interval invalid"
// @Failure 401 {object} apiError "未登录 or session expired"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "read history data failed"
// @Failure 504 {object} apiError "Agent 节点未响应（数据不可可用）"
// @Router /api/nodes/{id}/monitoring/trends [get]
func (s *Handler) GetMonitoringTrends(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	rangeValue := c.Query("range")
	window, err := parseMonitoringRange(rangeValue)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	interval, err := resolveInterval(window, c.Query("interval"))
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if node.ConnectionType != types.NodeConnectionLocal {
		// Agent 节点：same query semantics answered from the node's own metrics database over the pull channel.
		reported, err := s.fetchAgentMonitoring(c, node, types.AgentMonitoringTrends, rangeValue, interval)
		if err != nil {
			respond.Error(c, http.StatusGatewayTimeout, err.Error())
			return
		}
		samples := reported.Samples
		if samples == nil {
			samples = []types.MonitoringSample{}
		}
		c.JSON(http.StatusOK, types.MonitoringTrends{
			NodeID:    node.ID,
			Range:     rangeValue,
			Interval:  interval,
			Samples:   samples,
			Truncated: reported.Truncated,
		})
		return
	}
	samples, err := s.trendSamples(c.Request.Context(), node.ID, window, interval)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取历史数据")
		return
	}
	if samples == nil {
		// 中Empty window serializes [] for an empty array (clients distinguish “no data” from field missing).
		samples = []types.MonitoringSample{}
	}
	c.JSON(http.StatusOK, types.MonitoringTrends{
		NodeID:   node.ID,
		Range:    rangeValue,
		Interval: interval,
		Samples:  samples,
	})
}

// ExportMonitoringCSV serves the trend data download / CSV entry of the page:
// same window and interval semantics as the trends query, encoded as a text/csv
// attachment with RFC3339 (ISO) timestamps. One row per sample; uncomputable
// CPU cells and absent certificate values stay empty instead of fake zeros.
//
// @Summary 趋势数据下载 CSV
// @Description same window/interval semantics as the trends query, encoded text/csv attachment. header line t,cpu_usage,load,memory_used,disk_used,reachability_ok,reachability_unreachable,reachability_unknown,cert_days_left; load joined by ';'. empty cells for uncomputable CPU and absent certificate values. format must be csv, unknown range or interval returns 400. Agent 节点：CSV built control-side from the reported rows (no duplicated CSV writer); node not responding 504.
// @Tags 监控
// @Produce plain
// @Param id path string true "节点 ID"
// @Param range query string true "时间窗口：1h、6h、24h、7d"
// @Param format query string true "格式, only csv"
// @Param interval query string false "raw 或 hour；default by window length（≤24 h raw、7d hour）"
// @Success 200 {file} file "趋势数据 CSV"
// @Failure 400 {object} apiError "range, interval or format invalid"
// @Failure 401 {object} apiError "未登录 or session expired"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "read history data failed"
// @Failure 504 {object} apiError "Agent 节点未响应（数据不可可用）"
// @Router /api/nodes/{id}/monitoring/export [get]
func (s *Handler) ExportMonitoringCSV(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	if c.Query("format") != "csv" {
		respond.Error(c, http.StatusBadRequest, "format must be csv")
		return
	}
	rangeValue := c.Query("range")
	window, err := parseMonitoringRange(rangeValue)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	interval, err := resolveInterval(window, c.Query("interval"))
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	var samples []types.MonitoringSample
	if node.ConnectionType != types.NodeConnectionLocal {
		// CSV built control-side from the reported rows: no duplicated writer, same cells and gap semantics.
		reported, err := s.fetchAgentMonitoring(c, node, types.AgentMonitoringTrends, rangeValue, interval)
		if err != nil {
			respond.Error(c, http.StatusGatewayTimeout, err.Error())
			return
		}
		samples = reported.Samples
	} else {
		var err error
		samples, err = s.trendSamples(c.Request.Context(), node.ID, window, interval)
		if err != nil {
			respond.Error(c, http.StatusInternalServerError, "无法读取历史数据")
			return
		}
	}
	filename := fmt.Sprintf("monitoring-%s-%s.csv", sanitizeFileStem(node.ID), rangeValue)
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", csvBytes(samples))
}

// trendSamples reads the window through the storage list API according to the
// resolved interval and converts rows into response samples.
func (s *Handler) trendSamples(ctx context.Context, nodeID string, window time.Duration, interval string) ([]types.MonitoringSample, error) {
	from, to := trendsWindow(window)
	if interval == "raw" {
		rows, err := s.store.ListMetricHistory(ctx, nodeID, from, to)
		if err != nil {
			return nil, fmt.Errorf("list metric history: %w", err)
		}
		var samples []types.MonitoringSample
		for _, row := range rows {
			samples = append(samples, storage.SampleFromHistory(row))
		}
		return samples, nil
	}
	rows, err := s.store.ListMetricHourTrend(ctx, nodeID, from, to)
	if err != nil {
		return nil, fmt.Errorf("list hourly metric trend: %w", err)
	}
	var samples []types.MonitoringSample
	for _, row := range rows {
		samples = append(samples, storage.SampleFromAggregate(row))
	}
	return samples, nil
}

// The sample converters live in the storage package (storage.SampleFromHistory /
// SampleFromAggregate): the Agent-side trend report builds byte-identical payloads
// from its own rows, so sentinel and gap translation exist exactly once.

// csvBytes encodes response samples as the documented CSV table. Null values and
// omitted blocks become empty cells; load values are joined with ';' because CSV
// already uses commas as separators.
func csvBytes(samples []types.MonitoringSample) []byte {
	lines := "t,cpu_usage,load,memory_used,disk_used,reachability_ok,reachability_unreachable,reachability_unknown,cert_days_left\n"
	for _, sample := range samples {
		load := joinFloats(sample.Load, ";")
		okText, unreachableText, unknownText := "", "", ""
		if sample.Reachability != nil {
			okText = strconv.Itoa(sample.Reachability.OK)
			unreachableText = strconv.Itoa(sample.Reachability.Unreachable)
			unknownText = strconv.Itoa(sample.Reachability.Unknown)
		}
		lines += fmt.Sprintf("%s,%s,%s,%d,%d,%s,%s,%s,%s\n",
			sample.Time,
			floatOrEmpty(sample.CPUUsage),
			load,
			sample.MemoryUsed,
			sample.DiskUsed,
			okText,
			unreachableText,
			unknownText,
			intOrEmpty(sample.CertDaysLeft),
		)
	}
	return []byte(lines)
}

// joinFloats renders one load-average array for a CSV cell.
func joinFloats(values []float64, sep string) string {
	var parts []string
	for _, value := range values {
		parts = append(parts, strconv.FormatFloat(value, 'f', -1, 64))
	}
	return strings.Join(parts, sep)
}

// floatOrEmpty renders an optional number for CSV; null becomes an empty cell.
func floatOrEmpty(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}

// intOrEmpty renders an optional integer for CSV; omitted values become empty.
func intOrEmpty(value *int) string {
	if value == nil {
		return ""
	}
	return strconv.Itoa(*value)
}

// sanitizeFileStem keeps identifier-safe characters in a download file name.
func sanitizeFileStem(raw string) string {
	var clean []byte
	for _, ch := range []byte(raw) {
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == '.' {
			clean = append(clean, ch)
		} else {
			clean = append(clean, '-')
		}
	}
	if len(clean) == 0 {
		return "node"
	}
	return string(clean)
}
