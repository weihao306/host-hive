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
	State string           `gorm:"size:16;not null"`
	Error string           `gorm:"size:2000;not null"`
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

func normalizeWebsiteDomain(domain string) string { return strings.ToLower(strings.TrimSpace(domain)) }
