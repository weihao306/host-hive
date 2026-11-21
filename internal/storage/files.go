package storage

import (
	"context"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"host-hive/pkg/types"
)

// FileSetting 是节点文件页的访问设置。Whitelist 以 JSON 文本保存，
// 路径规则在保存前由处理器校验；更新时显式选择全部列，保证空白名单也能写入。
type FileSetting struct {
	NodeID      string           `gorm:"primaryKey;size:64"`
	Enabled     bool             `gorm:"not null;default:false"`
	DefaultRoot string           `gorm:"column:default_root;size:512;not null;default:''"`
	Whitelist   []types.FilePath `gorm:"serializer:json;type:text;not null;default:'[]'"`
	UpdatedAt   Timestamp        `gorm:"type:text;not null"`
}

// GetFileSetting 返回节点的文件页设置；没有保存过时返回不可用的空设置。
func (s *Store) GetFileSetting(ctx context.Context, nodeID string) (types.FileSettings, error) {
	var record FileSetting
	err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Take(&record).Error
	if err == gorm.ErrRecordNotFound {
		return types.FileSettings{NodeID: nodeID, Whitelist: []types.FilePath{}}, nil
	}
	if err != nil {
		return types.FileSettings{}, fmt.Errorf("get file setting: %w", err)
	}
	return types.FileSettings{
		NodeID:      record.NodeID,
		Enabled:     record.Enabled,
		DefaultRoot: record.DefaultRoot,
		Whitelist:   nonNilFilePaths(record.Whitelist),
		UpdatedAt:   record.UpdatedAt.Time.UTC().Format(time.RFC3339Nano),
	}, nil
}

// SaveFileSetting 写入节点的文件页设置。
func (s *Store) SaveFileSetting(ctx context.Context, setting types.FileSettings) error {
	record := FileSetting{
		NodeID:      setting.NodeID,
		Enabled:     setting.Enabled,
		DefaultRoot: setting.DefaultRoot,
		Whitelist:   nonNilFilePaths(setting.Whitelist),
		UpdatedAt:   Timestamp{Time: time.Now().UTC()},
	}
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "default_root", "whitelist", "updated_at"}),
	}).Create(&record).Error
	if err != nil {
		return fmt.Errorf("save file setting: %w", err)
	}
	return nil
}

func nonNilFilePaths(paths []types.FilePath) []types.FilePath {
	if paths == nil {
		return []types.FilePath{}
	}
	return paths
}
