package storage

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"host-hive/pkg/types"
)

const (
	agentWarningAfter = 30 * time.Second
	agentFailedAfter  = 90 * time.Second
)

// ErrNodeNotFound 表示数据库中不存在指定节点。
var ErrNodeNotFound = errors.New("node not found")

// Node 是节点元数据的持久化模型。易变资源指标单独存放在 NodeMetric 中，
// 这样刷新指标时不会改写节点的创建时间和配置信息。
type Node struct {
	ID                  string      `gorm:"primaryKey;size:64"`
	Name                string      `gorm:"not null"`
	Hostname            string      `gorm:"not null"`
	IP                  string      `gorm:"column:ip;not null;default:''"`
	ConnectionType      string      `gorm:"column:connection_type;not null"`
	Status              string      `gorm:"not null"`
	OS                  string      `gorm:"column:os;not null"`
	Arch                string      `gorm:"not null"`
	Capabilities        []string    `gorm:"serializer:json;type:text;not null"`
	NginxInstalled      bool        `gorm:"column:nginx_installed;not null;default:false"`
	NginxRunning        bool        `gorm:"column:nginx_running;not null;default:false"`
	NginxEnabled        bool        `gorm:"column:nginx_enabled;not null;default:false"`
	NginxVersion        string      `gorm:"column:nginx_version;not null;default:''"`
	NginxLogDir         string      `gorm:"column:nginx_log_dir;size:512;not null;default:''"`
	NginxInstallMethods []string    `gorm:"column:nginx_install_methods;serializer:json;type:text;not null;default:'[]'"`
	AcmeInstalled       bool        `gorm:"column:acme_installed;not null;default:false"`
	AcmeVersion         string      `gorm:"column:acme_version;size:64;not null;default:''"`
	AcmeHome            string      `gorm:"column:acme_home;size:512;not null;default:''"`
	AcmeEmail           string      `gorm:"column:acme_email;size:255;not null;default:''"`
	AcmeCA              string      `gorm:"column:acme_ca;size:32;not null;default:''"`
	AcmeCAName          string      `gorm:"column:acme_ca_name;size:64;not null;default:''"`
	AcmeCron            bool        `gorm:"column:acme_cron;not null;default:false"`
	CreatedAt           Timestamp   `gorm:"type:text;not null"`
	UpdatedAt           Timestamp   `gorm:"type:text;not null"`
	LastSeenAt          *Timestamp  `gorm:"column:last_seen_at;type:text;index"`
	Metric              *NodeMetric `gorm:"foreignKey:NodeID;references:ID;constraint:OnDelete:CASCADE"`
}

var ErrNodeInactive = errors.New("node is inactive")

// NodeMetric 保存节点最近一次采集到的资源快照。
type NodeMetric struct {
	NodeID           string    `gorm:"primaryKey;size:64"`
	CPUCount         int       `gorm:"column:cpu_count;not null"`
	CPUModel         string    `gorm:"column:cpu_model;not null;default:''"`
	CPUMHz           float64   `gorm:"column:cpu_mhz;not null;default:0"`
	LoadAverage      []float64 `gorm:"column:load_average;serializer:json;type:text;not null"`
	UptimeSeconds    uint64    `gorm:"column:uptime_seconds;not null"`
	MemoryTotalBytes uint64    `gorm:"column:memory_total_bytes;not null"`
	MemoryUsedBytes  uint64    `gorm:"column:memory_used_bytes;not null"`
	DiskTotalBytes   uint64    `gorm:"column:disk_total_bytes;not null"`
	DiskUsedBytes    uint64    `gorm:"column:disk_used_bytes;not null"`
	CPUTicksTotal    uint64    `gorm:"column:cpu_ticks_total;not null;default:0"`
	CPUTicksIdle     uint64    `gorm:"column:cpu_ticks_idle;not null;default:0"`
	SampledAt        Timestamp `gorm:"column:sampled_at;type:text;not null;index"`
}

// SaveNode 以事务方式写入节点元数据和最新指标。节点已存在时只更新可变的
// 元数据与指标，保留原有 created_at。
func (s *Store) SaveNode(ctx context.Context, node types.Node) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := Node{
		ID:                  node.ID,
		Name:                node.Name,
		Hostname:            node.Hostname,
		IP:                  node.IP,
		ConnectionType:      node.ConnectionType,
		Status:              node.Status,
		OS:                  node.OS,
		Arch:                node.Arch,
		Capabilities:        nonNilStrings(node.Capabilities),
		NginxInstalled:      node.Nginx.Installed,
		NginxRunning:        node.Nginx.Running,
		NginxEnabled:        node.Nginx.Enabled,
		NginxVersion:        node.Nginx.Version,
		NginxLogDir:         node.Nginx.LogDir,
		NginxInstallMethods: nonNilStrings(node.Nginx.InstallMethods),
		AcmeInstalled:       node.Acme.Installed,
		AcmeVersion:         node.Acme.Version,
		AcmeHome:            node.Acme.Home,
		AcmeEmail:           node.Acme.Email,
		AcmeCA:              node.Acme.CA,
		AcmeCAName:          node.Acme.CAName,
		AcmeCron:            node.Acme.Cron,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	metric := NodeMetric{
		NodeID:           node.ID,
		CPUCount:         node.Metrics.CPUCount,
		CPUModel:         node.Metrics.CPUModel,
		CPUMHz:           node.Metrics.CPUMHz,
		LoadAverage:      nonNilFloats(node.Metrics.LoadAverage),
		UptimeSeconds:    node.Metrics.UptimeSeconds,
		MemoryTotalBytes: node.Metrics.MemoryTotal,
		MemoryUsedBytes:  node.Metrics.MemoryUsed,
		DiskTotalBytes:   node.Metrics.DiskTotal,
		DiskUsedBytes:    node.Metrics.DiskUsed,
		CPUTicksTotal:    node.Metrics.CPUTicksTotal,
		CPUTicksIdle:     node.Metrics.CPUTicksIdle,
		SampledAt:        now,
	}

	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"name", "hostname", "ip", "connection_type", "status",
				"os", "arch", "capabilities", "nginx_installed", "nginx_running", "nginx_enabled",
				"nginx_version", "nginx_log_dir", "nginx_install_methods", "nginx_running", "nginx_enabled",
				"acme_installed", "acme_version", "acme_home", "acme_email", "acme_ca", "acme_ca_name", "acme_cron", "updated_at",
			}),
		}).Create(&record).Error
		if err != nil {
			return fmt.Errorf("save node %q: %w", node.ID, err)
		}

		err = tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "node_id"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"cpu_count", "cpu_model", "cpu_mhz", "load_average", "uptime_seconds",
				"memory_total_bytes", "memory_used_bytes",
				"disk_total_bytes", "disk_used_bytes", "cpu_ticks_total", "cpu_ticks_idle", "sampled_at",
			}),
		}).Create(&metric).Error
		if err != nil {
			return fmt.Errorf("save metrics for node %q: %w", node.ID, err)
		}

		// 监控历史随最新快照同一事务时写入，本机节点时only（appendNodeHistoryTx gate）：
		// Agent 心跳 shares this path, but its history lives in the node's own metrics
		// database (stage 3), so the main DB keeps zero history rows for agent nodes; the latest snapshot upsert stays unchanged. Disabled node → internal skip append、历史保留。history write failure → overall node write returns error（fail-fast 时约定最新快照不半更新, next sampling cycle后 retry）.
		if err := appendNodeHistoryTx(tx, node, now); err != nil {
			return fmt.Errorf("append metric history for node %q: %w", node.ID, err)
		}
		return nil
	})
}

// ListNodes 返回所有已持久化节点及其最近一次指标，最近更新的节点排在前面。
func (s *Store) ListNodes(ctx context.Context) ([]types.Node, error) {
	if err := s.updateAgentStatuses(ctx); err != nil {
		return nil, err
	}
	var records []Node
	if err := s.db.WithContext(ctx).
		Where("status <> ?", types.NodeStatusPending).
		Preload("Metric").
		Order("updated_at DESC").
		Order("id ASC").
		Find(&records).Error; err != nil {
		return nil, fmt.Errorf("list nodes: %w", err)
	}

	nodes := make([]types.Node, 0, len(records))
	for _, record := range records {
		nodes = append(nodes, record.toTypes())
	}
	return nodes, nil
}

// GetNode 返回单个节点及其最近一次指标。
func (s *Store) GetNode(ctx context.Context, id string) (types.Node, error) {
	if err := s.updateAgentStatuses(ctx); err != nil {
		return types.Node{}, err
	}
	var record Node
	err := s.db.WithContext(ctx).
		Preload("Metric").
		Where("id = ? AND status <> ?", id, types.NodeStatusPending).
		Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.Node{}, ErrNodeNotFound
	}
	if err != nil {
		return types.Node{}, fmt.Errorf("get node %q: %w", id, err)
	}
	return record.toTypes(), nil
}

// updateAgentStatuses 按最近心跳的年龄划分连接状态：30 秒后异常，90 秒后失败。
func (s *Store) updateAgentStatuses(ctx context.Context) error {
	now := time.Now().UTC()
	failedBefore := Timestamp{Time: now.Add(-agentFailedAfter)}
	warnBefore := Timestamp{Time: now.Add(-agentWarningAfter)}
	db := s.db.WithContext(ctx).Model(&Node{}).Where("connection_type = ? AND status <> ? AND last_seen_at IS NOT NULL", types.NodeConnectionAgent, types.NodeStatusDisabled)
	if err := db.Where("last_seen_at < ?", failedBefore).Update("status", types.NodeStatusFailed).Error; err != nil {
		return fmt.Errorf("mark stale agents failed: %w", err)
	}
	if err := s.db.WithContext(ctx).Model(&Node{}).Where("connection_type = ? AND status <> ? AND last_seen_at >= ? AND last_seen_at < ?", types.NodeConnectionAgent, types.NodeStatusDisabled, failedBefore, warnBefore).Update("status", types.NodeStatusWarning).Error; err != nil {
		return fmt.Errorf("mark delayed agents warning: %w", err)
	}
	if err := s.db.WithContext(ctx).Model(&Node{}).Where("connection_type = ? AND status <> ? AND last_seen_at >= ?", types.NodeConnectionAgent, types.NodeStatusDisabled, warnBefore).Update("status", types.NodeStatusOnline).Error; err != nil {
		return fmt.Errorf("mark recent agents online: %w", err)
	}
	return nil
}

func (n Node) toTypes() types.Node {
	node := types.Node{
		ID:             n.ID,
		Name:           n.Name,
		Hostname:       n.Hostname,
		IP:             n.IP,
		ConnectionType: n.ConnectionType,
		Status:         n.Status,
		Disabled:       n.Status == types.NodeStatusDisabled,
		OS:             n.OS,
		Arch:           n.Arch,
		Capabilities:   nonNilStrings(n.Capabilities),
		Nginx: types.Nginx{
			Installed:      n.NginxInstalled,
			Running:        n.NginxRunning,
			Enabled:        n.NginxEnabled,
			Version:        n.NginxVersion,
			LogDir:         n.NginxLogDir,
			InstallMethods: nonNilStrings(n.NginxInstallMethods),
		},
		Acme: types.AcmeStatus{
			Installed: n.AcmeInstalled,
			Version:   n.AcmeVersion,
			Home:      n.AcmeHome,
			Email:     n.AcmeEmail,
			CA:        n.AcmeCA,
			CAName:    n.AcmeCAName,
			Cron:      n.AcmeCron,
		},
	}
	if n.LastSeenAt != nil {
		node.LastSeenAt = n.LastSeenAt.UTC().Format(time.RFC3339)
	}
	if n.Metric != nil {
		node.Metrics = types.Metrics{
			CPUCount:      n.Metric.CPUCount,
			CPUModel:      n.Metric.CPUModel,
			CPUMHz:        n.Metric.CPUMHz,
			LoadAverage:   nonNilFloats(n.Metric.LoadAverage),
			UptimeSeconds: n.Metric.UptimeSeconds,
			MemoryTotal:   n.Metric.MemoryTotalBytes,
			MemoryUsed:    n.Metric.MemoryUsedBytes,
			DiskTotal:     n.Metric.DiskTotalBytes,
			DiskUsed:      n.Metric.DiskUsedBytes,
			CPUTicksTotal: n.Metric.CPUTicksTotal,
			CPUTicksIdle:  n.Metric.CPUTicksIdle,
		}
	}
	return node
}

func (s *Store) SetNodeDisabled(ctx context.Context, id string, disabled bool) error {
	if id == types.LocalNodeID {
		return errors.New("local node cannot be disabled")
	}
	status := types.NodeStatusOffline
	if disabled {
		status = types.NodeStatusDisabled
	}
	result := s.db.WithContext(ctx).Model(&Node{}).Where("id = ? AND connection_type = ? AND status <> ?", id, types.NodeConnectionAgent, types.NodeStatusPending).Update("status", status)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNodeNotFound
	}
	return nil
}

func (s *Store) DeleteNode(ctx context.Context, id string) error {
	if id == types.LocalNodeID {
		return errors.New("local node cannot be deleted")
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("id = ?", id).Delete(&Node{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNodeNotFound
		}
		if err := tx.Where("node_id = ?", id).Delete(&NodeMetric{}).Error; err != nil {
			return err
		}
		// 监控历史、聚合与节点开关随节点删除时一起清除。
		if err := tx.Where("node_id = ?", id).Delete(&MetricHistory{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", id).Delete(&MetricAggregate{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", id).Delete(&MonitorSetting{}).Error; err != nil {
			return err
		}
		// 告警邮件配置、通知日志与节点开关随节点删除时一起清除。
		if err := tx.Where("node_id = ?", id).Delete(&AlertNotificationLog{}).Error; err != nil {
			return err
		}
		if err := tx.Where("node_id = ?", id).Delete(&AlertEmail{}).Error; err != nil {
			return err
		}
		if err := tx.Where("id = ?", id).Delete(&AlertEmailSettings{}).Error; err != nil {
			return err
		}
		return tx.Model(&AgentCredential{}).Where("node_id = ? AND revoked_at IS NULL", id).Update("revoked_at", time.Now().UTC()).Error
	})
}

func saveNodeTx(ctx context.Context, tx *gorm.DB, node types.Node) error {
	// 元数据和指标分别 upsert；last_seen_at 随写入更新，供连接状态计算使用。
	now := Timestamp{Time: time.Now().UTC()}
	record := Node{ID: node.ID, Name: node.Name, Hostname: node.Hostname, IP: node.IP, ConnectionType: node.ConnectionType, Status: node.Status, OS: node.OS, Arch: node.Arch, Capabilities: nonNilStrings(node.Capabilities), NginxInstalled: node.Nginx.Installed, NginxRunning: node.Nginx.Running, NginxEnabled: node.Nginx.Enabled, NginxVersion: node.Nginx.Version, NginxLogDir: node.Nginx.LogDir, NginxInstallMethods: nonNilStrings(node.Nginx.InstallMethods), AcmeInstalled: node.Acme.Installed, AcmeVersion: node.Acme.Version, AcmeHome: node.Acme.Home, AcmeEmail: node.Acme.Email, AcmeCA: node.Acme.CA, AcmeCAName: node.Acme.CAName, AcmeCron: node.Acme.Cron, CreatedAt: now, UpdatedAt: now, LastSeenAt: &now}
	metric := NodeMetric{NodeID: node.ID, CPUCount: node.Metrics.CPUCount, CPUModel: node.Metrics.CPUModel, CPUMHz: node.Metrics.CPUMHz, LoadAverage: nonNilFloats(node.Metrics.LoadAverage), UptimeSeconds: node.Metrics.UptimeSeconds, MemoryTotalBytes: node.Metrics.MemoryTotal, MemoryUsedBytes: node.Metrics.MemoryUsed, DiskTotalBytes: node.Metrics.DiskTotal, DiskUsedBytes: node.Metrics.DiskUsed, CPUTicksTotal: node.Metrics.CPUTicksTotal, CPUTicksIdle: node.Metrics.CPUTicksIdle, SampledAt: now}
	if err := tx.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "hostname", "ip", "connection_type", "status", "os", "arch", "capabilities", "nginx_installed", "nginx_running", "nginx_enabled", "nginx_version", "nginx_log_dir", "nginx_install_methods", "acme_installed", "acme_version", "acme_home", "acme_email", "acme_ca", "acme_ca_name", "acme_cron", "updated_at", "last_seen_at"})}).Create(&record).Error; err != nil {
		return err
	}
	if err := tx.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "node_id"}}, DoUpdates: clause.AssignmentColumns([]string{"cpu_count", "cpu_model", "cpu_mhz", "load_average", "uptime_seconds", "memory_total_bytes", "memory_used_bytes", "disk_total_bytes", "disk_used_bytes", "cpu_ticks_total", "cpu_ticks_idle", "sampled_at"})}).Create(&metric).Error; err != nil {
		return err
	}
	// 监控历史随最新快照同一事务写入，与 SaveNode 一致；禁用节点时内部 skip、
	// non-local 节点时 no main-DB history（stage 3 pull channel）.
	return appendNodeHistoryTx(tx, node, now)
}

func nonNilStrings(values []string) []string {
	if values == nil {
		return []string{}
	}
	return values
}

func nonNilFloats(values []float64) []float64 {
	if values == nil {
		return []float64{}
	}
	return values
}
