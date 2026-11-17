package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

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
