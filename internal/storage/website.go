package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"host-hive/pkg/types"

	"gorm.io/gorm"
)

// Website is the persistent representation of a managed reverse-proxy site.
type Website struct {
	ID         string                 `gorm:"primaryKey;size:64"`
	NodeID     string                 `gorm:"column:node_id;size:64;not null;index;uniqueIndex:idx_website_node_domain"`
	Domain     string                 `gorm:"size:253;not null;uniqueIndex:idx_website_node_domain"`
	TargetType string                 `gorm:"column:target_type;size:16;not null"`
	Target     string                 `gorm:"size:1024;not null"`
	ProxyHost  string                 `gorm:"column:proxy_host;size:255;not null"`
	Rewrites   []types.WebsiteRewrite `gorm:"serializer:json;type:text;not null"`
	Note       string                 `gorm:"size:1000;not null"`
	Enabled    bool                   `gorm:"not null;default:false"`
	State      string                 `gorm:"size:16;not null"`
	Error      string                 `gorm:"size:2000;not null"`
	CreatedAt  Timestamp              `gorm:"type:text;not null"`
	UpdatedAt  Timestamp              `gorm:"type:text;not null"`
}

func (s *Store) ListWebsites(ctx context.Context, nodeID string) ([]types.Website, error) {
	var records []Website
	if err := s.db.WithContext(ctx).Where("node_id = ?", nodeID).Order("domain ASC").Find(&records).Error; err != nil {
		return nil, fmt.Errorf("list websites: %w", err)
	}
	result := make([]types.Website, 0, len(records))
	for _, record := range records {
		result = append(result, record.toType())
	}
	return result, nil
}

func (s *Store) GetWebsite(ctx context.Context, nodeID, id string) (types.Website, error) {
	var record Website
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.Website{}, ErrWebsiteNotFound
	}
	if err != nil {
		return types.Website{}, fmt.Errorf("get website %q: %w", id, err)
	}
	return record.toType(), nil
}

func (s *Store) CreateWebsite(ctx context.Context, website types.Website) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := Website{
		ID: website.ID, NodeID: website.NodeID, Domain: website.Domain,
		TargetType: website.TargetType, Target: website.Target, ProxyHost: website.ProxyHost,
		Rewrites: nonNilRewrites(website.Rewrites), Note: website.Note, Enabled: website.Enabled,
		State: website.State, Error: website.Error, CreatedAt: now, UpdatedAt: now,
	}
	if err := s.db.WithContext(ctx).Create(&record).Error; err != nil {
		return fmt.Errorf("create website: %w", err)
	}
	return nil
}

func (s *Store) UpdateWebsite(ctx context.Context, website types.Website) error {
	record := Website{
		ID: website.ID, NodeID: website.NodeID, Domain: website.Domain,
		TargetType: website.TargetType, Target: website.Target, ProxyHost: website.ProxyHost,
		Rewrites: nonNilRewrites(website.Rewrites), Note: website.Note, Enabled: website.Enabled,
		State: website.State, Error: website.Error, UpdatedAt: Timestamp{Time: time.Now().UTC()},
	}
	// Select every mutable column so zero values (for example disabled websites) are written,
	// and pass a struct so GORM applies the JSON serializer to rewrites instead of binding NULL.
	result := s.db.WithContext(ctx).Model(&Website{}).
		Where("node_id = ? AND id = ?", website.NodeID, website.ID).
		Select("domain", "target_type", "target", "proxy_host", "rewrites", "note", "enabled", "state", "error", "updated_at").
		Updates(record)
	if result.Error != nil {
		return fmt.Errorf("update website: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrWebsiteNotFound
	}
	return nil
}

func (s *Store) DeleteWebsite(ctx context.Context, nodeID, id string) error {
	result := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, id).Delete(&Website{})
	if result.Error != nil {
		return fmt.Errorf("delete website: %w", result.Error)
	}
	if result.RowsAffected == 0 {
		return ErrWebsiteNotFound
	}
	return nil
}

func (w Website) toType() types.Website {
	updated := w.UpdatedAt.Time
	return types.Website{ID: w.ID, NodeID: w.NodeID, Domain: w.Domain, TargetType: w.TargetType,
		Target: w.Target, ProxyHost: w.ProxyHost, Rewrites: nonNilRewrites(w.Rewrites), Note: w.Note,
		Enabled: w.Enabled, State: w.State, Error: w.Error, UpdatedAt: updated}
}

func nonNilRewrites(values []types.WebsiteRewrite) []types.WebsiteRewrite {
	if values == nil {
		return []types.WebsiteRewrite{}
	}
	return values
}

var ErrWebsiteNotFound = errors.New("website not found")
var ErrWebsiteExists = errors.New("website domain exists")

// QueueWebsiteCreate 在事务内校验节点与域名冲突，写入待生效网站并排队 website.apply 任务。
// 任务载荷是节点完整的期望网站列表，Agent 拿到后重新校验并整体应用。
func (s *Store) QueueWebsiteCreate(ctx context.Context, nodeID string, website types.Website) (types.Website, AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireWebsiteApplyTarget(tx, nodeID); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&Website{}).Where("node_id = ? AND domain = ?", nodeID, website.Domain).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrWebsiteExists
		}
		return createWebsiteApplyTask(tx, nodeID, website, &task)
	})
	if err != nil {
		return types.Website{}, AgentTask{}, err
	}
	website.State, website.Error = types.WebsiteStatePending, ""
	return website, task, nil
}

// QueueWebsiteUpdate 替换网站记录并重新排队 website.apply 任务。
func (s *Store) QueueWebsiteUpdate(ctx context.Context, nodeID string, website types.Website) (types.Website, AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireWebsiteApplyTarget(tx, nodeID); err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&Website{}).Where("node_id = ? AND domain = ? AND id <> ?", nodeID, website.Domain, website.ID).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrWebsiteExists
		}
		var current int64
		if err := tx.Model(&Website{}).Where("node_id = ? AND id = ?", nodeID, website.ID).Count(&current).Error; err != nil {
			return err
		}
		if current == 0 {
			return ErrWebsiteNotFound
		}
		record := Website{
			ID: website.ID, NodeID: nodeID, Domain: website.Domain,
			TargetType: website.TargetType, Target: website.Target, ProxyHost: website.ProxyHost,
			Rewrites: nonNilRewrites(website.Rewrites), Note: website.Note, Enabled: website.Enabled,
			State: types.WebsiteStatePending, Error: "", UpdatedAt: Timestamp{Time: time.Now().UTC()},
		}
		result := tx.Model(&Website{}).
			Where("node_id = ? AND id = ?", nodeID, website.ID).
			Select("domain", "target_type", "target", "proxy_host", "rewrites", "note", "enabled", "state", "error", "updated_at").
			Updates(record)
		if result.Error != nil {
			return fmt.Errorf("update website: %w", result.Error)
		}
		return queueWebsiteApply(tx, nodeID, types.WebsiteTaskMethod(types.WebsiteOpUpdate, website.Domain), &task)
	})
	if err != nil {
		return types.Website{}, AgentTask{}, err
	}
	website.State, website.Error = types.WebsiteStatePending, ""
	return website, task, nil
}

// QueueWebsiteDelete 删除网站记录并排队 website.apply 任务，让 Agent 收起对应 server 块。
func (s *Store) QueueWebsiteDelete(ctx context.Context, nodeID, websiteID string) (AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireWebsiteApplyTarget(tx, nodeID); err != nil {
			return err
		}
		// 先读出域名写入任务 Method，删除后任务日志仍能展示操作对象。
		var record Website
		if err := tx.Where("node_id = ? AND id = ?", nodeID, websiteID).Take(&record).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrWebsiteNotFound
			}
			return err
		}
		if err := tx.Where("node_id = ? AND id = ?", nodeID, websiteID).Delete(&Website{}).Error; err != nil {
			return err
		}
		return queueWebsiteApply(tx, nodeID, types.WebsiteTaskMethod(types.WebsiteOpDelete, record.Domain), &task)
	})
	return task, err
}

// requireWebsiteApplyTarget 复核节点是可用且已安装 Nginx 的 Agent 节点，
// 并确认没有排队或执行中的 website.apply 任务，避免并发下发互相覆盖。
func requireWebsiteApplyTarget(tx *gorm.DB, nodeID string) error {
	var node Node
	if err := tx.Where("id = ? AND connection_type = ? AND status NOT IN ?", nodeID, "agent", []string{"pending", "disabled"}).Take(&node).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrNodeNotFound
		}
		return err
	}
	if !node.NginxInstalled {
		return ErrNginxNotInstalled
	}
	var count int64
	if err := tx.Model(&AgentTask{}).Where("node_id = ? AND type = ? AND status IN ?", nodeID, types.AgentTaskWebsiteApply, []string{"queued", "running"}).Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return ErrTaskConflict
	}
	return nil
}

// ErrNginxNotInstalled 表示目标 Agent 节点尚未安装 Nginx，无法下发网站配置。
var ErrNginxNotInstalled = errors.New("nginx is not installed")

// createWebsiteApplyTask 先落库网站记录（pending 状态），再读取完整列表排队任务。
func createWebsiteApplyTask(tx *gorm.DB, nodeID string, website types.Website, task *AgentTask) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := Website{
		ID: website.ID, NodeID: nodeID, Domain: website.Domain,
		TargetType: website.TargetType, Target: website.Target, ProxyHost: website.ProxyHost,
		Rewrites: nonNilRewrites(website.Rewrites), Note: website.Note, Enabled: website.Enabled,
		State: types.WebsiteStatePending, Error: "", CreatedAt: now, UpdatedAt: now,
	}
	if err := tx.Create(&record).Error; err != nil {
		return fmt.Errorf("create website: %w", err)
	}
	return queueWebsiteApply(tx, nodeID, types.WebsiteTaskMethod(types.WebsiteOpCreate, website.Domain), task)
}

// queueWebsiteApply 排队 website.apply 任务；method 记录触发操作和域名（如 "create:example.com"），
// 只用于任务日志展示，Agent 执行内容始终以载荷中的完整网站列表为准。
func queueWebsiteApply(tx *gorm.DB, nodeID, method string, task *AgentTask) error {
	var records []Website
	if err := tx.Where("node_id = ?", nodeID).Order("domain ASC").Find(&records).Error; err != nil {
		return err
	}
	websites := make([]types.Website, 0, len(records))
	for _, record := range records {
		websites = append(websites, record.toType())
	}
	payload, err := json.Marshal(websites)
	if err != nil {
		return err
	}
	if len(payload) > maxWebsiteApplyPayloadBytes {
		return ErrWebsitePayloadTooLarge
	}
	id, err := randomCredential(32)
	if err != nil {
		return err
	}
	*task = AgentTask{ID: id, NodeID: nodeID, Type: types.AgentTaskWebsiteApply, Method: method, Status: "queued", Payload: string(payload), CreatedAt: time.Now().UTC()}
	return tx.Create(task).Error
}

// RecordLocalWebsiteTask 为本机节点同步执行的网站变更补写一条已结束的任务记录，
// 让本机的添加、更新和删除也出现在任务日志中；applyErr 非空时记录为失败并携带错误信息。
func (s *Store) RecordLocalWebsiteTask(ctx context.Context, nodeID, method string, applyErr error) error {
	id, err := randomCredential(32)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	task := AgentTask{ID: id, NodeID: nodeID, Type: types.AgentTaskWebsiteApply, Method: method,
		Status: "succeeded", CreatedAt: now, StartedAt: &now, FinishedAt: &now}
	if applyErr != nil {
		message := applyErr.Error()
		if len(message) > 2048 {
			message = message[:2048]
		}
		task.Status, task.Error = "failed", message
	}
	if err := s.db.WithContext(ctx).Create(&task).Error; err != nil {
		return fmt.Errorf("record local website task: %w", err)
	}
	return nil
}

// ErrWebsitePayloadTooLarge 表示网站列表超出任务载荷上限。
var ErrWebsitePayloadTooLarge = errors.New("website payload too large")

// CompleteWebsiteApply 在 Agent 上报 website.apply 终态后回写网站状态；
// 只有节点上最新一次 website.apply 任务的结果会生效，避免迟到的重复上报覆盖新状态。
// 成功时全部站点回到 applied，失败时全部标记 error 并携带任务错误信息。
func (s *Store) CompleteWebsiteApply(ctx context.Context, nodeID, taskID string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var task AgentTask
		if err := tx.Where("id = ? AND node_id = ? AND type = ?", taskID, nodeID, types.AgentTaskWebsiteApply).Take(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var latest AgentTask
		err := tx.Where("node_id = ? AND type = ?", nodeID, types.AgentTaskWebsiteApply).Order("created_at DESC").Take(&latest).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && latest.ID != task.ID {
			return nil
		}
		if task.Status != "succeeded" && task.Status != "failed" {
			return nil
		}
		updates := map[string]any{"state": types.WebsiteStateApplied, "error": "", "updated_at": Timestamp{Time: time.Now().UTC()}}
		if task.Status == "failed" {
			message := task.Error
			if message == "" {
				message = "应用 Nginx 配置失败"
			}
			updates["state"] = types.WebsiteStateError
			updates["error"] = truncateWebsiteError(message)
		}
		return tx.Model(&Website{}).Where("node_id = ?", nodeID).Updates(updates).Error
	})
}

func truncateWebsiteError(message string) string {
	if len(message) > 2000 {
		return message[:2000]
	}
	return message
}

func normalizeWebsiteDomain(domain string) string { return strings.ToLower(strings.TrimSpace(domain)) }
