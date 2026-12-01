// Package storage 中的本文件保存节点级告警邮件配置：每个节点最多 32 个独立
// 配置，SMTP 密码用主密钥加密后保存在数据库列中（与 DNS 凭据同一机制），
// 明文只出现在发送时的内存里。测试发送记录是轻量审计表，每个配置只保留
// 最近 10 次。开关行缺失时按默认值（Enabled true、PushEnabled false）处理，
// 与文件页和监控开关一致。
package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"host-hive/pkg/types"
)

// maxAlertEmailConfigs 是单个节点的邮件配置数量上限；超出时创建返回
// ErrAlertEmailLimit。
const maxAlertEmailConfigs = 32

// maxAlertEmailTests 是每个配置保留的测试发送记录条数，写入时清理更旧的行。
const maxAlertEmailTests = 10

var (
	// ErrAlertEmailNotFound 表示指定节点下不存在该邮件配置。
	ErrAlertEmailNotFound = errors.New("alert email config not found")
	// ErrAlertEmailNameExists 表示同节点下已有同名配置。
	ErrAlertEmailNameExists = errors.New("alert email config name already exists")
	// ErrAlertEmailLimit 表示节点配置数量已达上限。
	ErrAlertEmailLimit = errors.New("alert email config limit reached")
)

// AlertEmailSettings 是节点级告警邮件开关行。行缺失表示未修改过，读取按
// Enabled true、PushEnabled false；开关是唯一存在控制中心主数据库的告警邮件
// 状态，Agent 只通过 pull channel 镜像它（与 MonitorSetting 相同约定）。
type AlertEmailSettings struct {
	ID          string    `gorm:"primaryKey;size:64"`
	Enabled     bool      `gorm:"not null"`
	PushEnabled bool      `gorm:"column:push_enabled;not null"`
	CreatedAt   Timestamp `gorm:"column:created_at;type:text;not null"`
	UpdatedAt   Timestamp `gorm:"column:updated_at;type:text;not null"`
}

// TableName 固定表名，避免 GORM 复数化与文档漂移。
func (AlertEmailSettings) TableName() string { return "alert_email_settings" }

// AlertEmail 是节点级告警邮件配置的持久化模型。PasswordSecret 是 SMTP 密码的
// AES-GCM 密文（空表示未设置密码）；Password 只在读取后内存中携带明文，
// 不落库、不序列化。
type AlertEmail struct {
	ID             string    `gorm:"primaryKey;size:64"`
	NodeID         string    `gorm:"column:node_id;size:64;not null;uniqueIndex:alert_email_node_name,priority:1"`
	Name           string    `gorm:"size:64;not null;uniqueIndex:alert_email_node_name,priority:2"`
	Enabled        bool      `gorm:"not null"`
	SMTPHost       string    `gorm:"column:smtp_host;size:255;not null"`
	SMTPPort       int       `gorm:"column:smtp_port;not null"`
	Security       string    `gorm:"size:8;not null"`
	Username       string    `gorm:"size:255;not null"`
	PasswordSecret string    `gorm:"column:password_secret;type:text;not null"`
	Password       string    `gorm:"-"`
	From           string    `gorm:"column:from_address;size:255;not null"`
	To             string    `gorm:"column:to_addresses;size:1024;not null"`
	CreatedAt      Timestamp `gorm:"column:created_at;type:text;not null"`
	UpdatedAt      Timestamp `gorm:"column:updated_at;type:text;not null"`
}

// TableName 固定表名，避免 GORM 复数化与文档漂移。
func (AlertEmail) TableName() string { return "alert_email" }

// AlertEmailTestLog 是已保存配置的一次测试发送记录（成功与失败都记录），
// 供详情页的「测试记录」展示；ConfigName 是写入时的名称快照。
type AlertEmailTestLog struct {
	ID         string    `gorm:"primaryKey;size:64"`
	NodeID     string    `gorm:"column:node_id;size:64;not null;index"`
	ConfigID   string    `gorm:"column:config_id;size:64;not null;index"`
	ConfigName string    `gorm:"column:config_name;size:64;not null"`
	Success    bool      `gorm:"not null"`
	Message    string    `gorm:"type:text;not null"`
	CreatedAt  Timestamp `gorm:"column:created_at;type:text;not null"`
}

// TableName 固定表名，避免 GORM 复数化与文档漂移。
func (AlertEmailTestLog) TableName() string { return "alert_email_test_log" }

// GetAlertEmailSettings 返回节点的告警邮件开关；没有保存过时返回默认值
// （Enabled true、PushEnabled false）且 UpdatedAt 为空。
func (s *Store) GetAlertEmailSettings(ctx context.Context, nodeID string) (types.AlertEmailSettings, error) {
	var record AlertEmailSettings
	err := s.db.WithContext(ctx).Where("id = ?", nodeID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.AlertEmailSettings{Enabled: true, PushEnabled: false}, nil
	}
	if err != nil {
		return types.AlertEmailSettings{}, fmt.Errorf("get alert email settings: %w", err)
	}
	return record.toTypes(), nil
}

// SetAlertEmailSettings 写入节点的告警邮件开关（upsert），并返回写入后的值。
// 对 Agent 节点的开关下发由服务端处理，存储层只关心主数据库这一份来源。
func (s *Store) SetAlertEmailSettings(ctx context.Context, nodeID string, enabled, pushEnabled bool) (types.AlertEmailSettings, error) {
	now := Timestamp{Time: time.Now().UTC()}
	record := AlertEmailSettings{ID: nodeID, Enabled: enabled, PushEnabled: pushEnabled, CreatedAt: now, UpdatedAt: now}
	// 显式列列表：GORM 会跳过带 default 的零值列，false 必须显式写出。
	err := s.db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "id"}},
		DoUpdates: clause.AssignmentColumns([]string{"enabled", "push_enabled", "updated_at"}),
	}).Select("id", "enabled", "push_enabled", "created_at", "updated_at").Create(&record).Error
	if err != nil {
		return types.AlertEmailSettings{}, fmt.Errorf("set alert email settings: %w", err)
	}
	return record.toTypes(), nil
}

func (s AlertEmailSettings) toTypes() types.AlertEmailSettings {
	settings := types.AlertEmailSettings{Enabled: s.Enabled, PushEnabled: s.PushEnabled}
	if !s.UpdatedAt.IsZero() {
		settings.UpdatedAt = s.UpdatedAt.UTC().Format(time.RFC3339)
	}
	return settings
}

// ListAlertEmails 返回节点的邮件配置，名称升序；不携带密码明文。
func (s *Store) ListAlertEmails(ctx context.Context, nodeID string) ([]types.AlertEmail, error) {
	var records []AlertEmail
	if err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("name ASC").Order("id ASC").Find(&records).Error; err != nil {
		return nil, fmt.Errorf("list alert emails: %w", err)
	}
	configs := make([]types.AlertEmail, 0, len(records))
	for _, record := range records {
		configs = append(configs, record.toTypes())
	}
	return configs, nil
}

// GetAlertEmail 返回单个配置及解密后的 SMTP 密码（未设置密码时为空字符串）。
func (s *Store) GetAlertEmail(ctx context.Context, nodeID, id string) (types.AlertEmail, string, error) {
	var record AlertEmail
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.AlertEmail{}, "", ErrAlertEmailNotFound
	}
	if err != nil {
		return types.AlertEmail{}, "", fmt.Errorf("get alert email: %w", err)
	}
	password, err := s.decryptAlertPassword(record.PasswordSecret)
	if err != nil {
		return types.AlertEmail{}, "", err
	}
	return record.toTypes(), password, nil
}

// CreateAlertEmail 在指定节点下新建邮件配置；cfg 由调用方校验归一化后传入，
// ID 与时间戳在这里生成。password 为空表示不设置密码；cfg.Enabled 缺失按
// 启用。同节点同名返回 ErrAlertEmailNameExists，数量达到上限返回
// ErrAlertEmailLimit。
func (s *Store) CreateAlertEmail(ctx context.Context, nodeID string, cfg types.AlertEmailInput, password string) (types.AlertEmail, error) {
	encrypted, err := s.encryptAlertPassword(password)
	if err != nil {
		return types.AlertEmail{}, err
	}
	suffix, err := randomCredential(10)
	if err != nil {
		return types.AlertEmail{}, err
	}
	now := Timestamp{Time: time.Now().UTC()}
	enabled := true
	if cfg.Enabled != nil {
		enabled = *cfg.Enabled
	}
	record := AlertEmail{
		ID:             "eml_" + suffix,
		NodeID:         nodeID,
		Name:           cfg.Name,
		Enabled:        enabled,
		SMTPHost:       cfg.SMTPHost,
		SMTPPort:       cfg.SMTPPort,
		Security:       cfg.Security,
		Username:       cfg.Username,
		PasswordSecret: encrypted,
		From:           cfg.From,
		To:             cfg.To,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	err = retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := alertNameTakenTx(ctx, tx, nodeID, cfg.Name, ""); err != nil {
				return err
			}
			var count int64
			if err := tx.WithContext(ctx).Model(&AlertEmail{}).Where("node_id = ?", nodeID).Count(&count).Error; err != nil {
				return fmt.Errorf("count alert emails: %w", err)
			}
			if count >= maxAlertEmailConfigs {
				return ErrAlertEmailLimit
			}
			return tx.WithContext(ctx).Create(&record).Error
		})
	})
	if err != nil {
		return types.AlertEmail{}, err
	}
	return record.toTypes(), nil
}

// UpdateAlertEmail 更新邮件配置；password 为空表示保留已保存的密码；
// cfg.Enabled 缺失表示保留现有开关。同节点与其他配置重名返回
// ErrAlertEmailNameExists，配置不存在返回 ErrAlertEmailNotFound。
func (s *Store) UpdateAlertEmail(ctx context.Context, nodeID, id string, cfg types.AlertEmailInput, password string) (types.AlertEmail, error) {
	encrypted := ""
	if password != "" {
		value, err := s.encryptAlertPassword(password)
		if err != nil {
			return types.AlertEmail{}, err
		}
		encrypted = value
	}
	var updated AlertEmail
	err := retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var record AlertEmail
			err := tx.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Take(&record).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrAlertEmailNotFound
			}
			if err != nil {
				return fmt.Errorf("get alert email: %w", err)
			}
			if err := alertNameTakenTx(ctx, tx, nodeID, cfg.Name, id); err != nil {
				return err
			}
			record.Name = cfg.Name
			if cfg.Enabled != nil {
				record.Enabled = *cfg.Enabled
			}
			record.SMTPHost = cfg.SMTPHost
			record.SMTPPort = cfg.SMTPPort
			record.Security = cfg.Security
			record.Username = cfg.Username
			if encrypted != "" {
				record.PasswordSecret = encrypted
			}
			record.From = cfg.From
			record.To = cfg.To
			record.UpdatedAt = Timestamp{Time: time.Now().UTC()}
			if err := tx.WithContext(ctx).Select("name", "enabled", "smtp_host", "smtp_port", "security", "username", "password_secret", "from_address", "to_addresses", "updated_at").Updates(&record).Error; err != nil {
				return fmt.Errorf("update alert email: %w", err)
			}
			updated = record
			return nil
		})
	})
	if err != nil {
		return types.AlertEmail{}, err
	}
	passwordPlain, err := s.decryptAlertPassword(updated.PasswordSecret)
	if err != nil {
		return types.AlertEmail{}, err
	}
	updated.Password = passwordPlain
	return updated.toTypes(), nil
}

// DeleteAlertEmail 删除邮件配置及其测试记录；不存在时返回 ErrAlertEmailNotFound。
func (s *Store) DeleteAlertEmail(ctx context.Context, nodeID, id string) error {
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Delete(&AlertEmail{})
		if result.Error != nil {
			return fmt.Errorf("delete alert email: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return ErrAlertEmailNotFound
		}
		return tx.WithContext(ctx).Where("node_id = ? AND config_id = ?", nodeID, id).Delete(&AlertEmailTestLog{}).Error
	})
	return err
}

// RecordAlertEmailTest 写入一次测试发送记录（成功与失败都记录），并把该配置
// 的记录裁剪到最近 maxAlertEmailTests 条。记录是展示用审计，写入失败不应
// 影响测试发送本身的响应，调用方可以忽略错误并记日志。
func (s *Store) RecordAlertEmailTest(ctx context.Context, nodeID, configID, configName string, success bool, message string) error {
	suffix, err := randomCredential(10)
	if err != nil {
		return err
	}
	record := AlertEmailTestLog{
		ID:         "emltest_" + suffix,
		NodeID:     nodeID,
		ConfigID:   configID,
		ConfigName: configName,
		Success:    success,
		Message:    message,
		CreatedAt:  Timestamp{Time: time.Now().UTC()},
	}
	return retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.WithContext(ctx).Create(&record).Error; err != nil {
				return fmt.Errorf("record alert email test: %w", err)
			}
			return tx.WithContext(ctx).Exec(
				"DELETE FROM alert_email_test_log WHERE node_id = ? AND config_id = ? AND id NOT IN (SELECT id FROM alert_email_test_log WHERE node_id = ? AND config_id = ? ORDER BY created_at DESC, id DESC LIMIT ?)",
				nodeID, configID, nodeID, configID, maxAlertEmailTests,
			).Error
		})
	})
}

// ListAlertEmailTests 返回某配置最近的测试发送记录，最新在前，最多 10 条。
func (s *Store) ListAlertEmailTests(ctx context.Context, nodeID, configID string) ([]types.AlertEmailTestLog, error) {
	var records []AlertEmailTestLog
	err := s.db.WithContext(ctx).Where("node_id = ? AND config_id = ?", nodeID, configID).
		Order("created_at DESC").Order("id DESC").Limit(maxAlertEmailTests).Find(&records).Error
	if err != nil {
		return nil, fmt.Errorf("list alert email tests: %w", err)
	}
	logs := make([]types.AlertEmailTestLog, 0, len(records))
	for _, record := range records {
		logs = append(logs, types.AlertEmailTestLog{
			ID:         record.ID,
			ConfigName: record.ConfigName,
			Success:    record.Success,
			Message:    record.Message,
			CreatedAt:  record.CreatedAt.UTC(),
		})
	}
	return logs, nil
}

// alertNameTakenTx 在事务内检查同节点下是否已有同名配置；excludeID 非空时
// 忽略该配置自身（更新场景）。
func alertNameTakenTx(ctx context.Context, tx *gorm.DB, nodeID, name, excludeID string) error {
	db := tx.WithContext(ctx).Model(&AlertEmail{}).Where("node_id = ? AND name = ?", nodeID, name)
	if excludeID != "" {
		db = db.Where("id <> ?", excludeID)
	}
	var count int64
	if err := db.Count(&count).Error; err != nil {
		return fmt.Errorf("check alert email name: %w", err)
	}
	if count > 0 {
		return ErrAlertEmailNameExists
	}
	return nil
}

// encryptAlertPassword 用主密钥加密 SMTP 密码；空密码返回空密文（表示未设置）。
func (s *Store) encryptAlertPassword(password string) (string, error) {
	if password == "" {
		return "", nil
	}
	return s.encryptSecret(password)
}

// decryptAlertPassword 解密 SMTP 密码；空密文返回空字符串。主密钥丢失或密文
// 损坏时返回错误，不让配置以“无密码”的假象继续被使用。
func (s *Store) decryptAlertPassword(secret string) (string, error) {
	if secret == "" {
		return "", nil
	}
	plain, err := s.decryptSecret(secret)
	if err != nil {
		return "", fmt.Errorf("decrypt alert email password: %w", err)
	}
	return plain, nil
}

func (e AlertEmail) toTypes() types.AlertEmail {
	return types.AlertEmail{
		ID:          e.ID,
		Name:        e.Name,
		Enabled:     e.Enabled,
		SMTPHost:    e.SMTPHost,
		SMTPPort:    e.SMTPPort,
		Security:    e.Security,
		Username:    e.Username,
		HasPassword: strings.TrimSpace(e.PasswordSecret) != "",
		From:        e.From,
		To:          e.To,
		CreatedAt:   e.CreatedAt.UTC(),
		UpdatedAt:   e.UpdatedAt.UTC(),
	}
}
