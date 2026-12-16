// 本文件负责按节点的监控采集开关，以及历史明细行所依赖的节点记录。
package storage

import (
	"context"
	"fmt"
	"host-hive/pkg/types"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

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

// nodeRowExistsTx checks a node row exists inside the transaction; appends for
// unknown node ids are rejected instead of leaving orphan rows.
func nodeRowExistsTx(tx *gorm.DB, nodeID string) bool {
	var count int64
	err := tx.Model(&Node{}).Where("id = ?", nodeID).Count(&count).Error
	return err == nil && count > 0
}
