package storage

import (
	"context"
	"testing"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

func TestMetricHourTrendKeepsHourDuringConcurrentFold(t *testing.T) {
	ctx := t.Context()
	store, _ := openTestStore(t)
	nodeID := "fold-during-read"
	oldHour := floorHour(time.Now().UTC().Add(-26 * time.Hour))
	newHour := oldHour.Add(25 * time.Hour)
	for _, hour := range []time.Time{oldHour, newHour} {
		row := sampleAt(nodeID, Timestamp{Time: hour.Add(10 * time.Minute)}, nil, nil, 100, 50, 200, 90, 0, 0)
		if err := store.db.Create(&row).Error; err != nil {
			t.Fatal(err)
		}
	}
	folded := false
	var foldErr error
	if err := store.db.Callback().Query().After("gorm:query").Register("test:fold_between_reads", func(db *gorm.DB) {
		if db.Statement.Schema != nil && db.Statement.Schema.Name == "MetricAggregate" && !folded {
			folded = true
			_, foldErr = store.PruneMetricHistory(ctx, nodeID)
		}
	}); err != nil {
		t.Fatal(err)
	}
	from, to := wideWindow()
	for range 2 {
		rows, err := store.ListMetricHourTrend(ctx, nodeID, from, to)
		if err != nil || foldErr != nil || !folded {
			t.Fatalf("trend error = %v, fold ran = %v, fold error = %v", err, folded, foldErr)
		}
		if len(rows) != 2 || !rows[0].BucketStart.Time.Equal(oldHour) || !rows[1].BucketStart.Time.Equal(newHour) {
			t.Fatalf("expected old and recent hour once each, got %+v", rows)
		}
	}
}

// historyWindow returns the closed window listing every row written since the
// test started.
func historyWindow() (Timestamp, Timestamp) {
	now := time.Now().UTC()
	return Timestamp{Time: now.Add(-1 * time.Hour)}, Timestamp{Time: now.Add(1 * time.Hour)}
}

// wideWindow covers nine days back so folded aggregates and aged buckets are
// visible to listing calls in retention tests.
func wideWindow() (Timestamp, Timestamp) {
	now := time.Now().UTC()
	return Timestamp{Time: now.Add(-9 * dayDuration(1))}, Timestamp{Time: now.Add(1 * time.Hour)}
}

func dayDuration(days int) time.Duration {
	return time.Duration(days) * 24 * time.Hour
}

func near(a, b float64) bool {
	d := a - b
	return d < 1e-9 && d > -1e-9
}

// sampleAt builds one raw history row for direct-insert fixtures.
func sampleAt(nodeID string, at Timestamp, usage *float64, load []float64, memTotal, memUsed, diskTotal, diskUsed, ticksTotal, ticksIdle uint64) MetricHistory {
	return MetricHistory{
		NodeID:           nodeID,
		SampledAt:        at,
		CPUUsagePercent:  usage,
		LoadAverage:      load,
		MemoryTotalBytes: memTotal,
		MemoryUsedBytes:  memUsed,
		DiskTotalBytes:   diskTotal,
		DiskUsedBytes:    diskUsed,
		CPUTicksTotal:    ticksTotal,
		CPUTicksIdle:     ticksIdle,
	}
}

// TestMonitorSettingsDefaultAndToggle covers the storage-layer switch: a missing
// row defaults enabled, disabling and enabling only flip the flag.
func TestMonitorSettingsDefaultAndToggle(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	enabled, err := store.GetMonitorEnabled(ctx, "agent-1")
	if err != nil || !enabled {
		t.Fatalf("default enabled = %v, err = %v", enabled, err)
	}
	if err := store.SetMonitorEnabled(ctx, "agent-1", false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	enabled, err = store.GetMonitorEnabled(ctx, "agent-1")
	if err != nil || enabled {
		t.Fatalf("after disable = %v, err = %v", enabled, err)
	}
	if err := store.SetMonitorEnabled(ctx, "agent-1", true); err != nil {
		t.Fatalf("enable: %v", err)
	}
	enabled, err = store.GetMonitorEnabled(ctx, "agent-1")
	if err != nil || !enabled {
		t.Fatalf("after enable = %v, err = %v", enabled, err)
	}
}

// TestAppendMetricHistoryCPUUsage walks a SaveNode sequence: the first sample
// has no previous row (NULL), a normal pair computes the delta percent, a
// restart rewinding counters stays NULL, a fully idle pair records a real 0, and
// missing ticks (0) record NULL gaps.
func TestAppendMetricHistoryCPUUsage(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()

	rounds := []struct {
		total uint64
		idle  uint64
	}{
		{total: 1000, idle: 800},  // first sample: no previous row
		{total: 2000, idle: 1500}, // active delta (2000-1500)-(1000-800)=300/1000 = 30%
		{total: 500, idle: 400},   // restart rewinds counters: gap
		{total: 600, idle: 500},   // fully idle: real 0
		{total: 0, idle: 0},       // ticks missing: gap
	}
	wants := []struct {
		set   bool
		value float64
	}{
		{set: false, value: 0},
		{set: true, value: 30},
		{set: false, value: 0},
		{set: true, value: 0},
		{set: false, value: 0},
	}

	for _, round := range rounds {
		node.Metrics.CPUTicksTotal = round.total
		node.Metrics.CPUTicksIdle = round.idle
		if err := store.SaveNode(ctx, node); err != nil {
			t.Fatalf("save node ticks (%d,%d): %v", round.total, round.idle, err)
		}
	}

	from, to := historyWindow()
	rows, err := store.ListMetricHistory(ctx, node.ID, from, to)
	if err != nil {
		t.Fatalf("list metric history: %v", err)
	}
	if len(rows) != len(rounds) {
		t.Fatalf("history rows = %d, want %d", len(rows), len(rounds))
	}
	for i, row := range rows {
		want := wants[i]
		if want.set {
			if row.CPUUsagePercent == nil {
				t.Fatalf("row %d: cpu usage NULL, want %.0f", i, want.value)
			}
			if !near(*row.CPUUsagePercent, want.value) {
				t.Fatalf("row %d: cpu usage = %v, want %v", i, *row.CPUUsagePercent, want.value)
			}
		} else if row.CPUUsagePercent != nil {
			t.Fatalf("row %d: cpu usage = %v, want NULL gap", i, *row.CPUUsagePercent)
		}
		if row.CPUTicksTotal != rounds[i].total || row.CPUTicksIdle != rounds[i].idle {
			t.Fatalf("row %d: stored ticks = (%d,%d), want (%d,%d)", i, row.CPUTicksTotal, row.CPUTicksIdle, rounds[i].total, rounds[i].idle)
		}
	}

	// The first sample of an untouched node records zero reachability counts and
	// the explicit no-certificate value.
	if rows[0].ReachabilityOK != 0 || rows[0].ReachabilityUnreachable != 0 || rows[0].ReachabilityUnknown != 0 {
		t.Fatalf("first row reachability counts = (%d,%d,%d), want zeros", rows[0].ReachabilityOK, rows[0].ReachabilityUnreachable, rows[0].ReachabilityUnknown)
	}
	if rows[0].CertMinDaysLeft != CertDaysNoCert {
		t.Fatalf("first row cert days = %d, want sentinel %d", rows[0].CertMinDaysLeft, CertDaysNoCert)
	}
}

// TestMonitorDisabledSkipsAppend: disabling keeps history untouched; both the
// snapshot hook and the standalone append skip writing while disabled.
func TestMonitorDisabledSkipsAppend(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()

	node.Metrics.CPUTicksTotal = 100
	node.Metrics.CPUTicksIdle = 50
	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("save node: %v", err)
	}
	from, to := historyWindow()
	rows, err := store.ListMetricHistory(ctx, node.ID, from, to)
	if err != nil || len(rows) != 1 {
		t.Fatalf("initial rows = %d, err = %v", len(rows), err)
	}
	storedTicks := rows[0].CPUTicksTotal

	if err := store.SetMonitorEnabled(ctx, node.ID, false); err != nil {
		t.Fatalf("disable: %v", err)
	}
	node.Metrics.CPUTicksTotal = 999
	node.Metrics.CPUTicksIdle = 900
	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("save node while disabled: %v", err)
	}
	if err := store.AppendMetricHistory(ctx, node); err != nil {
		t.Fatalf("append while disabled: %v", err)
	}
	rows, err = store.ListMetricHistory(ctx, node.ID, from, to)
	if err != nil {
		t.Fatalf("list after disabled saves: %v", err)
	}
	if len(rows) != 1 || rows[0].CPUTicksTotal != storedTicks {
		t.Fatalf("history changed while disabled: rows = %d, ticks = %d", len(rows), rows[0].CPUTicksTotal)
	}
	// The latest snapshot itself still updates.
	got, err := store.GetNode(ctx, node.ID)
	if err != nil {
		t.Fatalf("get node: %v", err)
	}
	if got.Metrics.CPUTicksTotal != 999 {
		t.Fatalf("latest snapshot ticks = %d, want 999", got.Metrics.CPUTicksTotal)
	}
}

// TestMetricHealthCounters: reachability of the node's websites and the smallest
// certificate remaining validity are recorded with the sample; nodes without
// certificates use the explicit sentinel and expired certificates stay negative.
func TestMetricHealthCounters(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()

	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("save node: %v", err)
	}

	for _, domain := range []struct{ id, domain string }{
		{"w1", "a.test"}, {"w2", "b.test"}, {"w3", "c.test"},
	} {
		website := types.Website{
			ID: domain.id, NodeID: node.ID, Domain: domain.domain,
			TargetType: "tcp", Target: "127.0.0.1:9000", ProxyHost: "127.0.0.1:9000", State: "active",
		}
		if err := store.CreateWebsite(ctx, website); err != nil {
			t.Fatalf("create website %s: %v", domain.id, err)
		}
	}
	reports := []types.WebsiteReachabilityReport{
		{ID: "w1", Status: types.WebsiteReachOK},
		{ID: "w2", Status: types.WebsiteReachUnreachable},
	}
	if err := store.SaveWebsiteReachability(ctx, node.ID, reports); err != nil {
		t.Fatalf("save reachability: %v", err)
	}

	base := time.Now().UTC()
	for _, cert := range []struct {
		id       string
		notAfter Timestamp
	}{
		{"cert-1", Timestamp{Time: base.Add(10 * time.Hour)}}, // still valid, would floor to 0 days
		{"cert-2", Timestamp{Time: base.Add(-5 * time.Hour)}}, // expired: floors to -1 day
	} {
		record := SSLCertificate{
			ID: cert.id, NodeID: node.ID, Domain: cert.id + ".test", Status: "active",
			ValidationMode: "http", AltDomains: []string{}, Files: []types.SSLCertFile{},
			Deployments: []types.SSLDeployment{}, DeployWebsiteIDs: []string{}, ChallengeRecords: []types.SSLChallengeRecord{},
			CreatedAt: Timestamp{Time: base}, UpdatedAt: Timestamp{Time: base},
			NotAfter: &cert.notAfter,
		}
		if err := store.db.Create(&record).Error; err != nil {
			t.Fatalf("insert certificate %s: %v", cert.id, err)
		}
	}

	node.Metrics.CPUTicksTotal = 0
	node.Metrics.CPUTicksIdle = 0
	if err := store.AppendMetricHistory(ctx, node); err != nil {
		t.Fatalf("append sample: %v", err)
	}

	from, to := historyWindow()
	rows, err := store.ListMetricHistory(ctx, node.ID, from, to)
	if err != nil {
		t.Fatalf("list metric history: %v", err)
	}
	if len(rows) < 2 {
		t.Fatalf("history rows = %d, want at least 2", len(rows))
	}
	last := rows[len(rows)-1]
	if last.ReachabilityOK != 1 || last.ReachabilityUnreachable != 1 || last.ReachabilityUnknown != 1 {
		t.Fatalf("reachability counts = (%d,%d,%d), want (1,1,1)", last.ReachabilityOK, last.ReachabilityUnreachable, last.ReachabilityUnknown)
	}
	if last.CertMinDaysLeft != -1 {
		t.Fatalf("cert min days = %d, want -1 (expired certificate negative)", last.CertMinDaysLeft)
	}

	// Agent-local history cannot know control-center website or certificate state.
	// An Agent node writes no history via its snapshot path (gated to local nodes —
	// see TestAgentHeartbeatNoMainDBHistory), so this node-local counter check appends
	// explicitly like the agent-side store would through AppendMetricHistory.
	agent := testNode()
	agent.ID = "agent-none"
	agent.ConnectionType = "agent"
	if err := store.SaveNode(ctx, agent); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	if err := store.AppendMetricHistory(ctx, agent); err != nil {
		t.Fatalf("agent-local append: %v", err)
	}
	rows, err = store.ListMetricHistory(ctx, agent.ID, from, to)
	if err != nil || len(rows) != 1 {
		t.Fatalf("agent history rows = %d, err = %v", len(rows), err)
	}
	if rows[0].ReachabilityOK != -1 || rows[0].ReachabilityUnreachable != 0 || rows[0].ReachabilityUnknown != 0 || rows[0].CertMinDaysLeft != CertDaysNoCert {
		t.Fatalf("empty node counters = (%d,%d,%d,%d)", rows[0].ReachabilityOK, rows[0].ReachabilityUnreachable, rows[0].ReachabilityUnknown, rows[0].CertMinDaysLeft)
	}
}

// TestFoldMetricHistory: rows whose 1-hour bucket has fully passed the 24-hour
// retention are folded into one aggregate with per-metric min/avg/max and dropped
// from the detail table; recent rows stay untouched.
func TestFoldMetricHistory(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	nodeID := "fold-node"

	base := time.Now().UTC()
	bucket := floorHour(base.Add(-26 * time.Hour))
	samples := []MetricHistory{
		sampleAt(nodeID, Timestamp{Time: bucket.Add(10 * time.Minute)}, nil, []float64{0.5, 1, 1.5}, 9999, 100, 8888, 10, 1000, 800),
		sampleAt(nodeID, Timestamp{Time: bucket.Add(20 * time.Minute)}, float64ref(40), []float64{2, 3, 4}, 9999, 200, 8888, 20, 1000, 700),
		sampleAt(nodeID, Timestamp{Time: bucket.Add(30 * time.Minute)}, float64ref(10), []float64{}, 9999, 300, 8888, 30, 1000, 600),
	}
	recent := sampleAt(nodeID, Timestamp{Time: floorHour(base.Add(-23 * time.Hour)).Add(10 * time.Minute)}, float64ref(1), []float64{0}, 9999, 400, 8888, 40, 1000, 500)

	for index := range samples {
		if err := store.db.Create(&samples[index]).Error; err != nil {
			t.Fatalf("insert sample: %v", err)
		}
	}
	if err := store.db.Create(&recent).Error; err != nil {
		t.Fatalf("insert recent sample: %v", err)
	}

	pruned, err := store.PruneMetricHistory(ctx, nodeID)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if pruned.DetailRemoved != 3 || pruned.BucketsFolded != 1 || pruned.AggregateRemoved != 0 {
		t.Fatalf("prune counts = %+v, want detail 3 folded 1 aggregate 0", pruned)
	}

	from, to := wideWindow()
	aggregates, err := store.ListMetricAggregates(ctx, nodeID, from, to)
	if err != nil {
		t.Fatalf("list aggregates: %v", err)
	}
	if len(aggregates) != 1 {
		t.Fatalf("aggregates = %d, want 1", len(aggregates))
	}
	agg := aggregates[0]
	if agg.BucketStart.Time != bucket || agg.SampleCount != 3 {
		t.Fatalf("bucket = %v count = %d, want %v and 3", agg.BucketStart.Time, agg.SampleCount, bucket)
	}
	if agg.CPUUsageMin == nil || agg.CPUUsageAvg == nil || agg.CPUUsageMax == nil {
		t.Fatalf("cpu aggregate has NULL despite computable samples")
	}
	if !near(*agg.CPUUsageMin, 10) || !near(*agg.CPUUsageAvg, 25) || !near(*agg.CPUUsageMax, 40) {
		t.Fatalf("cpu min/avg/max = %v/%v/%v, want 10/25/40", *agg.CPUUsageMin, *agg.CPUUsageAvg, *agg.CPUUsageMax)
	}
	if !nearArray(agg.LoadMin, []float64{0.5, 1, 1.5}) || !nearArray(agg.LoadAvg, []float64{1.25, 2, 2.75}) || !nearArray(agg.LoadMax, []float64{2, 3, 4}) {
		t.Fatalf("load min/avg/max = %v/%v/%v", agg.LoadMin, agg.LoadAvg, agg.LoadMax)
	}
	if agg.MemoryUsedMin != 100 || agg.MemoryUsedAvg != 200 || agg.MemoryUsedMax != 300 {
		t.Fatalf("memory used min/avg/max = %d/%d/%d, want 100/200/300", agg.MemoryUsedMin, agg.MemoryUsedAvg, agg.MemoryUsedMax)
	}
	if agg.DiskUsedMin != 10 || agg.DiskUsedAvg != 20 || agg.DiskUsedMax != 30 {
		t.Fatalf("disk used min/avg/max = %d/%d/%d, want 10/20/30", agg.DiskUsedMin, agg.DiskUsedAvg, agg.DiskUsedMax)
	}

	remaining, err := store.ListMetricHistory(ctx, nodeID, from, to)
	if err != nil {
		t.Fatalf("list remaining rows: %v", err)
	}
	if len(remaining) != 1 || remaining[0].SampledAt.Time != recent.SampledAt.Time {
		t.Fatalf("remaining rows = %d, want only the unexpired-bucket row", len(remaining))
	}
}

// TestDropAgedAggregates: aggregate buckets fully older than the 7-day retention
// are dropped; newer ones stay.
func TestDropAgedAggregates(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	nodeID := "aged-node"

	base := time.Now().UTC()
	aged := &MetricAggregate{NodeID: nodeID, BucketStart: Timestamp{Time: floorHour(base.Add(-dayDuration(8)))}, SampleCount: 5, LoadMin: []float64{}, LoadAvg: []float64{}, LoadMax: []float64{}}
	recent := &MetricAggregate{NodeID: nodeID, BucketStart: Timestamp{Time: floorHour(base.Add(-dayDuration(6)))}, SampleCount: 2, LoadMin: []float64{}, LoadAvg: []float64{}, LoadMax: []float64{}}
	for _, agg := range []*MetricAggregate{aged, recent} {
		if err := store.db.Create(agg).Error; err != nil {
			t.Fatalf("insert aggregate: %v", err)
		}
	}

	pruned, err := store.PruneMetricHistory(ctx, nodeID)
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if pruned.AggregateRemoved != 1 || pruned.DetailRemoved != 0 || pruned.BucketsFolded != 0 {
		t.Fatalf("prune counts = %+v, want aggregate 1 detail 0 folded 0", pruned)
	}

	from, to := wideWindow()
	rows, err := store.ListMetricAggregates(ctx, nodeID, from, to)
	if err != nil {
		t.Fatalf("list aggregates: %v", err)
	}
	if len(rows) != 1 || rows[0].BucketStart.Time != recent.BucketStart.Time {
		t.Fatalf("kept aggregates = %d, want only the within-retention bucket", len(rows))
	}
}

// TestDeleteNodeClearsMonitoringData: removing a node drops its history rows,
// aggregates and monitoring switch row.
func TestDeleteNodeClearing(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()
	node.ID = "agent-del"
	node.ConnectionType = "agent"

	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatalf("save node: %v", err)
	}
	if err := store.SetMonitorEnabled(ctx, node.ID, false); err != nil {
		t.Fatalf("disable monitor: %v", err)
	}
	base := time.Now().UTC()
	agg := &MetricAggregate{NodeID: node.ID, BucketStart: Timestamp{Time: floorHour(base)}, SampleCount: 1, LoadMin: []float64{}, LoadAvg: []float64{}, LoadMax: []float64{}}
	if err := store.db.Create(agg).Error; err != nil {
		t.Fatalf("insert aggregate: %v", err)
	}

	if err := store.DeleteNode(ctx, node.ID); err != nil {
		t.Fatalf("delete node: %v", err)
	}
	for _, model := range []string{"metric_histories", "metric_aggregates", "monitor_settings"} {
		var count int64
		if err := store.db.Table(model).Where("node_id = ?", node.ID).Count(&count).Error; err != nil {
			t.Fatalf("count %s: %v", model, err)
		}
		if count != 0 {
			t.Errorf("%s rows after delete = %d, want 0", model, count)
		}
	}
}

// TestAgentHeartbeatNoMainDBHistory gates the snapshot write hook to local nodes:
// an Agent heartbeat (EnrollAgent + SaveAgentNode) updates the latest snapshot in
// the main database but keeps zero history rows there — the node's own monitoring
// file collects its history (stage 3). The explicit AppendMetricHistory used by
// that node-local store still accepts the agent-typed node.
func TestAgentHeartbeatNoMainDBHistory(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.CreateEnrollment(ctx, "gate-token", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create enrollment: %v", err)
	}
	metrics := types.Metrics{LoadAverage: []float64{0.1, 0.2, 0.3}, MemoryTotal: 1000, MemoryUsed: 500, DiskTotal: 900, DiskUsed: 300, CPUTicksTotal: 100000, CPUTicksIdle: 90000}
	proposed := types.Node{Name: "edge", Hostname: "edge", OS: "Linux", Arch: "x86_64", Metrics: metrics}
	nodeID, _, err := store.EnrollAgent(ctx, "gate-token", proposed)
	if err != nil {
		t.Fatalf("enroll agent: %v", err)
	}
	coverage, err := store.GetMetricCoverage(ctx, nodeID)
	if err != nil {
		t.Fatalf("coverage after enroll: %v", err)
	}
	if coverage.SamplesCount != 0 {
		t.Fatalf("history after enroll = %d rows, want 0 (agent heartbeat must not append in the main DB)", coverage.SamplesCount)
	}
	reported := types.Node{ID: nodeID, Name: "edge", Hostname: "edge", OS: "Linux", Arch: "x86_64", Metrics: metrics}
	if err := store.SaveAgentNode(ctx, reported); err != nil {
		t.Fatalf("heartbeat save: %v", err)
	}
	seen, err := store.GetNode(ctx, nodeID)
	if err != nil || seen.Status != "online" || seen.ConnectionType != "agent" {
		t.Fatalf("snapshot row = status %q type %q err %v, want online agent (heartbeat snapshot must still update)", seen.Status, seen.ConnectionType, err)
	}
	coverage, err = store.GetMetricCoverage(ctx, nodeID)
	if err != nil || coverage.SamplesCount != 0 || coverage.AggregatesCount != 0 {
		t.Fatalf("history after heartbeat = %+v err = %v, want empty", coverage, err)
	}

	// The node-local store path (stage 3 agent process) appends for the same id:
	// AppendMetricHistory itself is not connection-type gated — only the snapshot
	// write hook is.
	if err := store.AppendMetricHistory(ctx, reported); err != nil {
		t.Fatalf("agent-local append: %v", err)
	}
	coverage, err = store.GetMetricCoverage(ctx, nodeID)
	if err != nil || coverage.SamplesCount != 1 {
		t.Fatalf("history after explicit append = %+v err = %v, want one row", coverage, err)
	}
}

// TestListMetricWindowsAndCoverage: window listing returns in-window rows ordered
// by time and coverage reports first/last times with counts.
func TestListMetricWindowsAndCoverage(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()

	for total := uint64(1); total <= 3; total++ {
		node.Metrics.CPUTicksTotal = total * 1000
		node.Metrics.CPUTicksIdle = total * 500
		if err := store.SaveNode(ctx, node); err != nil {
			t.Fatalf("save sample %d: %v", total, err)
		}
	}

	from, to := historyWindow()
	rows, err := store.ListMetricHistory(ctx, node.ID, from, to)
	if err != nil || len(rows) != 3 {
		t.Fatalf("rows = %d, err = %v", len(rows), err)
	}
	for i := 1; i < len(rows); i++ {
		if !rows[i-1].SampledAt.Time.Before(rows[i].SampledAt.Time) {
			t.Fatalf("rows not ordered ascending at index %d", i)
		}
	}

	// A window bounded by midpoints between adjacent samples returns only the
	// middle one; samples land milliseconds apart, so midpoints are safe.
	midLow := rows[0].SampledAt.Time.Add(time.Duration(rows[1].SampledAt.Time.Sub(rows[0].SampledAt.Time).Nanoseconds() / 2))
	midHigh := rows[1].SampledAt.Time.Add(time.Duration(rows[2].SampledAt.Time.Sub(rows[1].SampledAt.Time).Nanoseconds() / 2))
	fromTs := Timestamp{Time: midLow}
	toTs := Timestamp{Time: midHigh}
	windowed, err := store.ListMetricHistory(ctx, node.ID, fromTs, toTs)
	if err != nil {
		t.Fatalf("window list: %v", err)
	}
	if len(windowed) != 1 || windowed[0].SampledAt.Time != rows[1].SampledAt.Time {
		t.Fatalf("window rows = %d, want the middle sample only", len(windowed))
	}

	coverage, err := store.GetMetricCoverage(ctx, node.ID)
	if err != nil {
		t.Fatalf("coverage: %v", err)
	}
	if coverage.SamplesCount != 3 || coverage.AggregatesCount != 0 {
		t.Fatalf("counts = (%d,%d), want (3,0)", coverage.SamplesCount, coverage.AggregatesCount)
	}
	if coverage.SamplesFirst == nil || coverage.SamplesLast == nil {
		t.Fatalf("coverage first/last missing")
	}
	if coverage.SamplesFirst.Time != rows[0].SampledAt.Time || coverage.SamplesLast.Time != rows[2].SampledAt.Time {
		t.Fatalf("coverage bounds mismatch listing")
	}
	if coverage.AggregatesFirst != nil || coverage.AggregatesLast != nil {
		t.Fatalf("aggregate bounds expected nil without folded data")
	}
}

// cpuUsagePercent guards: missing ticks, rewound counters and impossible idle
// deltas all yield no value instead of a bogus 0.
func TestCPUUsagePercentGuards(t *testing.T) {
	cases := []struct {
		name                             string
		prevTotal, prevIdle, total, idle uint64
		wantValue                        float64
		wantOk                           bool
	}{
		{name: "normal", prevTotal: 1000, prevIdle: 800, total: 2000, idle: 1500, wantValue: 30, wantOk: true},
		{name: "fully idle", prevTotal: 100, prevIdle: 50, total: 200, idle: 150, wantValue: 0, wantOk: true},
		{name: "current ticks missing", prevTotal: 1000, prevIdle: 800, total: 0, idle: 0, wantValue: 0, wantOk: false},
		{name: "previous ticks missing", prevTotal: 0, prevIdle: 0, total: 2000, idle: 1500, wantValue: 0, wantOk: false},
		{name: "counters rewound after restart", prevTotal: 2000, prevIdle: 1500, total: 1000, idle: 800, wantValue: 0, wantOk: false},
		{name: "same counters", prevTotal: 1000, prevIdle: 800, total: 1000, idle: 900, wantValue: 0, wantOk: false},
		{name: "idle delta exceeds total delta", prevTotal: 1000, prevIdle: 500, total: 1100, idle: 900, wantValue: 0, wantOk: false},
	}
	for _, tc := range cases {
		value, ok := cpuUsagePercent(tc.prevTotal, tc.prevIdle, tc.total, tc.idle)
		if ok != tc.wantOk {
			t.Errorf("%s: ok = %v, want %v", tc.name, ok, tc.wantOk)
			continue
		}
		if ok && !near(value, tc.wantValue) {
			t.Errorf("%s: value = %v, want %v", tc.name, value, tc.wantValue)
		}
	}
}

func float64ref(value float64) *float64 {
	return &value
}

func nearArray(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !near(a[i], b[i]) {
			return false
		}
	}
	return true
}
