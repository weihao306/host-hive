// 本文件保存节点监控历史的表模型、固定的保留策略，以及读取与清理用的结构。
package storage

import (
	"time"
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

// MetricPruneResult reports what one fold/drop pass changed: detail rows removed
// from the history table, hour buckets written into the aggregate table, and
// aggregate rows dropped past the aggregate retention. The append path ignores
// the counts; the cleanup API returns them for the operator to confirm.
type MetricPruneResult struct {
	DetailRemoved    int
	BucketsFolded    int
	AggregateRemoved int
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
