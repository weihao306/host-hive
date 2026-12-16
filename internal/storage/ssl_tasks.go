package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

// CreateLocalAgentTask 为本机节点创建一条任务记录；控制中心在自己的进程内异步执行
// （SSL 证书与 acme.sh 任务），与 Agent 任务共用同一张表和任务日志页面。
func (s *Store) CreateLocalAgentTask(ctx context.Context, params AgentTaskParams) (AgentTask, error) {
	task, err := newAgentTask(params)
	if err != nil {
		return AgentTask{}, err
	}
	err = retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var count int64
			if err := tx.Model(&Node{}).Where("id = ? AND status NOT IN ?", params.NodeID, []string{types.NodeStatusPending, types.NodeStatusDisabled}).Count(&count).Error; err != nil {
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
		Where("id = ? AND node_id = ? AND status = ?", taskID, nodeID, types.AgentTaskStatusQueued).
		Updates(map[string]any{"status": types.AgentTaskStatusRunning, "started_at": now})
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
		Where("id = ? AND node_id = ? AND status = ?", taskID, nodeID, types.AgentTaskStatusQueued).
		Updates(map[string]any{"status": types.AgentTaskStatusFailed, "error": "已取消", "finished_at": now})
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
		if task.Status != types.AgentTaskStatusSucceeded && task.Status != types.AgentTaskStatusFailed {
			return nil
		}
		succeeded := task.Status == types.AgentTaskStatusSucceeded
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
