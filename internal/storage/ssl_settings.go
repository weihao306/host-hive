package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"host-hive/pkg/types"
)

// SSLSetting 是每个节点独立保存的 ACME 环境设置。EABHmac 以加密形式保存。
type SSLSetting struct {
	NodeID            string    `gorm:"primaryKey;size:64"`
	Email             string    `gorm:"size:255;not null;default:''"`
	DefaultCA         string    `gorm:"column:default_ca;size:32;not null;default:'letsencrypt'"`
	DefaultKeyType    string    `gorm:"column:default_key_type;size:8;not null;default:'ecc'"`
	EABKid            string    `gorm:"column:eab_kid;size:255;not null;default:''"`
	EABHmacEncrypted  string    `gorm:"column:eab_hmac;size:1024;not null;default:''"`
	DefaultValidation string    `gorm:"column:default_validation;size:16;not null;default:'http-auto'"`
	DefaultHTTPMode   string    `gorm:"column:default_http_mode;size:16;not null;default:''"`
	DNSProviderID     string    `gorm:"column:dns_provider_id;size:32;not null;default:''"`
	DNSCredentialID   string    `gorm:"column:dns_credential_id;size:64;not null;default:''"`
	AutoRenew         bool      `gorm:"column:auto_renew;not null;default:true"`
	RenewDays         int       `gorm:"column:renew_days;not null;default:30"`
	UpdatedAt         Timestamp `gorm:"type:text;not null"`
}

// GetSSLSetting 返回节点的 ACME 设置；没有保存过时返回默认值。
func (s *Store) GetSSLSetting(ctx context.Context, nodeID string) (types.SSLSetting, error) {
	var record SSLSetting
	err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.SSLSetting{NodeID: nodeID, DefaultCA: types.AcmeCALetsEncrypt, DefaultKeyType: types.SSLKeyTypeECC,
			DefaultValidation: types.SSLValidationHTTPAuto, AutoRenew: true, RenewDays: 30}, nil
	}
	if err != nil {
		return types.SSLSetting{}, fmt.Errorf("get ssl setting: %w", err)
	}
	setting := types.SSLSetting{
		NodeID: record.NodeID, Email: record.Email, DefaultCA: record.DefaultCA,
		DefaultKeyType: record.DefaultKeyType, EABKid: record.EABKid,
		DefaultValidation: record.DefaultValidation, DefaultHTTPMode: record.DefaultHTTPMode,
		DNSProviderID: record.DNSProviderID, DNSCredentialID: record.DNSCredentialID,
		AutoRenew: record.AutoRenew, RenewDays: record.RenewDays,
		UpdatedAt: record.UpdatedAt.Time.UTC(),
	}
	if record.EABHmacEncrypted != "" {
		if hmac, err := s.decryptSecret(record.EABHmacEncrypted); err == nil {
			setting.EABHmac = hmac
		}
		setting.HasEAB = true
	}
	return setting, nil
}

// SaveSSLSetting 写入节点的 ACME 设置；EABHmac 留空表示沿用已保存的值。
func (s *Store) SaveSSLSetting(ctx context.Context, setting types.SSLSetting) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := SSLSetting{
		NodeID: setting.NodeID, Email: setting.Email, DefaultCA: setting.DefaultCA,
		DefaultKeyType: setting.DefaultKeyType, EABKid: setting.EABKid,
		DefaultValidation: setting.DefaultValidation, DefaultHTTPMode: setting.DefaultHTTPMode,
		DNSProviderID: setting.DNSProviderID, DNSCredentialID: setting.DNSCredentialID,
		AutoRenew: setting.AutoRenew, RenewDays: setting.RenewDays, UpdatedAt: now,
	}
	if setting.EABHmac != "" {
		encrypted, err := s.encryptSecret(setting.EABHmac)
		if err != nil {
			return err
		}
		record.EABHmacEncrypted = encrypted
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		columns := []string{"email", "default_ca", "default_key_type", "eab_kid",
			"default_validation", "default_http_mode", "dns_provider_id", "dns_credential_id",
			"auto_renew", "renew_days", "updated_at"}
		if record.EABHmacEncrypted != "" {
			columns = append(columns, "eab_hmac")
		}
		return tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "node_id"}},
			DoUpdates: clause.AssignmentColumns(columns),
		}).Create(&record).Error
	})
}
