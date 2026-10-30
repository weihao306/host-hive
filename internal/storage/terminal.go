package storage

import (
	"context"
	"time"

	"gorm.io/gorm"
)

// TerminalSession stores metadata only. Terminal input and output are never persisted.
type TerminalSession struct {
	ID                string     `gorm:"primaryKey;size:64" json:"id"`
	NodeID            string     `gorm:"index;not null;size:64" json:"node_id"`
	Owner             string     `gorm:"index;not null" json:"owner"`
	UserID            string     `gorm:"not null" json:"user_id"`
	Status            string     `gorm:"index;not null" json:"status"`
	TerminationReason string     `gorm:"not null;default:''" json:"termination_reason,omitempty"`
	StartedAt         time.Time  `gorm:"index;not null" json:"started_at"`
	FinishedAt        *time.Time `json:"finished_at,omitempty"`
	InputBytes        uint64     `gorm:"not null;default:0" json:"input_bytes"`
	OutputBytes       uint64     `gorm:"not null;default:0" json:"output_bytes"`
	Columns           uint16     `gorm:"not null;default:80" json:"columns"`
	Rows              uint16     `gorm:"not null;default:24" json:"rows"`
}

func (s *Store) CreateTerminalSession(ctx context.Context, session TerminalSession) error {
	return s.db.WithContext(ctx).Create(&session).Error
}

func (s *Store) ListTerminalSessions(ctx context.Context, nodeID string, limit int) ([]TerminalSession, error) {
	var node Node
	if err := s.db.WithContext(ctx).Select("id").Where("id = ?", nodeID).Take(&node).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	var sessions []TerminalSession
	err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("started_at DESC").Limit(limit).Find(&sessions).Error
	return sessions, err
}

// CloseInterruptedTerminals is called once at Server startup, never during migration.
func (s *Store) CloseInterruptedTerminals(ctx context.Context) error {
	return s.db.WithContext(ctx).Model(&TerminalSession{}).Where("status = ?", "running").Updates(map[string]any{"status": "closed", "termination_reason": "server_restarted", "finished_at": time.Now().UTC()}).Error
}

func (s *Store) FinishTerminalSession(ctx context.Context, id, reason string, input, output uint64, dimensions ...uint16) error {
	now := time.Now().UTC()
	values := map[string]any{
		"status": "closed", "termination_reason": reason, "finished_at": now, "input_bytes": input, "output_bytes": output,
	}
	if len(dimensions) == 2 {
		values["columns"] = dimensions[0]
		values["rows"] = dimensions[1]
	}
	result := s.db.WithContext(ctx).Model(&TerminalSession{}).Where("id = ? AND status = ?", id, "running").Updates(values)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		var row TerminalSession
		if err := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error; err != nil && err != gorm.ErrRecordNotFound {
			return err
		}
	}
	return nil
}
