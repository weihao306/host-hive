// 本文件追加一次采样：最新快照与历史明细行，以及采样需要的 CPU 差值和其他计数。
package storage

import (
	"context"
	"fmt"
	"host-hive/pkg/types"
	"time"

	"gorm.io/gorm"
)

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

// appendNodeHistoryTx is the node snapshot write hook: it appends history for
// local nodes only. Agent-node heartbeats share saveNodeTx, but their history
// belongs to the node's own monitoring database (opened by the agent process on
// its own host), so the control-center main database keeps zero history rows for
// agent nodes; the latest-snapshot upsert still runs as before.
func appendNodeHistoryTx(tx *gorm.DB, node types.Node, sampledAt Timestamp) error {
	if node.ConnectionType != types.NodeConnectionLocal {
		return nil
	}
	return appendMetricHistoryTx(tx, node, sampledAt)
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
	if node.ConnectionType != types.NodeConnectionAgent {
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
