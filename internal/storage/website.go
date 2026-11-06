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
	Aliases    []string               `gorm:"serializer:json;type:text;not null;default:'[]'"`
	TargetType string                 `gorm:"column:target_type;size:16;not null"`
	Target     string                 `gorm:"size:1024;not null"`
	ProxyHost  string                 `gorm:"column:proxy_host;size:255;not null"`
	Rewrites   []types.WebsiteRewrite `gorm:"serializer:json;type:text;not null"`
	// Proxies 是站点的路径级代理规则，与 rewrites 一样以 JSON 序列化保存。
	Proxies []types.WebsiteProxy `gorm:"serializer:json;type:text;not null;default:'[]'"`
	// Redirects 是站点的路径级重定向规则，与 proxies 一样以 JSON 序列化保存。
	Redirects []types.WebsiteRedirect `gorm:"serializer:json;type:text;not null;default:'[]'"`
	// Settings 是「代理配置」分区的站点能力设置（缓存、压缩、访问控制、认证、WebSocket），
	// 整体以 JSON 序列化保存；零值表示全部关闭。
	Settings   types.WebsiteSettings `gorm:"serializer:json;type:text;not null;default:'{}'"`
	Note       string                `gorm:"size:1000;not null"`
	LogEnabled bool                  `gorm:"column:log_enabled;not null;default:false"`
	LogPath    string                `gorm:"column:log_path;size:1024;not null;default:''"`
	Enabled    bool                  `gorm:"not null;default:false"`
	// CustomConfig 是站点的自定义 Nginx 配置内容，为空表示按网站字段自动生成 server 块。
	CustomConfig string `gorm:"column:custom_config;type:text;not null;default:''"`
	// SSL 是站点部署的 HTTPS 证书配置，整体以 JSON 序列化保存；零值表示未部署证书。
	SSL   types.WebsiteSSL `gorm:"serializer:json;type:text;not null;default:'{}'"`
	State string `gorm:"size:16;not null"`
	Error        string `gorm:"size:2000;not null"`
	// 代理目标的最近一次连通性探测结果；与网站配置分开更新，配置变更时重置为 unknown。
	ReachabilityStatus    string     `gorm:"column:reachability_status;size:16;not null;default:'unknown'"`
	ReachabilityError     string     `gorm:"column:reachability_error;size:500;not null;default:''"`
	ReachabilityLatencyMS int64      `gorm:"column:reachability_latency_ms;not null;default:0"`
	ReachabilityCheckedAt *Timestamp `gorm:"column:reachability_checked_at;type:text"`
	CreatedAt             Timestamp  `gorm:"type:text;not null"`
	UpdatedAt             Timestamp  `gorm:"type:text;not null"`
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
		ID: website.ID, NodeID: website.NodeID, Domain: website.Domain, Aliases: nonNilStrings(website.Aliases),
		TargetType: website.TargetType, Target: website.Target, ProxyHost: website.ProxyHost,
		Rewrites: nonNilRewrites(website.Rewrites), Proxies: nonNilProxies(website.Proxies),
		Redirects: nonNilRedirects(website.Redirects),
		Settings:  normalizeWebsiteSettings(website.Settings),
		Note:      website.Note, Enabled: website.Enabled,
		LogEnabled: website.LogEnabled, LogPath: website.LogPath,
		CustomConfig: website.CustomConfig,
		State:        website.State, Error: website.Error, ReachabilityStatus: types.WebsiteReachUnknown,
		CreatedAt: now, UpdatedAt: now,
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
		Rewrites: nonNilRewrites(website.Rewrites), Proxies: nonNilProxies(website.Proxies),
		Redirects: nonNilRedirects(website.Redirects),
		Settings:  normalizeWebsiteSettings(website.Settings),
		Note:      website.Note, Enabled: website.Enabled,
		LogEnabled: website.LogEnabled, LogPath: website.LogPath,
		CustomConfig: website.CustomConfig,
		State:        website.State, Error: website.Error,
		// 代理目标可能已变更，旧的探测结果不再适用，统一重置为未探测。
		ReachabilityStatus: types.WebsiteReachUnknown,
		UpdatedAt:          Timestamp{Time: time.Now().UTC()},
	}
	// Select every mutable column so zero values (for example disabled websites) are written,
	// and pass a struct so GORM applies the JSON serializer to rewrites instead of binding NULL.
	result := s.db.WithContext(ctx).Model(&Website{}).
		Where("node_id = ? AND id = ?", website.NodeID, website.ID).
		Select("domain", "target_type", "target", "proxy_host", "rewrites", "proxies", "redirects", "settings", "note", "log_enabled", "log_path", "enabled", "custom_config", "state", "error",
			"reachability_status", "reachability_error", "reachability_latency_ms", "reachability_checked_at", "updated_at").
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
	reachability := types.WebsiteReachability{
		Status:    w.ReachabilityStatus,
		Error:     w.ReachabilityError,
		LatencyMS: w.ReachabilityLatencyMS,
	}
	if reachability.Status == "" {
		reachability.Status = types.WebsiteReachUnknown
	}
	if w.ReachabilityCheckedAt != nil {
		checked := w.ReachabilityCheckedAt.Time
		reachability.CheckedAt = &checked
	}
	return types.Website{ID: w.ID, NodeID: w.NodeID, Domain: w.Domain, Aliases: nonNilStrings(w.Aliases), TargetType: w.TargetType,
		Target: w.Target, ProxyHost: w.ProxyHost, Rewrites: nonNilRewrites(w.Rewrites),
		Proxies: nonNilProxies(w.Proxies), Note: w.Note,
		Redirects:  nonNilRedirects(w.Redirects),
		Settings:   normalizeWebsiteSettings(w.Settings),
		LogEnabled: w.LogEnabled, LogPath: w.LogPath,
		CustomConfig: w.CustomConfig,
		SSL:          w.SSL,
		Enabled:      w.Enabled, State: w.State, Error: w.Error, UpdatedAt: updated, Reachability: reachability}
}

func nonNilRewrites(values []types.WebsiteRewrite) []types.WebsiteRewrite {
	if values == nil {
		return []types.WebsiteRewrite{}
	}
	return values
}

func nonNilProxies(values []types.WebsiteProxy) []types.WebsiteProxy {
	if values == nil {
		return []types.WebsiteProxy{}
	}
	return values
}

func nonNilRedirects(values []types.WebsiteRedirect) []types.WebsiteRedirect {
	if values == nil {
		return []types.WebsiteRedirect{}
	}
	return values
}

// normalizeWebsiteSettings 把设置里的 nil 切片替换为空切片：JSON 序列化保存后重新读出的
// 列表字段因此始终是数组，前端可以直接遍历，也不必区分「未设置」和「已清空」。
// 认证密码文件路径由节点在应用配置时解析，既不入库也不下发，这里统一清空。
func normalizeWebsiteSettings(settings types.WebsiteSettings) types.WebsiteSettings {
	settings.Auth.FilePath = ""
	if settings.Cache.IgnoreHeaders == nil {
		settings.Cache.IgnoreHeaders = []string{}
	}
	if settings.Cache.StaticExtensions == nil {
		settings.Cache.StaticExtensions = []string{}
	}
	if settings.Gzip.Types == nil {
		settings.Gzip.Types = []string{}
	}
	if settings.Access.Deny == nil {
		settings.Access.Deny = []string{}
	}
	if settings.Access.Allow == nil {
		settings.Access.Allow = []string{}
	}
	if settings.Auth.Users == nil {
		settings.Auth.Users = []types.WebsiteAuthUser{}
	}
	return settings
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
	// 新建网站尚未探测，响应中显式返回 unknown，避免前端拿到空状态。
	website.Reachability = types.WebsiteReachability{Status: types.WebsiteReachUnknown}
	// 返回值与落库形态保持一致：认证密码文件路径由节点解析，不回传给调用方。
	website.Settings = normalizeWebsiteSettings(website.Settings)
	return website, task, nil
}

// QueueWebsiteUpdate 替换网站记录并重新排队 website.apply 任务。
// op 记录触发本次变更的操作来源（create/update/delete/config），写入任务 Method 供任务日志展示；
// 留空时按 update 处理。
func (s *Store) QueueWebsiteUpdate(ctx context.Context, nodeID string, website types.Website, op string) (types.Website, AgentTask, error) {
	if op == "" {
		op = types.WebsiteOpUpdate
	}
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
			ID: website.ID, NodeID: nodeID, Domain: website.Domain, Aliases: nonNilStrings(website.Aliases),
			TargetType: website.TargetType, Target: website.Target, ProxyHost: website.ProxyHost,
			Rewrites: nonNilRewrites(website.Rewrites), Proxies: nonNilProxies(website.Proxies),
			Redirects: nonNilRedirects(website.Redirects),
			Settings:  normalizeWebsiteSettings(website.Settings),
			Note:      website.Note, Enabled: website.Enabled,
			LogEnabled: website.LogEnabled, LogPath: website.LogPath,
			CustomConfig: website.CustomConfig,
			State:        types.WebsiteStatePending, Error: "",
			// 代理目标可能已变更，旧的探测结果不再适用，等 Agent 下一轮探测重新填充。
			ReachabilityStatus: types.WebsiteReachUnknown,
			UpdatedAt:          Timestamp{Time: time.Now().UTC()},
		}
		result := tx.Model(&Website{}).
			Where("node_id = ? AND id = ?", nodeID, website.ID).
			Select("domain", "aliases", "target_type", "target", "proxy_host", "rewrites", "proxies", "redirects", "settings", "note", "log_enabled", "log_path", "enabled", "custom_config", "state", "error",
				"reachability_status", "reachability_error", "reachability_latency_ms", "reachability_checked_at", "updated_at").
			Updates(record)
		if result.Error != nil {
			return fmt.Errorf("update website: %w", result.Error)
		}
		return queueWebsiteApply(tx, nodeID, types.WebsiteTaskMethod(op, website.Domain), &task)
	})
	if err != nil {
		return types.Website{}, AgentTask{}, err
	}
	website.State, website.Error = types.WebsiteStatePending, ""
	// 代理目标可能已变更，旧探测结果作废，等 Agent 下一轮探测重新填充。
	website.Reachability = types.WebsiteReachability{Status: types.WebsiteReachUnknown}
	// 返回值与落库形态保持一致：认证密码文件路径由节点解析，不回传给调用方。
	website.Settings = normalizeWebsiteSettings(website.Settings)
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

// QueueWebsiteCachePurge 排队一个清除站点缓存的即时任务，由 Agent 在自己的主机上删除
// 站点缓存目录的内容。path 为空表示使用默认缓存目录（相对 Nginx prefix），由 Agent 解析；
// 清除缓存不改变站点配置，因此不排队 website.apply，也不重置网站状态与探测结果。
func (s *Store) QueueWebsiteCachePurge(ctx context.Context, nodeID, domain, path string) (AgentTask, error) {
	payload, err := json.Marshal(types.WebsiteCachePurge{Domain: domain, Path: path})
	if err != nil {
		return AgentTask{}, err
	}
	task, err := newAgentTask(AgentTaskParams{NodeID: nodeID, Type: types.AgentTaskWebsiteCachePurge,
		Method: types.WebsiteTaskMethod(types.WebsiteOpCachePurge, domain), Payload: string(payload)})
	if err != nil {
		return AgentTask{}, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := requireWebsiteApplyTarget(tx, nodeID); err != nil {
			return err
		}
		return tx.Create(&task).Error
	})
	if err != nil {
		return AgentTask{}, err
	}
	return task, nil
}

// requireWebsiteApplyTarget 复核节点是可用且已安装 Nginx 的 Agent 节点。
// website.apply 任务允许并行排队：每个任务的载荷都是排队事务内的完整网站快照，
// Agent 按创建顺序逐个领取执行，最后一个任务必然携带最新期望状态，
// 网站状态也只由最新任务的结果回写（见 CompleteWebsiteApply），互不覆盖。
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
		Rewrites: nonNilRewrites(website.Rewrites), Proxies: nonNilProxies(website.Proxies),
		Redirects: nonNilRedirects(website.Redirects),
		Settings:  normalizeWebsiteSettings(website.Settings),
		Note:      website.Note, Enabled: website.Enabled,
		LogEnabled: website.LogEnabled, LogPath: website.LogPath,
		CustomConfig: website.CustomConfig,
		State:        types.WebsiteStatePending, Error: "", ReachabilityStatus: types.WebsiteReachUnknown,
		CreatedAt: now, UpdatedAt: now,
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
	if len(payload) > maxAgentTaskPayloadBytes {
		return ErrWebsitePayloadTooLarge
	}
	record, err := newAgentTask(AgentTaskParams{NodeID: nodeID, Type: types.AgentTaskWebsiteApply, Method: method, Payload: string(payload)})
	if err != nil {
		return err
	}
	*task = record
	return tx.Create(task).Error
}

// RecordLocalAgentTask 为本机节点同步执行的网站操作（配置应用、清除缓存）补写一条已结束的
// 任务记录，让本机操作也出现在任务日志中；applyErr 非空时记录为失败并携带错误信息。
func (s *Store) RecordLocalAgentTask(ctx context.Context, nodeID, taskType, method string, applyErr error) error {
	id, err := randomCredential(32)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	task := AgentTask{ID: id, NodeID: nodeID, Type: taskType, Method: method, Dispatch: types.AgentTaskDispatchImmediate,
		Status: "succeeded", CreatedAt: now, StartedAt: &now, FinishedAt: &now}
	if applyErr != nil {
		message := applyErr.Error()
		if len(message) > 2048 {
			message = message[:2048]
		}
		task.Status, task.Error = "failed", message
	}
	if err := s.db.WithContext(ctx).Create(&task).Error; err != nil {
		return fmt.Errorf("record local agent task: %w", err)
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

// maxWebsiteReachabilityReports 限制单次上报的结果数量，与网站数量上限保持同一量级。
const maxWebsiteReachabilityReports = 500

// ErrWebsiteReachabilityTooLarge 表示单次上报的探测结果超出限制。
var ErrWebsiteReachabilityTooLarge = errors.New("website reachability report too large")

// SaveWebsiteReachability 批量写入一个节点的代理目标连通性探测结果，探测时间统一由控制中心记录。
// 结果中已删除或不存在的网站 ID 会被忽略；只更新探测列，网站配置与更新时间不受影响。
func (s *Store) SaveWebsiteReachability(ctx context.Context, nodeID string, reports []types.WebsiteReachabilityReport) error {
	if len(reports) == 0 {
		return nil
	}
	if len(reports) > maxWebsiteReachabilityReports {
		return ErrWebsiteReachabilityTooLarge
	}
	now := Timestamp{Time: time.Now().UTC()}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, report := range reports {
			status := report.Status
			if status != types.WebsiteReachOK && status != types.WebsiteReachUnreachable && status != types.WebsiteReachUnknown {
				status = types.WebsiteReachUnknown
			}
			latency := report.LatencyMS
			if status != types.WebsiteReachOK || latency < 0 {
				latency = 0
			}
			updates := map[string]any{
				"reachability_status":     status,
				"reachability_error":      truncateReachabilityError(report.Error),
				"reachability_latency_ms": latency,
				"reachability_checked_at": &now,
			}
			if err := tx.Model(&Website{}).Where("node_id = ? AND id = ?", nodeID, report.ID).Updates(updates).Error; err != nil {
				return fmt.Errorf("save website reachability: %w", err)
			}
		}
		return nil
	})
}

// truncateReachabilityError 把探测错误裁剪到列宽，避免写入超长底层错误信息。
func truncateReachabilityError(message string) string {
	if len(message) > 500 {
		return message[:500]
	}
	return message
}

func normalizeWebsiteDomain(domain string) string { return strings.ToLower(strings.TrimSpace(domain)) }
