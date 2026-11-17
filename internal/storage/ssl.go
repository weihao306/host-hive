package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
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
	Issuer        string              `gorm:"size:255;not null;default:''"`
	Serial        string              `gorm:"size:128;not null;default:''"`
	Fingerprint   string              `gorm:"size:128;not null;default:''"`
	PublicKeyAlgo string              `gorm:"column:public_key_algo;size:128;not null;default:''"`
	NotBefore     *Timestamp          `gorm:"column:not_before;type:text"`
	NotAfter      *Timestamp          `gorm:"column:not_after;type:text"`
	CertDir       string              `gorm:"column:cert_dir;size:1024;not null;default:''"`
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
		Files:          nonNilCertFiles(cert.Files),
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
		Files:          nonNilCertFiles(r.Files),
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

// CountSSLCertificates 统计节点的证书记录数量。
func (s *Store) CountSSLCertificates(ctx context.Context, nodeID string, count *int64) error {
	return s.db.WithContext(ctx).Model(&SSLCertificate{}).Where("node_id = ?", nodeID).Count(count).Error
}
