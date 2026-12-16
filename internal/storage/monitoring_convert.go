// 本文件解析监控查询参数，并把存储里的行转换为 API 载荷。
package storage

import (
	"fmt"
	"host-hive/pkg/types"
	"time"
)

// MetricRangeWindow maps the API range parameter to a window length; unknown
// values are a caller error. Shared by the console trends/export routes and the
// Agent-side pull channel so both ends accept exactly the same windows.
func MetricRangeWindow(raw string) (time.Duration, error) {
	durations := map[string]time.Duration{
		"1h":  time.Hour,
		"6h":  6 * time.Hour,
		"24h": 24 * time.Hour,
		"7d":  7 * 24 * time.Hour,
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
