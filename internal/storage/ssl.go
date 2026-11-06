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

	"host-hive/pkg/types"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SSLCertificate 是一张 ACME 证书的持久化模型。证书内容（有效期、序列号等）
// 由节点解析证书文件后上报，控制中心不保存私钥。
type SSLCertificate struct {
	ID         string   `gorm:"primaryKey;size:64"`
	NodeID     string   `gorm:"column:node_id;size:64;not null;index;uniqueIndex:idx_ssl_cert_node_domain"`
	Domain     string   `gorm:"size:253;not null;uniqueIndex:idx_ssl_cert_node_domain"`
	AltDomains []string `gorm:"column:alt_domains;serializer:json;type:text;not null;default:'[]'"`
	Status     string   `gorm:"size:16;not null"`
	Error      string   `gorm:"size:2000;not null;default:''"`
	KeyType    string   `gorm:"column:key_type;size:8;not null;default:'ecc'"`
	CA         string   `gorm:"column:ca;size:32;not null;default:''"`
	// 以下字段由节点解析证书文件后回填。
	Issuer        string     `gorm:"size:255;not null;default:''"`
	Serial        string     `gorm:"size:128;not null;default:''"`
	Fingerprint   string     `gorm:"size:128;not null;default:''"`
	PublicKeyAlgo string     `gorm:"column:public_key_algo;size:128;not null;default:''"`
	NotBefore     *Timestamp `gorm:"column:not_before;type:text"`
	NotAfter      *Timestamp `gorm:"column:not_after;type:text"`
	CertDir       string     `gorm:"column:cert_dir;size:1024;not null;default:''"`
	Files         []types.SSLCertFile `gorm:"serializer:json;type:text;not null;default:'[]'"`
	// 签发参数，重新签发时沿用。
	ValidationMode  string `gorm:"column:validation_mode;size:16;not null"`
	DNSProvider     string `gorm:"column:dns_provider;size:32;not null;default:''"`
	DNSMode         string `gorm:"column:dns_mode;size:16;not null;default:''"`
	DNSCredentialID string `gorm:"column:dns_credential_id;size:64;not null;default:''"`
	ChallengeAlias  string `gorm:"column:challenge_alias;size:253;not null;default:''"`
	Webroot         string `gorm:"size:1024;not null;default:''"`
	StandalonePort  int    `gorm:"column:standalone_port;not null;default:0"`
	AutoRenew       bool   `gorm:"column:auto_renew;not null;default:true"`
	RenewDays       int    `gorm:"column:renew_days;not null;default:30"`
	// ChallengeRecords 是 DNS 手动验证待添加的 TXT 记录，签发完成后清空。
	ChallengeRecords []types.SSLChallengeRecord `gorm:"column:challenge_records;serializer:json;type:text;not null;default:'[]'"`
	// Deployments 是证书部署到的网站；DeployWebsiteIDs 是签发成功后要自动部署的网站。
	Deployments      []types.SSLDeployment `gorm:"serializer:json;type:text;not null;default:'[]'"`
	DeployWebsiteIDs []string              `gorm:"column:deploy_website_ids;serializer:json;type:text;not null;default:'[]'"`
	IssuedAt         *Timestamp            `gorm:"column:issued_at;type:text"`
	CreatedAt        Timestamp             `gorm:"type:text;not null"`
	UpdatedAt        Timestamp             `gorm:"type:text;not null"`
}

// SSLSetting 是每个节点独立保存的 ACME 环境设置。EABHmac 以加密形式保存。
type SSLSetting struct {
	NodeID           string    `gorm:"primaryKey;size:64"`
	Email            string    `gorm:"size:255;not null;default:''"`
	DefaultCA        string    `gorm:"column:default_ca;size:32;not null;default:'letsencrypt'"`
	DefaultKeyType   string    `gorm:"column:default_key_type;size:8;not null;default:'ecc'"`
	EABKid           string    `gorm:"column:eab_kid;size:255;not null;default:''"`
	EABHmacEncrypted string    `gorm:"column:eab_hmac;size:1024;not null;default:''"`
	DefaultValidation string   `gorm:"column:default_validation;size:16;not null;default:'http-auto'"`
	DefaultHTTPMode  string    `gorm:"column:default_http_mode;size:16;not null;default:''"`
	DNSProviderID    string    `gorm:"column:dns_provider_id;size:32;not null;default:''"`
	DNSCredentialID  string    `gorm:"column:dns_credential_id;size:64;not null;default:''"`
	AutoRenew        bool      `gorm:"column:auto_renew;not null;default:true"`
	RenewDays        int       `gorm:"column:renew_days;not null;default:30"`
	UpdatedAt        Timestamp `gorm:"type:text;not null"`
}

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

var (
	// ErrSSLCertNotFound 表示证书记录不存在。
	ErrSSLCertNotFound = errors.New("ssl certificate not found")
	// ErrSSLCertExists 表示同一节点已存在相同主域名的证书记录。
	ErrSSLCertExists = errors.New("ssl certificate domain exists")
	// ErrSSLCredentialNotFound 表示 DNS 凭据不存在。
	ErrSSLCredentialNotFound = errors.New("ssl dns credential not found")
	// ErrSSLCredentialInUse 表示凭据仍被证书或设置引用，不能删除。
	ErrSSLCredentialInUse = errors.New("ssl dns credential in use")
)

// sslCertColumns 是证书记录全部可变列，更新时显式选择，保证零值也能写入。
var sslCertColumns = []string{
	"alt_domains", "status", "error", "key_type", "ca", "issuer", "serial", "fingerprint",
	"public_key_algo", "not_before", "not_after", "cert_dir", "files", "validation_mode",
	"dns_provider", "dns_mode", "dns_credential_id", "challenge_alias", "webroot",
	"standalone_port", "auto_renew", "renew_days", "challenge_records", "deployments",
	"deploy_website_ids", "issued_at", "updated_at",
}

func sslCertRecord(cert types.SSLCertificate) SSLCertificate {
	record := SSLCertificate{
		ID: cert.ID, NodeID: cert.NodeID, Domain: cert.Domain,
		AltDomains: nonNilStrings(cert.AltDomains), Status: cert.Status,
		Error: truncateWebsiteError(cert.Error), KeyType: cert.KeyType, CA: cert.CA,
		Issuer: cert.Issuer, Serial: cert.Serial, Fingerprint: cert.Fingerprint,
		PublicKeyAlgo: cert.PublicKeyAlgo, CertDir: cert.CertDir,
		Files: nonNilCertFiles(cert.Files),
		ValidationMode: cert.ValidationMode, DNSProvider: cert.DNSProvider,
		DNSMode: cert.DNSMode, DNSCredentialID: cert.DNSCredentialID,
		ChallengeAlias: cert.ChallengeAlias, Webroot: cert.Webroot,
		StandalonePort: cert.StandalonePort, AutoRenew: cert.AutoRenew, RenewDays: cert.RenewDays,
		ChallengeRecords: nonNilChallengeRecords(cert.ChallengeRecords),
		Deployments:      nonNilDeployments(cert.Deployments),
		DeployWebsiteIDs: nonNilStrings(cert.DeployWebsiteIDs),
	}
	if cert.RenewDays <= 0 {
		record.RenewDays = 30
	}
	if cert.NotBefore != nil {
		value := Timestamp{Time: cert.NotBefore.UTC()}
		record.NotBefore = &value
	}
	if cert.NotAfter != nil {
		value := Timestamp{Time: cert.NotAfter.UTC()}
		record.NotAfter = &value
	}
	if cert.IssuedAt != nil {
		value := Timestamp{Time: cert.IssuedAt.UTC()}
		record.IssuedAt = &value
	}
	return record
}

func (r SSLCertificate) toType() types.SSLCertificate {
	cert := types.SSLCertificate{
		ID: r.ID, NodeID: r.NodeID, Domain: r.Domain,
		AltDomains: nonNilStrings(r.AltDomains), Status: r.Status, Error: r.Error,
		KeyType: r.KeyType, CA: r.CA, Issuer: r.Issuer, Serial: r.Serial,
		Fingerprint: r.Fingerprint, PublicKeyAlgo: r.PublicKeyAlgo, CertDir: r.CertDir,
		Files: nonNilCertFiles(r.Files),
		ValidationMode: r.ValidationMode, DNSProvider: r.DNSProvider,
		DNSMode: r.DNSMode, DNSCredentialID: r.DNSCredentialID,
		ChallengeAlias: r.ChallengeAlias, Webroot: r.Webroot,
		StandalonePort: r.StandalonePort, AutoRenew: r.AutoRenew, RenewDays: r.RenewDays,
		ChallengeRecords: nonNilChallengeRecords(r.ChallengeRecords),
		Deployments:      nonNilDeployments(r.Deployments),
		DeployWebsiteIDs: nonNilStrings(r.DeployWebsiteIDs),
		CreatedAt:        r.CreatedAt.Time.UTC(),
		UpdatedAt:        r.UpdatedAt.Time.UTC(),
	}
	if r.NotBefore != nil {
		value := r.NotBefore.Time.UTC()
		cert.NotBefore = &value
	}
	if r.NotAfter != nil {
		value := r.NotAfter.Time.UTC()
		cert.NotAfter = &value
		remaining := int(time.Until(value).Hours() / 24)
		if remaining < 0 {
			remaining = 0
		}
		cert.ExpiresInDays = remaining
	}
	if r.IssuedAt != nil {
		value := r.IssuedAt.Time.UTC()
		cert.IssuedAt = &value
	}
	return cert
}

func nonNilCertFiles(values []types.SSLCertFile) []types.SSLCertFile {
	if values == nil {
		return []types.SSLCertFile{}
	}
	return values
}

func nonNilChallengeRecords(values []types.SSLChallengeRecord) []types.SSLChallengeRecord {
	if values == nil {
		return []types.SSLChallengeRecord{}
	}
	return values
}

func nonNilDeployments(values []types.SSLDeployment) []types.SSLDeployment {
	if values == nil {
		return []types.SSLDeployment{}
	}
	return values
}

// CreateSSLCertificate 写入一条新的证书记录；同一节点主域名冲突时返回 ErrSSLCertExists。
func (s *Store) CreateSSLCertificate(ctx context.Context, cert types.SSLCertificate) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := sslCertRecord(cert)
	record.CreatedAt, record.UpdatedAt = now, now
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&SSLCertificate{}).Where("node_id = ? AND domain = ?", cert.NodeID, cert.Domain).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrSSLCertExists
		}
		if err := tx.Create(&record).Error; err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return ErrSSLCertExists
			}
			return fmt.Errorf("create ssl certificate: %w", err)
		}
		return nil
	})
}

// UpdateSSLCertificate 覆盖证书记录的全部可变列。
func (s *Store) UpdateSSLCertificate(ctx context.Context, cert types.SSLCertificate) error {
	record := sslCertRecord(cert)
	record.UpdatedAt = Timestamp{Time: time.Now().UTC()}
	result := s.db.WithContext(ctx).Model(&SSLCertificate{}).
		Where("node_id = ? AND id = ?", cert.NodeID, cert.ID).
		Select(sslCertColumns).Updates(record)
	if result.Error != nil {
		return fmt.Errorf("update ssl certificate: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrSSLCertNotFound
	}
	return nil
}

// DeleteSSLCertificate 删除证书记录（节点上的证书文件由 ssl.delete 任务清理）。
func (s *Store) DeleteSSLCertificate(ctx context.Context, nodeID, certID string) error {
	result := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, certID).Delete(&SSLCertificate{})
	if result.Error != nil {
		return fmt.Errorf("delete ssl certificate: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrSSLCertNotFound
	}
	return nil
}

func (s *Store) ListSSLCertificates(ctx context.Context, nodeID string) ([]types.SSLCertificate, error) {
	var records []SSLCertificate
	if err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("created_at DESC").Find(&records).Error; err != nil {
		return nil, fmt.Errorf("list ssl certificates: %w", err)
	}
	certs := make([]types.SSLCertificate, 0, len(records))
	for _, record := range records {
		cert := record.toType()
		s.attachLatestSSLTask(ctx, &cert)
		certs = append(certs, cert)
	}
	return certs, nil
}

func (s *Store) GetSSLCertificate(ctx context.Context, nodeID, certID string) (types.SSLCertificate, error) {
	var record SSLCertificate
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, certID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.SSLCertificate{}, ErrSSLCertNotFound
	}
	if err != nil {
		return types.SSLCertificate{}, fmt.Errorf("get ssl certificate: %w", err)
	}
	cert := record.toType()
	s.attachLatestSSLTask(ctx, &cert)
	return cert, nil
}

// attachLatestSSLTask 填充证书最近一个 ssl.* 任务的 ID（按 Method 中的域名匹配），
// 供页面展示任务进度与取消操作；查询失败不影响证书本身。
func (s *Store) attachLatestSSLTask(ctx context.Context, cert *types.SSLCertificate) {
	var task AgentTask
	method := "%:" + cert.Domain
	err := s.db.WithContext(ctx).
		Where("node_id = ? AND type LIKE ? AND method LIKE ?", cert.NodeID, "ssl.%", method).
		Order("created_at DESC").Take(&task).Error
	if err == nil {
		cert.TaskID = task.ID
	}
}

// ApplySSLCertStatus 写入节点上报的证书文件解析结果。签发中的证书在文件出现后
// 转为 active，并记录签发时间；文件缺失时只更新已知字段，不改变状态。
// status.ChallengeRecords 非空时（DNS 手动验证第一阶段）保存待添加的 TXT 记录。
func (s *Store) ApplySSLCertStatus(ctx context.Context, nodeID string, status types.AgentSSLCertStatus) error {
	return retryOnBusy(func() error { return s.applySSLCertStatusOnce(ctx, nodeID, status) })
}

func (s *Store) applySSLCertStatusOnce(ctx context.Context, nodeID string, status types.AgentSSLCertStatus) error {
	var record SSLCertificate
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, status.ID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil // 证书已被删除，忽略迟到的上报。
	}
	if err != nil {
		return fmt.Errorf("load ssl certificate: %w", err)
	}
	if !status.Found && status.ChallengeRecords == nil {
		return nil
	}
	if status.Found {
		record.Issuer = status.Issuer
		record.Serial = status.Serial
		record.Fingerprint = status.Fingerprint
		record.PublicKeyAlgo = status.PublicKeyAlgo
		record.CertDir = status.CertDir
		if status.KeyType != "" {
			record.KeyType = status.KeyType
		}
		if status.AltDomains != nil {
			record.AltDomains = nonNilStrings(status.AltDomains)
		}
		if status.NotBefore != nil {
			value := Timestamp{Time: status.NotBefore.UTC()}
			record.NotBefore = &value
		}
		if status.NotAfter != nil {
			value := Timestamp{Time: status.NotAfter.UTC()}
			record.NotAfter = &value
		}
		if status.Files != nil {
			record.Files = nonNilCertFiles(status.Files)
		}
		if record.Status == types.SSLCertIssuing {
			record.Status = types.SSLCertActive
			record.Error = ""
			record.ChallengeRecords = []types.SSLChallengeRecord{}
			if status.NotBefore != nil {
				value := Timestamp{Time: status.NotBefore.UTC()}
				record.IssuedAt = &value
			} else {
				value := Timestamp{Time: time.Now().UTC()}
				record.IssuedAt = &value
			}
		}
	} else if status.ChallengeRecords != nil {
		record.ChallengeRecords = nonNilChallengeRecords(status.ChallengeRecords)
	}
	record.UpdatedAt = Timestamp{Time: time.Now().UTC()}
	// 用结构体走 GORM 的 JSON 序列化器，保证列值是 JSON 而不是再编码的字符串。
	return s.db.WithContext(ctx).Model(&SSLCertificate{}).
		Where("node_id = ? AND id = ?", nodeID, status.ID).
		Select("issuer", "serial", "fingerprint", "public_key_algo", "cert_dir", "key_type",
			"alt_domains", "not_before", "not_after", "files", "status", "error",
			"challenge_records", "issued_at", "updated_at").
		Updates(record).Error
}

// SaveSSLCertStatuses 批量写入一个节点的证书解析结果。
func (s *Store) SaveSSLCertStatuses(ctx context.Context, nodeID string, statuses []types.AgentSSLCertStatus) error {
	for _, status := range statuses {
		if err := s.ApplySSLCertStatus(ctx, nodeID, status); err != nil {
			return err
		}
	}
	return nil
}

// ListAgentSSLCertRefs 返回节点上需要 Agent 解析的证书引用（未撤销且非签发失败的记录）。
func (s *Store) ListAgentSSLCertRefs(ctx context.Context, nodeID string) ([]types.AgentSSLCertRef, error) {
	var records []SSLCertificate
	err := s.db.WithContext(ctx).Where("node_id = ? AND status IN ?", nodeID, []string{types.SSLCertIssuing, types.SSLCertActive}).Find(&records).Error
	if err != nil {
		return nil, fmt.Errorf("list ssl certificates: %w", err)
	}
	refs := make([]types.AgentSSLCertRef, 0, len(records))
	for _, record := range records {
		refs = append(refs, types.AgentSSLCertRef{ID: record.ID, Domain: record.Domain, ECC: record.KeyType != types.SSLKeyTypeRSA, CertDir: record.CertDir})
	}
	return refs, nil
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

// CreateLocalAgentTask 为本机节点创建一条任务记录；控制中心在自己的进程内异步执行
//（SSL 证书与 acme.sh 任务），与 Agent 任务共用同一张表和任务日志页面。
func (s *Store) CreateLocalAgentTask(ctx context.Context, params AgentTaskParams) (AgentTask, error) {
	task, err := newAgentTask(params)
	if err != nil {
		return AgentTask{}, err
	}
	err = retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var count int64
			if err := tx.Model(&Node{}).Where("id = ? AND status NOT IN ?", params.NodeID, []string{"pending", "disabled"}).Count(&count).Error; err != nil {
				return err
			}
			if count == 0 {
				return ErrNodeNotFound
			}
			return tx.Create(&task).Error
		})
	})
	if err != nil {
		return AgentTask{}, err
	}
	return task, nil
}

// StartLocalAgentTask 把本机排队中的任务置为 running（queued -> running 条件更新）；
// 任务在执行开始前被取消时返回 false，调用方不再执行。
func (s *Store) StartLocalAgentTask(ctx context.Context, nodeID, taskID string) (bool, error) {
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&AgentTask{}).
		Where("id = ? AND node_id = ? AND status = ?", taskID, nodeID, "queued").
		Updates(map[string]any{"status": "running", "started_at": now})
	if result.Error != nil {
		return false, fmt.Errorf("start local agent task: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// CancelQueuedAgentTask 取消尚未开始执行的任务（queued → failed，错误信息为「已取消」）。
// 任务已被领取时返回 false，由调用方决定如何提示。
func (s *Store) CancelQueuedAgentTask(ctx context.Context, nodeID, taskID string) (bool, error) {
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&AgentTask{}).
		Where("id = ? AND node_id = ? AND status = ?", taskID, nodeID, "queued").
		Updates(map[string]any{"status": "failed", "error": "已取消", "finished_at": now})
	if result.Error != nil {
		return false, fmt.Errorf("cancel agent task: %w", result.Error)
	}
	return result.RowsAffected > 0, nil
}

// CompleteSSLTask 在 ssl.* 任务到达终态后回写证书与网站状态：
//   - ssl.issue 失败时证书转为 failed；成功且带自动部署时写入网站的 SSL 配置；
//   - ssl.renew 失败时把错误记录到证书（状态保持，供页面提示手工续期）；
//   - ssl.revoke 成功时证书转为 revoked；
//   - ssl.deploy 成功时写入/清除网站的 SSL 配置并更新部署状态。
//
// 证书内容（有效期等）不在这里回写，由节点的证书文件解析上报刷新。
// 本机任务协程与 HTTP 处理器并发写库时可能出现「database is locked」，重试整个回写事务。
func (s *Store) CompleteSSLTask(ctx context.Context, nodeID, taskID string) error {
	return retryOnBusy(func() error { return s.completeSSLTaskOnce(ctx, nodeID, taskID) })
}

func (s *Store) completeSSLTaskOnce(ctx context.Context, nodeID, taskID string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task AgentTask
		err := tx.Where("id = ? AND node_id = ? AND type LIKE ?", taskID, nodeID, "ssl.%").Take(&task).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if task.Status != "succeeded" && task.Status != "failed" {
			return nil
		}
		succeeded := task.Status == "succeeded"
		switch task.Type {
		case types.AgentTaskSSLIssue:
			var payload types.SSLIssuePayload
			if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
				return nil
			}
			return s.completeSSLIssue(ctx, tx, nodeID, task, payload, succeeded)
		case types.AgentTaskSSLRenew:
			var payload types.SSLActionPayload
			if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
				return nil
			}
			return s.completeSSLRenew(ctx, tx, nodeID, payload, task.Error, succeeded)
		case types.AgentTaskSSLRevoke:
			var payload types.SSLActionPayload
			if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
				return nil
			}
			return s.completeSSLRevoke(ctx, tx, nodeID, payload, succeeded)
		case types.AgentTaskSSLDeploy:
			var payload types.SSLDeployPayload
			if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
				return nil
			}
			return s.completeSSLDeploy(ctx, tx, nodeID, payload, task.Error, succeeded)
		}
		return nil
	})
}

func (s *Store) completeSSLIssue(ctx context.Context, tx *gorm.DB, nodeID string, task AgentTask, payload types.SSLIssuePayload, succeeded bool) error {
	var record SSLCertificate
	err := tx.Where("node_id = ? AND id = ?", nodeID, payload.CertificateID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !succeeded {
		message := task.Error
		if message == "" {
			message = "签发失败"
		}
		return tx.Model(&SSLCertificate{}).Where("node_id = ? AND id = ?", nodeID, record.ID).
			Updates(map[string]any{"status": types.SSLCertFailed, "error": truncateWebsiteError(message),
				"updated_at": Timestamp{Time: time.Now().UTC()}}).Error
	}
	// 手动 DNS 验证的第一阶段只输出 TXT 记录，证书仍未签发，不做部署回写。
	if payload.DNSMode == types.SSLDNSModeManual && !payload.ManualContinue {
		return nil
	}
	// 签发成功且要求自动部署：写入相关网站的 SSL 配置并标记部署生效。
	if len(payload.DeployWebsiteIDs) == 0 {
		return nil
	}
	ssl, err := s.websiteSSLForCert(ctx, tx, nodeID, record)
	if err != nil {
		return err
	}
	return s.applySSLDeployments(ctx, tx, nodeID, record.ID, payload.DeployWebsiteIDs, &ssl, succeeded, "")
}

func (s *Store) completeSSLRenew(ctx context.Context, tx *gorm.DB, nodeID string, payload types.SSLActionPayload, taskError string, succeeded bool) error {
	updates := map[string]any{"updated_at": Timestamp{Time: time.Now().UTC()}}
	if succeeded {
		updates["error"] = ""
	} else {
		message := taskError
		if message == "" {
			message = "续期失败"
		}
		updates["error"] = truncateWebsiteError(message)
	}
	return tx.Model(&SSLCertificate{}).Where("node_id = ? AND id = ? AND status <> ?", nodeID, payload.CertificateID, types.SSLCertRevoked).
		Updates(updates).Error
}

func (s *Store) completeSSLRevoke(ctx context.Context, tx *gorm.DB, nodeID string, payload types.SSLActionPayload, succeeded bool) error {
	if !succeeded {
		return nil
	}
	return tx.Model(&SSLCertificate{}).Where("node_id = ? AND id = ?", nodeID, payload.CertificateID).
		Updates(map[string]any{"status": types.SSLCertRevoked, "error": "",
			"updated_at": Timestamp{Time: time.Now().UTC()}}).Error
}

func (s *Store) completeSSLDeploy(ctx context.Context, tx *gorm.DB, nodeID string, payload types.SSLDeployPayload, taskError string, succeeded bool) error {
	var record SSLCertificate
	err := tx.Where("node_id = ? AND id = ?", nodeID, payload.CertificateID).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	var ssl *types.WebsiteSSL
	if !payload.Undeploy {
		value, err := s.websiteSSLForCert(ctx, tx, nodeID, record)
		if err != nil {
			return err
		}
		ssl = &value
	}
	return s.applySSLDeployments(ctx, tx, nodeID, record.ID, payload.WebsiteIDs, ssl, succeeded, taskError)
}

// websiteSSLForCert 按证书记录推导网站的 SSL 配置：证书目录缺失时按 acme.sh 的
// 目录规则（节点 acme home + 域名[_ecc]）计算。
func (s *Store) websiteSSLForCert(ctx context.Context, tx *gorm.DB, nodeID string, record SSLCertificate) (types.WebsiteSSL, error) {
	certDir := record.CertDir
	if certDir == "" {
		var node Node
		if err := tx.Select("acme_home").Where("id = ?", nodeID).Take(&node).Error; err != nil {
			return types.WebsiteSSL{}, err
		}
		home := node.AcmeHome
		if home == "" {
			home = "/root/.acme.sh"
		}
		certDir = home + "/" + types.AcmeCertDirName(record.Domain, record.KeyType != types.SSLKeyTypeRSA)
	}
	return types.WebsiteSSL{
		Enabled:  true,
		CertID:   record.ID,
		CertPath: certDir + "/fullchain.cer",
		KeyPath:  certDir + "/" + types.AcmeKeyFileName(record.Domain),
	}, nil
}

// applySSLDeployments 更新网站的 SSL 配置列并同步证书记录的部署状态。
// ssl 为 nil 表示取消部署（清除网站的 SSL 配置）。
func (s *Store) applySSLDeployments(ctx context.Context, tx *gorm.DB, nodeID, certID string, websiteIDs []string, ssl *types.WebsiteSSL, succeeded bool, taskError string) error {
	now := time.Now().UTC()
	status := types.SSLDeployApplied
	if !succeeded {
		status = types.SSLDeployFailed
	}
	for _, websiteID := range websiteIDs {
		if succeeded {
			var site Website
			if err := tx.Where("node_id = ? AND id = ?", nodeID, websiteID).Take(&site).Error; err != nil {
				continue
			}
			value := types.WebsiteSSL{}
			if ssl != nil {
				value = *ssl
			}
			site.SSL = value
			// 用结构体走 JSON 序列化器，保证 ssl 列是对象而不是再编码的字符串。
			if err := tx.Model(&Website{}).Where("node_id = ? AND id = ?", nodeID, websiteID).
				Select("ssl").Updates(site).Error; err != nil {
				return err
			}
		}
	}
	// 同步证书记录中的部署列表。
	var record SSLCertificate
	if err := tx.Where("node_id = ? AND id = ?", nodeID, certID).Take(&record).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		return err
	}
	deployments := nonNilDeployments(record.Deployments)
	remaining := make([]types.SSLDeployment, 0, len(deployments))
	for _, deployment := range deployments {
		if !containsString(websiteIDs, deployment.WebsiteID) {
			remaining = append(remaining, deployment)
		}
	}
	if ssl != nil {
		for _, websiteID := range websiteIDs {
			var site Website
			if err := tx.Select("domain", "target").Where("node_id = ? AND id = ?", nodeID, websiteID).Take(&site).Error; err != nil {
				continue
			}
			entry := types.SSLDeployment{WebsiteID: websiteID, Domain: site.Domain, Target: site.Target, Status: status}
			if succeeded {
				entry.DeployedAt = now.Format(time.RFC3339)
			} else {
				entry.Error = truncateReachabilityError(taskError)
			}
			remaining = append(remaining, entry)
		}
	}
	record.Deployments = remaining
	record.UpdatedAt = Timestamp{Time: now}
	return tx.Model(&SSLCertificate{}).Where("node_id = ? AND id = ?", nodeID, certID).
		Select("deployments", "updated_at").Updates(record).Error
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// ClearWebsitesSSL 清除指定网站的 SSL 配置（证书删除时调用；证书记录已被删除，
// 后续 ssl.deploy 任务的结果回写不会更新网站，需要在这里立即清理）。
func (s *Store) ClearWebsitesSSL(ctx context.Context, nodeID string, websiteIDs []string) error {
	return retryOnBusy(func() error { return s.clearWebsitesSSLOnce(ctx, nodeID, websiteIDs) })
}

func (s *Store) clearWebsitesSSLOnce(ctx context.Context, nodeID string, websiteIDs []string) error {
	for _, websiteID := range websiteIDs {
		var site Website
		if err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, websiteID).Take(&site).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				continue
			}
			return fmt.Errorf("load website %s: %w", websiteID, err)
		}
		site.SSL = types.WebsiteSSL{}
		// 用结构体走 JSON 序列化器，保证 ssl 列是对象而不是再编码的字符串。
		if err := s.db.WithContext(ctx).Model(&Website{}).Where("node_id = ? AND id = ?", nodeID, websiteID).
			Select("ssl").Updates(site).Error; err != nil {
			return fmt.Errorf("clear website ssl %s: %w", websiteID, err)
		}
	}
	return nil
}

// SetSSLCertDeployments 覆盖证书记录的部署列表（部署排队时写入 pending 状态）。
func (s *Store) SetSSLCertDeployments(ctx context.Context, nodeID, certID string, deployments []types.SSLDeployment) error {
	return retryOnBusy(func() error { return s.setSSLCertDeploymentsOnce(ctx, nodeID, certID, deployments) })
}

func (s *Store) setSSLCertDeploymentsOnce(ctx context.Context, nodeID, certID string, deployments []types.SSLDeployment) error {
	var record SSLCertificate
	if err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, certID).Take(&record).Error; err != nil {
		return err
	}
	record.Deployments = nonNilDeployments(deployments)
	record.UpdatedAt = Timestamp{Time: time.Now().UTC()}
	return s.db.WithContext(ctx).Model(&SSLCertificate{}).Where("node_id = ? AND id = ?", nodeID, certID).
		Select("deployments", "updated_at").Updates(record).Error
}

// CountSSLCertificates 统计节点的证书记录数量。
func (s *Store) CountSSLCertificates(ctx context.Context, nodeID string, count *int64) error {
	return s.db.WithContext(ctx).Model(&SSLCertificate{}).Where("node_id = ?", nodeID).Count(count).Error
}
