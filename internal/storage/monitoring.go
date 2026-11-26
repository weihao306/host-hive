package storage

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"host-hive/pkg/types"
)

// 监控历史保留固定策略: raw detail samples kept 24 hours, older rows folded into
// 1-hour aggregate buckets kept 7 days. Fold and drop run from the history append
// path with bounded work per call; no separate scheduler.
const (
	metricDetailRetention    = 24 * time.Hour
	metricAggregateBucket    = 1 * time.Hour
	metricAggregateRetention = 7 * 24 * time.Hour
)

// CertDaysNoCert is the explicit value in history when the node has no certificate
// row with a reported expiry; it stays far below any plausible remaining-days range
// so expired certificates (negative values) are not confused with it.
const CertDaysNoCert = -(1 << 30)

// MetricRetention returns the fixed retention policy as display data (hours and
// days), so API responses and pages can show the keep window without copying
// literal constants from this module.
func MetricRetention() (detailHours, aggregateBucketHours, aggregateDays int) {
	return int(metricDetailRetention / time.Hour),
		int(metricAggregateBucket / time.Hour),
		int(metricAggregateRetention / (24 * time.Hour))
}

// MetricHistory is one node monitoring history sample row. CPU usage percent is
// computed at append time by differencing cumulative /proc/stat counters against
// the previous history row of the node; when not computable (no previous row,
// missing ticks, or restart making deltas invalid) it is stored as SQL NULL: a -1
// sentinel would collide with a real 0 percent and every SQL aggregate would need
// to exclude it, while NULL is the native missing value, reads back as nil, and
// draws a gap in the trend.
type MetricHistory struct {
	NodeID           string    `gorm:"primaryKey;size:64"`
	SampledAt        Timestamp `gorm:"primaryKey;column:sampled_at;type:text"`
	CPUUsagePercent  *float64  `gorm:"column:cpu_usage_percent;type:real"`
	LoadAverage      []float64 `gorm:"column:load_average;serializer:json;type:text;not null;default:'[]'"`
	MemoryTotalBytes uint64    `gorm:"column:memory_total_bytes;not null"`
	MemoryUsedBytes  uint64    `gorm:"column:memory_used_bytes;not null"`
	DiskTotalBytes   uint64    `gorm:"column:disk_total_bytes;not null"`
	DiskUsedBytes    uint64    `gorm:"column:disk_used_bytes;not null"`
	CPUTicksTotal    uint64    `gorm:"column:cpu_ticks_total;not null"`
	CPUTicksIdle     uint64    `gorm:"column:cpu_ticks_idle;not null"`
	// 节点健康 counters at sample time, read from the existing Website and
	// SSLCertificate tables inside the same transaction; they back the snapshot
	// diff table of later stages.
	ReachabilityOK          int `gorm:"column:reachability_ok;type:integer;not null"`
	ReachabilityUnreachable int `gorm:"column:reachability_unreachable;type:integer;not null"`
	ReachabilityUnknown     int `gorm:"column:reachability_unknown;type:integer;not null"`
	CertMinDaysLeft         int `gorm:"column:cert_min_days_left;type:integer;not null"`
}

// MetricAggregate is one folded 1-hour bucket of expired detail rows: per-metric
// min/avg/max plus the sample count. CPU columns are all NULL when the bucket
// contained no computable usage value. Load averages fold element-wise; buckets
// without an element store 0 for that index. Memory and disk totals do not vary
// within a short window, so aggregates keep only used bytes.
type MetricAggregate struct {
	NodeID        string    `gorm:"primaryKey;size:64"`
	BucketStart   Timestamp `gorm:"primaryKey;column:bucket_start;type:text"`
	SampleCount   int       `gorm:"column:sample_count;type:integer;not null"`
	CPUUsageMin   *float64  `gorm:"column:cpu_usage_min;type:real"`
	CPUUsageAvg   *float64  `gorm:"column:cpu_usage_avg;type:real"`
	CPUUsageMax   *float64  `gorm:"column:cpu_usage_max;type:real"`
	LoadMin       []float64 `gorm:"column:load_min;serializer:json;type:text;not null;default:'[]'"`
	LoadAvg       []float64 `gorm:"column:load_avg;serializer:json;type:text;not null;default:'[]'"`
	LoadMax       []float64 `gorm:"column:load_max;serializer:json;type:text;not null;default:'[]'"`
	MemoryUsedMin uint64    `gorm:"column:memory_used_min;not null"`
	MemoryUsedAvg uint64    `gorm:"column:memory_used_avg;not null"`
	MemoryUsedMax uint64    `gorm:"column:memory_used_max;not null"`
	DiskUsedMin   uint64    `gorm:"column:disk_used_min;not null"`
	DiskUsedAvg   uint64    `gorm:"column:disk_used_avg;not null"`
	DiskUsedMax   uint64    `gorm:"column:disk_used_max;not null"`
}

// metricAggregateColumns are the aggregate value columns; updates list them
// explicitly so zero and NULL values are written as-is.
var metricAggregateColumns = []string{
	"sample_count", "cpu_usage_min", "cpu_usage_avg", "cpu_usage_max",
	"load_min", "load_avg", "load_max",
	"memory_used_min", "memory_used_avg", "memory_used_max",
	"disk_used_min", "disk_used_avg", "disk_used_max",
}

// MonitorSetting is the per-node monitoring history switch. A missing row means
// enabled, matching the file page setting shape; when disabled existing history
// stays untouched and sampling skips the append. Enabling only flips the flag
// (an immediate sample on enable belongs to a later server stage). The row stays
// in the control-center main database for every node type: the switch is control-plane
// single source of truth; an Agent learns its state via the pull channel and only
// mirrors it in memory. The Agent-side metrics file may contain this table (shared
// Store schema) but must never read or write it there.
type MonitorSetting struct {
	NodeID    string    `gorm:"primaryKey;size:64"`
	Enabled   bool      `gorm:"not null"`
	UpdatedAt Timestamp `gorm:"column:updated_at;type:text;not null"`
}

// GetMonitorEnabled returns whether monitoring history collection is enabled for
// the node; without a stored row it defaults to enabled.
func (s *Store) GetMonitorEnabled(ctx context.Context, nodeID string) (bool, error) {
	var record MonitorSetting
	err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Take(&record).Error
	if err == gorm.ErrRecordNotFound {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("get monitor setting: %w", err)
	}
	return record.Enabled, nil
}

// SetMonitorEnabled writes the monitoring switch for the node. Disabling keeps
// existing history rows untouched; enabling only flips the flag.
func (s *Store) SetMonitorEnabled(ctx context.Context, nodeID string, enabled bool) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := MonitorSetting{NodeID: nodeID, Enabled: enabled, UpdatedAt: now}
	// 显式列列表：GORM 时 zero-false 时 column 时 default 时 skip，false 时 不写。
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "updated_at"}),
	}).Select("node_id", "enabled", "updated_at").Create(&record).Error
	if err != nil {
		return fmt.Errorf("set monitor setting: %w", err)
	}
	return nil
}

// AppendMetricHistory appends one sample row for a node outside the node snapshot
// write; it is equivalent to the append inside SaveNode and saveNodeTx. The path
// reads the previous history row before writing, so it wraps retryOnBusy.
// Disabled nodes skip the append and return success without touching history;
// unknown node ids return ErrNodeNotFound. Not gated by connection type — only
// the snapshot write hook is (the Agent-side store calls this for its own rows).
func (s *Store) AppendMetricHistory(ctx context.Context, node types.Node) error {
	return s.AppendMetricHistoryAt(ctx, node, Timestamp{Time: time.Now().UTC()})
}

// AppendMetricHistoryAt appends the sample explicitly stamped with sampledAt. The
// Agent-side sampler uses it so busy-retry attempts keep the original collection
// timestamp, and it supports direct backdated fixtures (retention behaviour on a
// node-local file is verified through this entry).
func (s *Store) AppendMetricHistoryAt(ctx context.Context, node types.Node, sampledAt Timestamp) error {
	return retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			return appendMetricHistoryTx(tx, node, sampledAt)
		})
	})
}

// MetricPruneResult reports what one fold/drop pass changed: detail rows removed
// from the history table, hour buckets written into the aggregate table, and
// aggregate rows dropped past the aggregate retention. The append path ignores
// the counts; the cleanup API returns them for the operator to confirm.
type MetricPruneResult struct {
	DetailRemoved    int
	BucketsFolded    int
	AggregateRemoved int
}

// PruneMetricHistory folds detail rows older than the detail retention into 1-hour
// aggregates and drops aggregates older than the aggregate retention. The append
// path calls it after each sample; it is exposed so callers can reclaim rows after
// a settings change or a long offline period and report what was removed. It reads
// before writing, so it wraps retryOnBusy.
func (s *Store) PruneMetricHistory(ctx context.Context, nodeID string) (MetricPruneResult, error) {
	var result MetricPruneResult
	err := retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) (innerErr error) {
			result, innerErr = foldMetricHistoryTx(tx, nodeID, time.Now().UTC())
			return innerErr
		})
	})
	if err != nil {
		return MetricPruneResult{}, err
	}
	return result, nil
}

// ListMetricHourTrend reads persisted buckets and the live tail in one snapshot,
// so a concurrent retention fold cannot move an hour between the two reads.
func (s *Store) ListMetricHourTrend(ctx context.Context, nodeID string, from, to Timestamp) ([]MetricAggregate, error) {
	var rows []MetricHistory
	var aggregates []MetricAggregate
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		aggregates, err = listMetricAggregates(tx, nodeID, from, to)
		if err != nil {
			return err
		}
		rows, err = listMetricHistory(tx, nodeID, from, to)
		return err
	})
	if err != nil {
		return nil, err
	}
	var buckets []hourBucket
	for _, row := range rows {
		start := floorHour(row.SampledAt.Time)
		key := start.Unix()
		if len(buckets) == 0 || buckets[len(buckets)-1].start != key {
			buckets = append(buckets, hourBucket{start: key})
		}
		buckets[len(buckets)-1].rows = append(buckets[len(buckets)-1].rows, row)
	}
	for _, bucket := range buckets {
		bucketStart := time.Unix(bucket.start, 0).UTC()
		aggregates = append(aggregates, foldBucket(nodeID, Timestamp{Time: bucketStart}, bucket.rows))
	}
	return aggregates, nil
}

// ListMetricHistory returns raw sample rows of the node within the closed
// window [from, to], ordered by sampled_at ascending.
func (s *Store) ListMetricHistory(ctx context.Context, nodeID string, from, to Timestamp) ([]MetricHistory, error) {
	return listMetricHistory(s.db.WithContext(ctx), nodeID, from, to)
}

func listMetricHistory(db *gorm.DB, nodeID string, from, to Timestamp) ([]MetricHistory, error) {
	var rows []MetricHistory
	err := db.
		Where("node_id = ? AND sampled_at >= ? AND sampled_at <= ?", nodeID, from, to).
		Order("sampled_at ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list metric history: %w", err)
	}
	return rows, nil
}

// ListMetricAggregates returns folded aggregate rows of the node whose bucket
// start lies within the closed window [from, to], ordered by bucket_start
// ascending.
func (s *Store) ListMetricAggregates(ctx context.Context, nodeID string, from, to Timestamp) ([]MetricAggregate, error) {
	return listMetricAggregates(s.db.WithContext(ctx), nodeID, from, to)
}

func listMetricAggregates(db *gorm.DB, nodeID string, from, to Timestamp) ([]MetricAggregate, error) {
	var rows []MetricAggregate
	err := db.
		Where("node_id = ? AND bucket_start >= ? AND bucket_start <= ?", nodeID, from, to).
		Order("bucket_start ASC").
		Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("list metric aggregates: %w", err)
	}
	return rows, nil
}

// MetricCoverage describes how much history a node has without listing rows:
// the first and last sample or bucket time and the row counts of both tables.
// The database file size is intentionally not included in this stage.
type MetricCoverage struct {
	NodeID          string
	SamplesFirst    *Timestamp
	SamplesLast     *Timestamp
	SamplesCount    int64
	AggregatesFirst *Timestamp
	AggregatesLast  *Timestamp
	AggregatesCount int64
}

// GetMetricCoverage returns the monitoring history coverage of a node: first and
// last times and row counts of both tables; empty tables leave nil bounds and
// zero counts.
func (s *Store) GetMetricCoverage(ctx context.Context, nodeID string) (MetricCoverage, error) {
	coverage := MetricCoverage{NodeID: nodeID}

	var first, last MetricHistory
	err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("sampled_at ASC").Take(&first).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return coverage, fmt.Errorf("get metric history first row: %w", err)
	}
	if err == nil {
		coverage.SamplesFirst = &first.SampledAt
		lastErr := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("sampled_at DESC").Take(&last).Error
		if lastErr != nil && lastErr != gorm.ErrRecordNotFound {
			return coverage, fmt.Errorf("get metric history last row: %w", lastErr)
		}
		coverage.SamplesLast = &last.SampledAt
	}
	samplesCount := int64(0)
	if err := s.db.WithContext(ctx).Model(&MetricHistory{}).Where("node_id = ?", nodeID).Count(&samplesCount).Error; err != nil {
		return coverage, fmt.Errorf("count metric history: %w", err)
	}
	coverage.SamplesCount = samplesCount

	var firstAgg, lastAgg MetricAggregate
	err = s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("bucket_start ASC").Take(&firstAgg).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return coverage, fmt.Errorf("get metric aggregate first row: %w", err)
	}
	if err == nil {
		coverage.AggregatesFirst = &firstAgg.BucketStart
		lastErr := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("bucket_start DESC").Take(&lastAgg).Error
		if lastErr != nil && lastErr != gorm.ErrRecordNotFound {
			return coverage, fmt.Errorf("get metric aggregate last row: %w", lastErr)
		}
		coverage.AggregatesLast = &lastAgg.BucketStart
	}
	aggregatesCount := int64(0)
	if err := s.db.WithContext(ctx).Model(&MetricAggregate{}).Where("node_id = ?", nodeID).Count(&aggregatesCount).Error; err != nil {
		return coverage, fmt.Errorf("count metric aggregates: %w", err)
	}
	coverage.AggregatesCount = aggregatesCount
	return coverage, nil
}

// MetricRangeWindow maps the API range parameter to a window length; unknown
// values are a caller error. Shared by the console trends/export routes and the
// Agent-side pull channel so both ends accept exactly the same windows.
func MetricRangeWindow(raw string) (time.Duration, error) {
	durations := map[string]time.Duration{
		"1h": time.Hour,
		"6h": 6 * time.Hour,
		"24h": 24 * time.Hour,
		"7d": 7 * 24 * time.Hour,
	}
	window, ok := durations[raw]
	if !ok {
		return 0, fmt.Errorf("range must be one of 1h, 6h, 24h, 7d")
	}
	return window, nil
}

// MetricDefaultInterval is the documented interval default: detail rows are kept
// for exactly 24 hours, so every window up to that retention bound (1h/6h/24h)
// defaults to raw detail — matching the design mockup 「time range 24 h · point interval 30 s」;
// only 7d exceeds retention and defaults to folded hour buckets. The explicit
// interval override lives on the caller side (trends.go resolveInterval), which
// additionally rejects an explicit raw on 7d instead of serving a silently partial
// last-24h window.
func MetricDefaultInterval(window time.Duration) string {
	if window <= 24*time.Hour {
		return "raw"
	}
	return "hour"
}

// appendNodeHistoryTx is the node snapshot write hook: it appends history for
// local nodes only. Agent-node heartbeats share saveNodeTx, but their history
// belongs to the node's own monitoring database (opened by the agent process on
// its own host), so the control-center main database keeps zero history rows for
// agent nodes; the latest-snapshot upsert still runs as before.
func appendNodeHistoryTx(tx *gorm.DB, node types.Node, sampledAt Timestamp) error {
	if node.ConnectionType != "local" {
		return nil
	}
	return appendMetricHistoryTx(tx, node, sampledAt)
}

// EnsureNodeRow writes the minimal node row into a monitoring database when it
// does not exist yet; the Agent-side metrics store opens with this so history
// appends pass their unknown-node check without copying snapshots or settings
// into the node-local file. Existing rows keep their values (only updated_at
// refreshes).
func (s *Store) EnsureNodeRow(ctx context.Context, node types.Node) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := Node{
		ID:             node.ID,
		Name:           node.Name,
		Hostname:       node.Hostname,
		ConnectionType: node.ConnectionType,
		Status:         node.Status,
		OS:             node.OS,
		Arch:           node.Arch,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"updated_at"}),
	}).Create(&record).Error
	if err != nil {
		return fmt.Errorf("ensure node row: %w", err)
	}
	return nil
}

// CoveragePayload converts a storage coverage record into the response shape
// (RFC3339 texts, empty tables leave first/last out). Shared by the console status route and the Agent-side status report.
func CoveragePayload(coverage MetricCoverage) types.MonitoringCoverage {
	return types.MonitoringCoverage{
		SamplesCount:    coverage.SamplesCount,
		AggregatesCount: coverage.AggregatesCount,
		SamplesFirst:    timestampText(coverage.SamplesFirst),
		SamplesLast:     timestampText(coverage.SamplesLast),
		AggregatesFirst: timestampText(coverage.AggregatesFirst),
		AggregatesLast:  timestampText(coverage.AggregatesLast),
	}
}

// timestampText formats an optional history timestamp; nil becomes omitted.
func timestampText(ts *Timestamp) string {
	if ts == nil {
		return ""
	}
	return ts.Time.Format(time.RFC3339)
}

// appendMetricHistoryTx appends the sample row inside the caller's transaction
// and then folds and prunes with bounded work. If any history write fails the
// whole node snapshot transaction fails (fail-fast, per the project convention):
// the last successful snapshot is not half-updated, and the next sampling cycle
// retries the full write.
func appendMetricHistoryTx(tx *gorm.DB, node types.Node, sampledAt Timestamp) error {
	if !nodeRowExistsTx(tx, node.ID) {
		return ErrNodeNotFound
	}
	var setting MonitorSetting
	err := tx.Where("node_id = ?", node.ID).Take(&setting).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return err
	}
	if err != gorm.ErrRecordNotFound && !setting.Enabled {
		return nil
	}

	var prev MetricHistory
	prevFound := true
	err = tx.Where("node_id = ?", node.ID).Order("sampled_at DESC").Take(&prev).Error
	if err == gorm.ErrRecordNotFound {
		prevFound = false
	} else if err != nil {
		return err
	}

	var cpuUsage *float64
	if prevFound && node.Metrics.CPUTicksTotal != 0 && prev.CPUTicksTotal != 0 {
		percent, ok := cpuUsagePercent(prev.CPUTicksTotal, prev.CPUTicksIdle, node.Metrics.CPUTicksTotal, node.Metrics.CPUTicksIdle)
		if ok {
			cpuUsage = &percent
		}
	}

	reachability := reachabilityCounts{ok: -1}
	certDays := CertDaysNoCert
	if node.ConnectionType != "agent" {
		reachability, certDays, err = healthCountersTx(tx, node.ID, sampledAt.Time)
		if err != nil {
			return err
		}
	}

	row := MetricHistory{
		NodeID:                  node.ID,
		SampledAt:               sampledAt,
		CPUUsagePercent:         cpuUsage,
		LoadAverage:             nonNilFloats(node.Metrics.LoadAverage),
		MemoryTotalBytes:        node.Metrics.MemoryTotal,
		MemoryUsedBytes:         node.Metrics.MemoryUsed,
		DiskTotalBytes:          node.Metrics.DiskTotal,
		DiskUsedBytes:           node.Metrics.DiskUsed,
		CPUTicksTotal:           node.Metrics.CPUTicksTotal,
		CPUTicksIdle:            node.Metrics.CPUTicksIdle,
		ReachabilityOK:          reachability.ok,
		ReachabilityUnreachable: reachability.unreachable,
		ReachabilityUnknown:     reachability.unknown,
		CertMinDaysLeft:         certDays,
	}
	if err := tx.Create(&row).Error; err != nil {
		return fmt.Errorf("insert metric history: %w", err)
	}
	_, err = foldMetricHistoryTx(tx, node.ID, sampledAt.Time)
	return err
}

// nodeRowExistsTx checks a node row exists inside the transaction; appends for
// unknown node ids are rejected instead of leaving orphan rows.
func nodeRowExistsTx(tx *gorm.DB, nodeID string) bool {
	var count int64
	err := tx.Model(&Node{}).Where("id = ?", nodeID).Count(&count).Error
	return err == nil && count > 0
}

// cpuUsagePercent computes CPU usage percent from the difference of two cumulative
// counters: active time is total minus idle delta, divided by the total delta.
// Either side missing ticks (0), a non-positive total delta (restart rewinds
// counters) or an idle delta outside [0, total delta] returns false so the caller
// stores NULL and the trend shows a gap instead of a bogus 0.
func cpuUsagePercent(prevTotal, prevIdle, total, idle uint64) (float64, bool) {
	if prevTotal == 0 || total == 0 {
		return 0, false
	}
	dTotal := float64(total) - float64(prevTotal)
	dIdle := float64(idle) - float64(prevIdle)
	if dTotal <= 0 || dIdle < 0 || dIdle > dTotal {
		return 0, false
	}
	return (dTotal - dIdle) / dTotal * 100, true
}

// healthCountersTx counts the reachability statuses of the node's websites and
// finds the smallest certificate remaining validity in whole days (floored;
// expired certificates are negative). Without any certificate row reporting an
// expiry it returns CertDaysNoCert.
type reachabilityCounts struct {
	ok, unreachable, unknown int
}

func healthCountersTx(tx *gorm.DB, nodeID string, now time.Time) (reachabilityCounts, int, error) {
	var counts reachabilityCounts
	statuses := []struct {
		name  string
		field string
	}{{"ok", "ok"}, {"unreachable", "unreachable"}, {"unknown", "unknown"}}
	for _, spec := range statuses {
		var count int64
		err := tx.Model(&Website{}).Where("node_id = ? AND reachability_status = ?", nodeID, spec.name).Count(&count).Error
		if err != nil {
			return counts, 0, fmt.Errorf("count reachability %s: %w", spec.name, err)
		}
		switch spec.field {
		case "ok":
			counts.ok = int(count)
		case "unreachable":
			counts.unreachable = int(count)
		case "unknown":
			counts.unknown = int(count)
		}
	}

	var cert SSLCertificate
	err := tx.Where("node_id = ? AND not_after IS NOT NULL", nodeID).Order("not_after ASC").Take(&cert).Error
	if err == gorm.ErrRecordNotFound {
		return counts, CertDaysNoCert, nil
	}
	if err != nil {
		return counts, 0, fmt.Errorf("find earliest certificate expiry: %w", err)
	}
	if cert.NotAfter == nil {
		return counts, CertDaysNoCert, nil
	}
	days := floorDiv(cert.NotAfter.Time.Unix()-now.Unix(), int64(24*time.Hour/time.Second))
	return counts, int(days), nil
}

// foldMetricHistoryTx folds detail rows whose 1-hour bucket has fully passed the
// retention cutoff into aggregates and drops aggregate rows whose bucket end is
// older than the aggregate retention, reporting the affected row counts. Work stays
// bounded: after a normal append at most the few rows that just crossed the cutoff
// are read; a backlog from an offline period is processed in one call and shrinks
// history afterwards. Rows of a bucket that has not fully passed the cutoff stay
// in the detail table until its whole hour window expires, so folded data is never
// split between tables.
func foldMetricHistoryTx(tx *gorm.DB, nodeID string, now time.Time) (MetricPruneResult, error) {
	cutoff := now.Add(-metricDetailRetention)
	var rows []MetricHistory
	err := tx.Where("node_id = ? AND sampled_at < ?", nodeID, Timestamp{Time: cutoff}).Order("sampled_at ASC").Find(&rows).Error
	if err != nil {
		return MetricPruneResult{}, fmt.Errorf("scan expired metric history: %w", err)
	}

	// Group by the hour bucket of each row, keeping buckets in time order.
	var buckets []hourBucket
	for _, row := range rows {
		start := floorHour(row.SampledAt.Time)
		key := start.Unix()
		if len(buckets) == 0 || buckets[len(buckets)-1].start != key {
			buckets = append(buckets, hourBucket{start: key})
		}
		buckets[len(buckets)-1].rows = append(buckets[len(buckets)-1].rows, row)
	}

	var result MetricPruneResult
	for _, bucket := range buckets {
		bucketStart := time.Unix(bucket.start, 0).UTC()
		bucketEnd := bucketStart.Add(metricAggregateBucket)
		if bucketEnd.After(cutoff) {
			// The whole hour window has not passed the retention yet; keep its
			// rows in the detail table until the next append folds it.
			continue
		}
		aggregate := foldBucket(nodeID, Timestamp{Time: bucketStart}, bucket.rows)
		err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_id"}, {Name: "bucket_start"}},
			DoUpdates: clause.AssignmentColumns(metricAggregateColumns),
		}).Create(&aggregate).Error
		if err != nil {
			return result, fmt.Errorf("fold metric history bucket: %w", err)
		}
		err = tx.Where("node_id = ? AND sampled_at >= ? AND sampled_at < ?", nodeID, Timestamp{Time: bucketStart}, Timestamp{Time: bucketEnd}).Delete(&MetricHistory{}).Error
		if err != nil {
			return result, fmt.Errorf("delete folded metric history: %w", err)
		}
		result.DetailRemoved += len(bucket.rows)
		result.BucketsFolded++
	}

	dropCutoff := now.Add(-metricAggregateRetention).Add(-metricAggregateBucket)
	dropStatement := tx.Where("node_id = ? AND bucket_start <= ?", nodeID, Timestamp{Time: dropCutoff}).Delete(&MetricAggregate{})
	if dropStatement.Error != nil {
		return result, fmt.Errorf("drop aged metric aggregates: %w", dropStatement.Error)
	}
	result.AggregateRemoved = int(dropStatement.RowsAffected)
	return result, nil
}

// hourBucket groups detail rows of one 1-hour window during folding.
type hourBucket struct {
	start int64
	rows  []MetricHistory
}

// foldBucket computes the aggregate row (min/avg/max per metric and the sample
// count) from a bucket's detail rows, skipping NULL CPU usage values; without any
// computable value the CPU columns stay NULL.
func foldBucket(nodeID string, bucketStart Timestamp, rows []MetricHistory) MetricAggregate {
	aggregate := MetricAggregate{
		NodeID:      nodeID,
		BucketStart: bucketStart,
		SampleCount: len(rows),
		LoadMin:     []float64{},
		LoadAvg:     []float64{},
		LoadMax:     []float64{},
	}

	var cpuValues []float64
	for _, row := range rows {
		if row.CPUUsagePercent != nil {
			cpuValues = append(cpuValues, *row.CPUUsagePercent)
		}
	}
	if len(cpuValues) > 0 {
		minValue, maxValue, sum := cpuValues[0], cpuValues[0], 0.0
		for _, value := range cpuValues[1:] {
			if value < minValue {
				minValue = value
			}
			if value > maxValue {
				maxValue = value
			}
			sum += value
		}
		avg := (sum + cpuValues[0]) / float64(len(cpuValues))
		aggregate.CPUUsageMin = &minValue
		aggregate.CPUUsageMax = &maxValue
		aggregate.CPUUsageAvg = &avg
	}

	// Element-wise load average extremes; indexes missing in every row of the
	// bucket store 0 for that index.
	const loadSlots = 3
	mins := make([]float64, loadSlots)
	maxs := make([]float64, loadSlots)
	sums := make([]float64, loadSlots)
	counts := make([]int, loadSlots)
	haveMin := make([]bool, loadSlots)
	for _, row := range rows {
		values := nonNilFloats(row.LoadAverage)
		for index, value := range values {
			if index >= loadSlots {
				break
			}
			if !haveMin[index] {
				mins[index] = value
				haveMin[index] = true
			} else if value < mins[index] {
				mins[index] = value
			}
			if value > maxs[index] {
				maxs[index] = value
			}
			sums[index] += value
			counts[index]++
		}
	}
	avgs := make([]float64, loadSlots)
	for index := 0; index < loadSlots; index++ {
		if counts[index] > 0 {
			avgs[index] = sums[index] / float64(counts[index])
		}
	}
	aggregate.LoadMin = mins
	aggregate.LoadAvg = avgs
	aggregate.LoadMax = maxs

	intExtremes := func(pick func(MetricHistory) uint64) (uint64, uint64, uint64) {
		minValue, maxValue := pick(rows[0]), pick(rows[0])
		var sum uint64
		for _, row := range rows {
			value := pick(row)
			if value < minValue {
				minValue = value
			}
			if value > maxValue {
				maxValue = value
			}
			sum += value
		}
		return minValue, maxValue, sum / uint64(len(rows))
	}
	aggregate.MemoryUsedMin, aggregate.MemoryUsedMax, aggregate.MemoryUsedAvg = intExtremes(func(row MetricHistory) uint64 { return row.MemoryUsedBytes })
	aggregate.DiskUsedMin, aggregate.DiskUsedMax, aggregate.DiskUsedAvg = intExtremes(func(row MetricHistory) uint64 { return row.DiskUsedBytes })
	return aggregate
}

// SampleFromHistory converts one detail row into the response sample shape. The
// storage no-certificate sentinel becomes an omitted field so clients never see
// the internal value; the reachability block is present for detail points. Shared
// by the console trends routes and the Agent-side trend report.
func SampleFromHistory(row MetricHistory) types.MonitoringSample {
	sample := types.MonitoringSample{
		Time:       row.SampledAt.Time.Format(time.RFC3339),
		CPUUsage:   row.CPUUsagePercent,
		Load:       row.LoadAverage,
		MemoryUsed: row.MemoryUsedBytes,
		DiskUsed:   row.DiskUsedBytes,
	}
	if row.ReachabilityOK >= 0 {
		sample.Reachability = &types.MonitoringReachability{
			OK:          row.ReachabilityOK,
			Unreachable: row.ReachabilityUnreachable,
			Unknown:     row.ReachabilityUnknown,
		}
	}
	if row.CertMinDaysLeft != CertDaysNoCert {
		sample.CertDaysLeft = &row.CertMinDaysLeft
	}
	return sample
}

// SampleFromAggregate converts one folded bucket: the averages become the point
// values and stats carries the sample count plus per-metric extremes; health
// counters are not part of buckets so both fields stay omitted.
func SampleFromAggregate(row MetricAggregate) types.MonitoringSample {
	return types.MonitoringSample{
		Time:       row.BucketStart.Time.Format(time.RFC3339),
		CPUUsage:   row.CPUUsageAvg,
		Load:       row.LoadAvg,
		MemoryUsed: row.MemoryUsedAvg,
		DiskUsed:   row.DiskUsedAvg,
		Stats: &types.MonitoringBucketStats{
			SampleCount:   row.SampleCount,
			CPUMin:        row.CPUUsageMin,
			CPUMax:        row.CPUUsageMax,
			LoadMin:       row.LoadMin,
			LoadMax:       row.LoadMax,
			MemoryUsedMin: row.MemoryUsedMin,
			MemoryUsedMax: row.MemoryUsedMax,
			DiskUsedMin:   row.DiskUsedMin,
			DiskUsedMax:   row.DiskUsedMax,
		},
	}
}

// floorHour truncates
func floorHour(t time.Time) time.Time {
	bucketSeconds := int64(metricAggregateBucket / time.Second)
	return time.Unix(t.Unix()-floorMod(t.Unix(), bucketSeconds), 0).UTC()
}

// floorMod returns a non-negative remainder (Go % keeps the dividend sign).
func floorMod(a, b int64) int64 {
	m := a % b
	if m < 0 {
		m += b
	}
	return m
}

// floorDiv divides toward negative infinity, so expired certificate days round
// down as negatives instead of truncating toward zero.
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}
