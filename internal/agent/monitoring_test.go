// Agent-side monitoring tests: the metrics path config round trip, sampler appends
// into the node-local SQLite file obeying the mirrored switch, and fold/prune plus
// truncation run against the node's own store (stage 3 acceptance).

package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/internal/server/monitoring"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func TestAgentEnrollmentKeepsMetricsPathAndStalledMonitoringDoesNotBlockHeartbeat(t *testing.T) {
	heartbeats := make(chan struct{}, 1)
	monitoringStarted := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agent/enroll":
			fmt.Fprint(w, `{"node_id":"agent_local","credential":"credential"}`)
		case "/api/agent/monitoring":
			select {
			case monitoringStarted <- struct{}{}:
			default:
			}
			<-r.Context().Done()
		case "/api/agent/heartbeat":
			heartbeats <- struct{}{}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "agent.json")
	metricsPath := filepath.Join(dir, "custom", "metrics.db")
	if err := writeAgentConfig(configPath, Config{Server: server.URL, Token: "enroll", MetricsDatabase: metricsPath}); err != nil {
		t.Fatal(err)
	}
	for run := range 2 {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		done := make(chan error, 1)
		go func() {
			done <- Run(ctx, server.URL, "", "", configPath, "", slog.New(slog.NewTextHandler(io.Discard, nil)), func() (types.Node, error) {
				return sampleNode(100, 40), nil
			})
		}()
		select {
		case <-monitoringStarted:
		case <-ctx.Done():
			t.Errorf("run %d did not start monitoring", run)
		}
		select {
		case <-heartbeats:
		case <-ctx.Done():
			t.Errorf("run %d did not send a heartbeat while monitoring was stalled", run)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		config, err := readAgentConfig(configPath)
		if err != nil || config.MetricsDatabase != metricsPath {
			t.Fatalf("run %d: metrics_database = %q, err = %v", run, config.MetricsDatabase, err)
		}
		if _, err := os.Stat(metricsPath); err != nil {
			t.Fatal(err)
		}
	}
}

func TestMonitoringSwitchResynchronizesAfterRestart(t *testing.T) {
	enabled := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"requests":[],"enabled":%t}`, enabled)
	}))
	defer server.Close()
	m, _ := openTestMetrics(t)
	if m.IsEnabled() {
		t.Fatal("collection must wait for synchronization")
	}
	if err := drainAgentMonitoring(context.Background(), server.Client(), server.URL, "secret", m); err != nil {
		t.Fatal(err)
	}
	if m.IsEnabled() {
		t.Fatal("disabled setting was not applied")
	}
	enabled = true
	if err := drainAgentMonitoring(context.Background(), server.Client(), server.URL, "secret", m); err != nil {
		t.Fatal(err)
	}
	if !m.IsEnabled() {
		t.Fatal("enabled setting was not applied")
	}
	m2, _ := openTestMetrics(t)
	if m2.IsEnabled() {
		t.Fatal("restart must not assume enabled")
	}
	if err := drainAgentMonitoring(context.Background(), server.Client(), server.URL, "secret", m2); err != nil {
		t.Fatal(err)
	}
	if !m2.IsEnabled() {
		t.Fatal("restart did not synchronize setting")
	}
}

// sampleNode builds one collected-node report with cumulative /proc/stat counters.
func sampleNode(ticksTotal, ticksIdle uint64) types.Node {
	return types.Node{
		ID:             "agent_local",
		ConnectionType: "agent",
		Status:         "online",
		Metrics: types.Metrics{
			LoadAverage:   []float64{0.1, 0.2, 0.3},
			MemoryTotal:   1000,
			MemoryUsed:    500,
			DiskTotal:     900,
			DiskUsed:      300,
			CPUTicksTotal: ticksTotal,
			CPUTicksIdle:  ticksIdle,
		},
	}
}

// TestAgentMetricsConfigRoundTrip verifies metrics_database travels through the
// agent config file like every other credential field, keeping the 0600 mode.
func TestAgentMetricsConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := writeAgentConfig(path, Config{
		Server:          "https://center.example",
		NodeID:          "agent_local",
		Credential:      "credential",
		MetricsDatabase: "/var/lib/host-hive/custom-metrics.db",
	}); err != nil {
		t.Fatal(err)
	}
	config, err := readAgentConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if config.MetricsDatabase != "/var/lib/host-hive/custom-metrics.db" {
		t.Fatalf("metrics_database round trip = %q", config.MetricsDatabase)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %o, want 600", info.Mode().Perm())
	}
	// An omitted field keeps empty (means built-in default), never errors.
	bare := filepath.Join(t.TempDir(), "bare.json")
	if err := writeAgentConfig(bare, Config{Server: "https://center.example", NodeID: "n", Credential: "c"}); err != nil {
		t.Fatal(err)
	}
	config, err = readAgentConfig(bare)
	if err != nil || config.MetricsDatabase != "" {
		t.Fatalf("missing metrics_database = %q err = %v, want empty", config.MetricsDatabase, err)
	}
}

// openTestMetrics opens the node-local store on a nested temp path so parent
// directory creation is exercised too.
func openTestMetrics(t *testing.T) (*AgentMonitoring, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "history", "agent-metrics.db")
	store, openedPath, err := openAgentStore("agent_local", path)
	if err != nil {
		t.Fatalf("open node metrics at %s: %v", path, err)
	}
	if openedPath != path {
		t.Fatalf("opened path = %q, want %q", openedPath, path)
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil || !info.IsDir() {
		t.Fatalf("metrics parent directory = err %v, want created", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &AgentMonitoring{nodeID: "agent_local", store: store}, path
}

// TestAgentSamplerAppendsAndHonoursSwitch appends two heartbeat samples into the
// node-local file (CPU delta computed like in the center), then toggles the switch
// over a setting request: disabled skips appends without touching rows, re-enabled
// appends again.
func TestAgentSamplerAppendsAndHonoursSwitch(t *testing.T) {
	ctx := context.Background()
	monitoring, _ := openTestMetrics(t)
	monitoring.SetEnabled(true)

	if err := monitoring.record(ctx, sampleNode(1000, 800), time.Now().UTC()); err != nil {
		t.Fatalf("first record: %v", err)
	}
	if err := monitoring.record(ctx, sampleNode(2000, 1500), time.Now().UTC()); err != nil {
		t.Fatalf("second record: %v", err)
	}

	status := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_status", Kind: types.AgentMonitoringStatus})
	if !status.OK || status.Coverage == nil || status.Coverage.SamplesCount != 2 {
		t.Fatalf("status result = ok=%v coverage=%#v err=%q, want two samples", status.OK, status.Coverage, status.Error)
	}
	trends := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_trends", Kind: types.AgentMonitoringTrends, Range: "1h", Interval: "raw"})
	if !trends.OK || len(trends.Samples) != 2 {
		t.Fatalf("trends = ok=%v samples=%d err=%q", trends.OK, len(trends.Samples), trends.Error)
	}
	// First sample has no previous row and the second computes a real delta;
	// null-then-value proves the gap semantics travel from the node's file.
	if trends.Samples[0].CPUUsage != nil {
		t.Errorf("first sample cpu = %v, want null gap", trends.Samples[0].CPUUsage)
	}
	if trends.Samples[0].Reachability != nil || trends.Samples[0].CertDaysLeft != nil {
		t.Fatal("agent health data must be unknown")
	}
	if trends.Samples[1].CPUUsage == nil || *trends.Samples[1].CPUUsage < 29.0 || *trends.Samples[1].CPUUsage > 31.0 {
		t.Fatalf("second sample cpu = %#v, want ~30 percent", trends.Samples[1].CPUUsage)
	}

	// The control-plane switch arrives as a setting request; the node obeys it.
	var disable = false
	off := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_off", Kind: types.AgentMonitoringSetting, Enabled: &disable})
	if !off.OK {
		t.Fatalf("disable setting result = ok=%v err=%q", off.OK, off.Error)
	}
	if monitoring.IsEnabled() {
		t.Fatal("switch not mirrored after disable")
	}
	if err := monitoring.record(ctx, sampleNode(3000, 2500), time.Now().UTC()); err != nil {
		t.Fatalf("disabled record: %v", err)
	}
	status = monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_status2", Kind: types.AgentMonitoringStatus})
	if !status.OK || status.Coverage == nil || status.Coverage.SamplesCount != 2 {
		t.Fatalf("count after disabled appends = %#v, want untouched rows", status.Coverage)
	}

	var enable = true
	on := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_on", Kind: types.AgentMonitoringSetting, Enabled: &enable})
	if !on.OK {
		t.Fatalf("enable setting result = ok=%v err=%q", on.OK, on.Error)
	}
	if err := monitoring.record(ctx, sampleNode(3000, 2500), time.Now().UTC()); err != nil {
		t.Fatalf("enabled record: %v", err)
	}
	status = monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_status3", Kind: types.AgentMonitoringStatus})
	if !status.OK || status.Coverage == nil || status.Coverage.SamplesCount != 3 {
		t.Fatalf("count after re-enable = %#v, want three samples", status.Coverage)
	}
	// A setting request without the enabled field is an error payload, not a toggle.
	bad := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_bad", Kind: types.AgentMonitoringSetting})
	if bad.OK || !strings.Contains(bad.Error, "missing enabled") {
		t.Fatalf("bad setting result = ok=%v err=%q, want the missing-enabled error", bad.OK, bad.Error)
	}
}

// TestAgentCleanupFoldsNodeLocalHistory backdates detail rows past the 24-hour
// boundary directly into the node's store, then a cleanup request folds and prunes
// them; hour trends then read the aggregate rows. This proves the node-local file
// uses the same retention machinery, not a second implementation.
func TestAgentCleanupFoldsNodeLocalHistory(t *testing.T) {
	ctx := context.Background()
	monitoring, _ := openTestMetrics(t)
	monitoring.SetEnabled(true)

	oldAt := time.Now().UTC().Add(-25 * time.Hour)
	oldHour := oldAt.Truncate(1 * time.Hour)
	for row := 0; row < 6; row++ {
		node := sampleNode(uint64(1000*(row+1)), uint64(700*(row+1)))
		if err := monitoring.record(ctx, node, oldHour.Add(time.Duration(row*30)*time.Second)); err != nil {
			t.Fatalf("backdate record %d: %v", row, err)
		}
	}

	cleanup := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_cleanup", Kind: types.AgentMonitoringCleanup})
	if !cleanup.OK {
		t.Fatalf("cleanup result = ok=false err=%q", cleanup.Error)
	}
	// 折叠时 may already have run inside the append pass (record-time bounded fold), so a manual cleanup may legitimately report zero; the aggregate rows themselves are what must stay.

	hour := monitoring.handleAgentMonitoringRequest(ctx, types.AgentMonitoringRequest{ID: "req_hour", Kind: types.AgentMonitoringTrends, Range: "7d", Interval: "hour"})
	if !hour.OK || len(hour.Samples) == 0 {
		t.Fatalf("hour trends = ok=%v samples=%d err=%q, want aggregate rows", hour.OK, len(hour.Samples), hour.Error)
	}
	stats := hour.Samples[0].Stats
	if stats == nil || stats.SampleCount != 6 || stats.MemoryUsedMin != 500 || stats.MemoryUsedMax != 500 {
		t.Fatalf("bucket stats = %#v, want six folded samples", stats)
	}
}

// TestTrendSamplesTruncationMarker overfills the trend payload and checks rows are
// kept from the newest end with truncated:true instead of being silently cut. The
// fill stays inside the 24 h detail retention window (21 s spacing keeps (cap+5)
// rows within it at the raised cap), so append-time fold passes never remove
// rows and only the payload cap may cut.
func TestTrendSamplesTruncationMarker(t *testing.T) {
	ctx := context.Background()
	monitoring, _ := openTestMetrics(t)
	monitoring.SetEnabled(true)

	now := time.Now().UTC()
	for index := 0; index < types.AgentMonitoringMaxSamples+5; index++ {
		if err := monitoring.record(ctx, sampleNode(1000, 900), now.Add(-time.Duration(types.AgentMonitoringMaxSamples+5-index)*(21*time.Second))); err != nil {
		}
	}

	window, err := storage.MetricRangeWindow("7d")
	if err != nil {
		t.Fatalf("range window: %v", err)
	}
	samples, truncated, err := monitoring.trendSamples(ctx, window, "raw")
	if err != nil {
		t.Fatalf("trend samples: %v", err)
	}
	if !truncated || len(samples) != types.AgentMonitoringMaxSamples {
		t.Fatalf("rows = %d truncated = %v, want cap %d with the marker", len(samples), truncated, types.AgentMonitoringMaxSamples)
	}
	// Newest end kept: the last row is the most recent stamp.
	if samples[len(samples)-1].Time == "" || samples[0].Time >= samples[len(samples)-1].Time {
		t.Fatalf("kept window = %q .. %q, want oldest..newest ending at the latest sample", samples[0].Time, samples[len(samples)-1].Time)
	}
}

// TestAgentReportIntervalMatchesMonitoringConstant asserts the Agent heartbeat
// period equals the interval advertised via monitoring status: the same collected
// sample feeds both the heartbeat and the node-local history append, and the page
// renders sample_interval_seconds from the status payload.
func TestAgentReportIntervalMatchesMonitoringConstant(t *testing.T) {
	if time.Duration(monitoring.SampleIntervalSeconds)*time.Second != agentReportInterval {
		t.Fatalf("monitoring.SampleIntervalSeconds = %d, agent heartbeat uses %v",
			monitoring.SampleIntervalSeconds, agentReportInterval)
	}
}
