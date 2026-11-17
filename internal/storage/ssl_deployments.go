package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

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
