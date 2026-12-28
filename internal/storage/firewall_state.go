// firewall_state.go 实现 Agent 本地防火墙状态缓存：定时采集 firewalld 状态并写入
// 本地 SQLite，控制台查询时直接读取数据库而不执行系统命令。状态切换时同步更新。
package storage

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

// FirewallState 是 Agent 本地保存的防火墙状态记录。
type FirewallState struct {
	NodeID     string    `gorm:"primaryKey;size:64" json:"node_id"`
	State      string    `gorm:"size:32;not null" json:"state"`
	ObservedAt time.Time `gorm:"not null" json:"observed_at"`
	LastError  string    `gorm:"size:512" json:"last_error,omitempty"`
}

// TableName 指定表名。
func (FirewallState) TableName() string {
	return "firewall_states"
}

// GetFirewallState 读取指定节点的防火墙状态。
func (s *Store) GetFirewallState(ctx context.Context, nodeID string) (*FirewallState, error) {
	var state FirewallState
	err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &state, nil
}

// UpsertFirewallState 写入或更新指定节点的防火墙状态。
func (s *Store) UpsertFirewallState(ctx context.Context, nodeID, state, lastError string) error {
	return s.UpsertFirewallStateAt(ctx, nodeID, state, time.Now().UTC(), lastError)
}

// UpsertFirewallStateAt 写入或更新指定节点的防火墙状态，并保留观测时间：后台
// 写入流程把确认或采集时的观测时间原样落盘，而不是落盘时刻，避免把排队耗时
// 记成观测耗时。
func (s *Store) UpsertFirewallStateAt(ctx context.Context, nodeID, state string, observedAt time.Time, lastError string) error {
	record := FirewallState{
		NodeID:     nodeID,
		State:      state,
		ObservedAt: observedAt.UTC(),
		LastError:  lastError,
	}
	return s.db.WithContext(ctx).Save(&record).Error
}

// IsFirewallStateFresh 判断防火墙状态是否在指定时间内更新过。
func IsFirewallStateFresh(state *FirewallState, maxAge time.Duration) bool {
	if state == nil {
		return false
	}
	return time.Since(state.ObservedAt) <= maxAge
}

// FirewallStateFromTypes 从 types.FirewallStatus 提取状态字符串。
func FirewallStateFromTypes(status types.FirewallStatus) string {
	return status.State
}