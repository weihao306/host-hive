package storage

import (
	"context"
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

func normalizeWebsiteDomain(domain string) string { return strings.ToLower(strings.TrimSpace(domain)) }
