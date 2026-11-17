package storage

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

// SSLDNSCredential 是保存在控制中心的 DNS API 凭据；Secret 是 AES-GCM 加密后的
// JSON 映射（字段 ID → 明文值），主密钥保存在数据库旁的 .secret 文件中。
type SSLDNSCredential struct {
	ID         string    `gorm:"primaryKey;size:64"`
	NodeID     string    `gorm:"column:node_id;size:64;not null;index"`
	ProviderID string    `gorm:"column:provider_id;size:32;not null"`
	Name       string    `gorm:"size:100;not null;default:''"`
	Secret     string    `gorm:"type:text;not null"`
	CreatedAt  Timestamp `gorm:"type:text;not null"`
	UpdatedAt  Timestamp `gorm:"type:text;not null"`
}

// ListSSLDNSCredentials 返回节点的 DNS 凭据列表；明文不回传，只返回掩码值与引用计数。
func (s *Store) ListSSLDNSCredentials(ctx context.Context, nodeID string) ([]types.SSLDNSCredential, error) {
	var records []SSLDNSCredential
	if err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("created_at ASC").Find(&records).Error; err != nil {
		return nil, fmt.Errorf("list ssl dns credentials: %w", err)
	}
	result := make([]types.SSLDNSCredential, 0, len(records))
	for _, record := range records {
		credential, err := s.credentialToType(ctx, record)
		if err != nil {
			return nil, err
		}
		result = append(result, credential)
	}
	return result, nil
}

func (s *Store) credentialToType(ctx context.Context, record SSLDNSCredential) (types.SSLDNSCredential, error) {
	values := map[string]string{}
	if plain, err := s.decryptSecret(record.Secret); err == nil {
		_ = json.Unmarshal([]byte(plain), &values)
	}
	entries := make([]types.SSLDNSCredentialEntry, 0, len(values))
	provider := types.FindDNSProvider(record.ProviderID)
	if provider != nil {
		for _, field := range provider.Fields {
			entry := types.SSLDNSCredentialEntry{FieldID: field.ID, Label: field.Label}
			if value, ok := values[field.ID]; ok {
				entry.Value = maskSecretValue(value, field.Secret)
			}
			entries = append(entries, entry)
		}
	} else {
		for key, value := range values {
			entries = append(entries, types.SSLDNSCredentialEntry{FieldID: key, Value: maskSecretValue(value, true)})
		}
	}
	var usedBy int64
	if err := s.db.WithContext(ctx).Model(&SSLCertificate{}).
		Where("node_id = ? AND dns_credential_id = ?", record.NodeID, record.ID).Count(&usedBy).Error; err != nil {
		return types.SSLDNSCredential{}, err
	}
	var settingUsed int64
	if err := s.db.WithContext(ctx).Model(&SSLSetting{}).
		Where("node_id = ? AND dns_credential_id = ?", record.NodeID, record.ID).Count(&settingUsed).Error; err != nil {
		return types.SSLDNSCredential{}, err
	}
	credential := types.SSLDNSCredential{
		ID: record.ID, NodeID: record.NodeID, ProviderID: record.ProviderID,
		Name: record.Name, Entries: entries, UsedBy: int(usedBy) + int(settingUsed),
		CreatedAt: record.CreatedAt.Time.UTC(), UpdatedAt: record.UpdatedAt.Time.UTC(),
	}
	if provider != nil {
		credential.ProviderName = provider.Name
	}
	return credential, nil
}

// maskSecretValue 生成凭据的展示值：敏感字段只显示首尾，普通字段截断显示。
func maskSecretValue(value string, secret bool) string {
	if value == "" {
		return ""
	}
	if secret {
		if len(value) <= 4 {
			return "••••"
		}
		return value[:2] + strings.Repeat("•", 8) + value[len(value)-2:]
	}
	if len(value) <= 8 {
		return value
	}
	return value[:6] + "********"
}

// CreateSSLDNSCredential 加密保存一条 DNS API 凭据。
func (s *Store) CreateSSLDNSCredential(ctx context.Context, nodeID, providerID, name string, values map[string]string) (types.SSLDNSCredential, error) {
	encrypted, err := s.encryptSecretMap(values)
	if err != nil {
		return types.SSLDNSCredential{}, err
	}
	id, err := randomCredential(12)
	if err != nil {
		return types.SSLDNSCredential{}, err
	}
	now := Timestamp{Time: time.Now().UTC()}
	record := SSLDNSCredential{ID: "cred_" + id, NodeID: nodeID, ProviderID: providerID, Name: name, Secret: encrypted, CreatedAt: now, UpdatedAt: now}
	if err := s.db.WithContext(ctx).Create(&record).Error; err != nil {
		return types.SSLDNSCredential{}, fmt.Errorf("create ssl dns credential: %w", err)
	}
	return s.credentialToType(ctx, record)
}

// UpdateSSLDNSCredential 更新凭据；values 为 nil 表示保留原值。
func (s *Store) UpdateSSLDNSCredential(ctx context.Context, nodeID, id, name string, values map[string]string) (types.SSLDNSCredential, error) {
	var record SSLDNSCredential
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.SSLDNSCredential{}, ErrSSLCredentialNotFound
	}
	if err != nil {
		return types.SSLDNSCredential{}, err
	}
	updates := map[string]any{"name": name, "updated_at": Timestamp{Time: time.Now().UTC()}}
	if values != nil {
		encrypted, err := s.encryptSecretMap(values)
		if err != nil {
			return types.SSLDNSCredential{}, err
		}
		updates["secret"] = encrypted
	}
	if err := s.db.WithContext(ctx).Model(&SSLDNSCredential{}).Where("node_id = ? AND id = ?", nodeID, id).Updates(updates).Error; err != nil {
		return types.SSLDNSCredential{}, fmt.Errorf("update ssl dns credential: %w", err)
	}
	record.Name, record.UpdatedAt = name, updates["updated_at"].(Timestamp)
	if values != nil {
		record.Secret = updates["secret"].(string)
	}
	return s.credentialToType(ctx, record)
}

// DeleteSSLDNSCredential 删除凭据；仍被证书或 ACME 设置引用时返回 ErrSSLCredentialInUse。
func (s *Store) DeleteSSLDNSCredential(ctx context.Context, nodeID, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&SSLCertificate{}).Where("node_id = ? AND dns_credential_id = ?", nodeID, id).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrSSLCredentialInUse
		}
		if err := tx.Model(&SSLSetting{}).Where("node_id = ? AND dns_credential_id = ?", nodeID, id).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrSSLCredentialInUse
		}
		result := tx.Where("node_id = ? AND id = ?", nodeID, id).Delete(&SSLDNSCredential{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrSSLCredentialNotFound
		}
		return nil
	})
}

// GetDNSCredentialSecret 解密返回凭据的明文环境变量映射；
// 控制中心在 Agent 领取 ssl.issue 任务或本机执行任务时调用，明文不落库。
func (s *Store) GetDNSCredentialSecret(ctx context.Context, nodeID, id string) (map[string]string, error) {
	var record SSLDNSCredential
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrSSLCredentialNotFound
	}
	if err != nil {
		return nil, err
	}
	plain, err := s.decryptSecret(record.Secret)
	if err != nil {
		return nil, err
	}
	values := map[string]string{}
	if err := json.Unmarshal([]byte(plain), &values); err != nil {
		return nil, fmt.Errorf("decode dns credential: %w", err)
	}
	return values, nil
}

func (s *Store) encryptSecretMap(values map[string]string) (string, error) {
	data, err := json.Marshal(values)
	if err != nil {
		return "", err
	}
	return s.encryptSecret(string(data))
}

// encryptSecret 使用 AES-256-GCM 加密明文，返回 base64(nonce||ciphertext)。
func (s *Store) encryptSecret(plain string) (string, error) {
	block, err := aes.NewCipher(s.secretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, []byte(plain), nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

func (s *Store) decryptSecret(encoded string) (string, error) {
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(s.secretKey)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(data) < gcm.NonceSize() {
		return "", errors.New("secret ciphertext too short")
	}
	plain, err := gcm.Open(nil, data[:gcm.NonceSize()], data[gcm.NonceSize():], nil)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
