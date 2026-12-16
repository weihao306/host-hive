// 本文件做保留处理：把超出明细保留期的行折叠成小时聚合桶，并删除超出保留窗口的数据。
package storage

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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
