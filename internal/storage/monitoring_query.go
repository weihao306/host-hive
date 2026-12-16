// 本文件读取时间窗口内的明细行与小时聚合桶，并统计已有数据的覆盖范围。
package storage

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
)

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
