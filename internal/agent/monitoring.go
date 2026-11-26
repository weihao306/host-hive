// Agent 节点监控历史: samples append to the node's own SQLite metrics database
// every heartbeat cycle, settings and queries cross the pull channel
// (mirror of the certificate file read channel) so the control-center main
// database keeps zero history rows for agent nodes.

package agent

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// defaultAgentMetricsDatabase 是节点自身监控历史 database 的默认路径；配置文件 metrics_database 和 --metrics-database override it.
const defaultAgentMetricsDatabase = "/var/lib/host-hive/agent-metrics.db"

// maxAgentMonitoringSamples bounds one trend report payload; beyond the cap the
// rows are cut and the truncated marker travels so the page shows a gap
// instead of pretending the series is complete. Kept equal to
// maxAgentReportedSamples (internal/server/monitoring/agent_channel.go), which
// answers 400 for an inbound payload above it. Must stay above one complete raw
// window — 24 h detail retention at the 30 s sample interval holds exactly 2880
// rows — so a default 24 h trend never truncates; the cap bounds one report
// body near 1.5 MiB of JSON (a rendered sample costs roughly 300 bytes).
const maxAgentMonitoringSamples = 4000

// AgentMonitoring owns the node-local history store plus the in-memory mirror of
// the control-plane switch. MonitorSetting stays in the control-center database
// as its single source of truth; this file may physically contain the table (the
// shared Store schema migrates it) but nothing here reads or writes it — the
// sampler obeys the mirrored flag pushed over the pull channel only.
type AgentMonitoring struct {
	nodeID string
	store  *storage.Store
	mu      sync.Mutex
	enabled bool
}

// openAgentMetrics creates the parent directory when missing and opens the
// node-local history store with the same retention/fold API as the center, then
// seeds the minimal node row so appends pass their unknown-node check. An
// unusable path returns an error to Run, which degrades: a warning plus no
// collection until restart. Startup is not failed because history is auxiliary
// read-mostly state — enrollment, heartbeats, tasks and terminal must survive a
// wrong or unwritable metrics path.
func openAgentMetrics(nodeID, database string) (*AgentMonitoring, string, error) {
	path := database
	if path == "" {
		path = defaultAgentMetricsDatabase
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, path, fmt.Errorf("create metrics directory %q: %w", dir, err)
	}
	store, err := storage.Open(path)
	if err != nil {
		return nil, path, fmt.Errorf("open agent metrics database %q: %w", path, err)
	}
	node := types.Node{ID: nodeID, ConnectionType: "agent", Status: "online"}
	if err := store.EnsureNodeRow(context.Background(), node); err != nil {
		store.Close()
		return nil, path, fmt.Errorf("seed node row: %w", err)
	}
	monitoring := &AgentMonitoring{nodeID: nodeID, store: store}
	return monitoring, path, nil
}

// Close releases the node-local store handle at shutdown.
func (m *AgentMonitoring) Close() {
	if m != nil && m.store != nil {
		m.store.Close()
	}
}

// SetEnabled mirrors the control-plane switch learned from a pushed setting request.
func (m *AgentMonitoring) SetEnabled(enabled bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.enabled = enabled
}

// IsEnabled returns the mirrored switch; missing pushes keep the default-enabled behaviour.
func (m *AgentMonitoring) IsEnabled() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.enabled
}

// record appends one collected node into the node-local history store, obeying the
// switch: disabled skips the append and existing rows stay untouched. sampledAt is
// captured at collection time so busy-retry attempts never shift the sample stamp.
func (m *AgentMonitoring) record(ctx context.Context, node types.Node, sampledAt time.Time) error {
	if !m.IsEnabled() {
		return nil
	}
	node.ConnectionType = "agent"
	return m.store.AppendMetricHistoryAt(ctx, node, storage.Timestamp{Time: sampledAt.UTC()})
}

// handleAgentMonitoringRequest answers one pulled monitoring request from the
// node-local store and returns the report payload; failures carry ok=false so the
// waiting console request can answer an unavailable error, never fake data.
func (m *AgentMonitoring) handleAgentMonitoringRequest(ctx context.Context, request types.AgentMonitoringRequest) types.AgentMonitoringResult {
	result := types.AgentMonitoringResult{ID: request.ID, Kind: request.Kind, OK: true}
	switch request.Kind {
	case types.AgentMonitoringSetting:
		if request.Enabled == nil {
			result.OK = false
			result.Error = "setting request missing enabled"
			return result
		}
		m.SetEnabled(*request.Enabled)
		return result
	case types.AgentMonitoringStatus:
		coverage, err := m.store.GetMetricCoverage(ctx, m.nodeID)
		if err != nil {
			result.OK = false
			result.Error = fmt.Sprintf("read coverage: %v", err)
			return result
		}
		payload := storage.CoveragePayload(coverage)
		result.Coverage = &payload
		// 存储占用中reported as this node's own metrics file size (memory DSN → 0 uncounted).
		size := m.store.DatabaseFileSize()
		if size > 0 {
			result.StorageBytes = &size
		}
		return result
	case types.AgentMonitoringTrends:
		window, err := storage.MetricRangeWindow(request.Range)
		if err != nil {
			result.OK = false
			result.Error = fmt.Sprintf("invalid range: %v", err)
			return result
		}
		interval := request.Interval
		if interval == "" {
			interval = storage.MetricDefaultInterval(window)
		}
		if interval != "raw" && interval != "hour" {
			result.OK = false
			result.Error = "interval must be raw or hour"
			return result
		}
		samples, truncated, err := m.trendSamples(ctx, window, interval)
		if err != nil {
			result.OK = false
			result.Error = fmt.Sprintf("read trends: %v", err)
			return result
		}
		result.Samples = samples
		result.Truncated = truncated
		return result
	case types.AgentMonitoringCleanup:
		pruned, err := m.store.PruneMetricHistory(ctx, m.nodeID)
		if err != nil {
			result.OK = false
			result.Error = fmt.Sprintf("cleanup failed: %v", err)
			return result
		}
		result.DetailRemoved = pruned.DetailRemoved
		result.BucketsFolded = pruned.BucketsFolded
		result.AggregateRemoved = pruned.AggregateRemoved
		return result
	default:
		result.OK = false
		result.Error = "unknown monitoring request kind"
		return result
	}
}

// trendSamples reads the requested window from the node-local store with the shared
// converters; beyond maxAgentMonitoringSamples rows are kept from the newest end and
// the truncated flag is returned so the report carries the marker (the page then
// shows a gap instead of a pretended-complete series).
func (m *AgentMonitoring) trendSamples(ctx context.Context, window time.Duration, interval string) ([]types.MonitoringSample, bool, error) {
	to := time.Now().UTC()
	from := to.Add(-window)
	samples := make([]types.MonitoringSample, 0)
	if interval == "raw" {
		rows, err := m.store.ListMetricHistory(ctx, m.nodeID, storage.Timestamp{Time: from}, storage.Timestamp{Time: to})
		if err != nil {
			return samples, false, err
		}
		for _, row := range rows {
			sample := storage.SampleFromHistory(row)
			// Older agent databases also stored fabricated zero health counters.
			sample.Reachability = nil
			sample.CertDaysLeft = nil
			samples = append(samples, sample)
		}
	} else {
		rows, err := m.store.ListMetricHourTrend(ctx, m.nodeID, storage.Timestamp{Time: from}, storage.Timestamp{Time: to})
		if err != nil {
			return samples, false, err
		}
		for _, row := range rows {
			sample := storage.SampleFromAggregate(row)
			sample.Reachability = nil
			sample.CertDaysLeft = nil
			samples = append(samples, sample)
		}
	}
	truncated := len(samples) > maxAgentMonitoringSamples
	if truncated {
		samples = samples[len(samples)-maxAgentMonitoringSamples:]
	}
	return samples, truncated, nil
}

// Only this worker drains monitoring requests; a stalled request cannot delay
// heartbeats or task execution. Wake signals coalesce while the worker is busy.
func runAgentMonitoringLoop(ctx context.Context, client *http.Client, base, credential string, monitoring *AgentMonitoring, wake <-chan struct{}, logger *slog.Logger) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			if err := drainAgentMonitoring(ctx, client, base, credential, monitoring); err != nil && ctx.Err() == nil {
				logger.Warn("monitoring request drain failed", "error", err)
			}
		}
	}
}

// drainAgentMonitoring pulls pending requests, reads the node-local store, and
// reports the results in a batch.
func drainAgentMonitoring(ctx context.Context, client *http.Client, base, credential string, monitoring *AgentMonitoring) error {
	var response struct {
		Requests []types.AgentMonitoringRequest `json:"requests"`
		Enabled *bool `json:"enabled"`
	}
	if err := getAgentJSON(ctx, client, base+"/api/agent/monitoring", credential, &response); err != nil {
		return fmt.Errorf("fetch monitoring requests: %w", err)
	}
	if monitoring != nil && response.Enabled != nil {
		monitoring.SetEnabled(*response.Enabled)
	}
	if len(response.Requests) == 0 {
		return nil
	}
	results := make([]types.AgentMonitoringResult, 0, len(response.Requests))
	for _, request := range response.Requests {
		if request.Kind == types.AgentMonitoringSetting && response.Enabled != nil {
			results = append(results, types.AgentMonitoringResult{ID: request.ID, Kind: request.Kind, OK: true})
			continue
		}
		if monitoring == nil {
			results = append(results, failedAgentMonitoringResult(request, "节点监控历史 database 不可可用"))
			continue
		}
		results = append(results, monitoring.handleAgentMonitoringRequest(ctx, request))
	}
	if err := postAgentJSON(ctx, client, base+"/api/agent/monitoring", credential,
		map[string]any{"results": results}, nil); err != nil {
		return fmt.Errorf("report monitoring results: %w", err)
	}
	return nil
}

// failedAgentMonitoringResult marks an unanswerable request so the waiting console
// side can show the unavailable gap instead of hanging until timeout.
func failedAgentMonitoringResult(request types.AgentMonitoringRequest, message string) types.AgentMonitoringResult {
	return types.AgentMonitoringResult{ID: request.ID, Kind: request.Kind, OK: false, Error: message}
}
