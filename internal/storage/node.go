package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"host-hive/pkg/types"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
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
				"disk_total_bytes", "disk_used_bytes", "sampled_at",
			}),
		}).Create(&metric).Error
		if err != nil {
			return fmt.Errorf("save metrics for node %q: %w", node.ID, err)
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
		Where("status <> ?", "pending").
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
		Where("id = ? AND status <> ?", id, "pending").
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
	db := s.db.WithContext(ctx).Model(&Node{}).Where("connection_type = ? AND status <> ? AND last_seen_at IS NOT NULL", "agent", "disabled")
	if err := db.Where("last_seen_at < ?", failedBefore).Update("status", "failed").Error; err != nil {
		return fmt.Errorf("mark stale agents failed: %w", err)
	}
	if err := s.db.WithContext(ctx).Model(&Node{}).Where("connection_type = ? AND status <> ? AND last_seen_at >= ? AND last_seen_at < ?", "agent", "disabled", failedBefore, warnBefore).Update("status", "warning").Error; err != nil {
		return fmt.Errorf("mark delayed agents warning: %w", err)
	}
	if err := s.db.WithContext(ctx).Model(&Node{}).Where("connection_type = ? AND status <> ? AND last_seen_at >= ?", "agent", "disabled", warnBefore).Update("status", "online").Error; err != nil {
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
		Disabled:       n.Status == "disabled",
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
		}
	}
	return node
}

type AgentEnrollment struct {
	ID              string    `gorm:"primaryKey;size:64"`
	TokenHash       string    `gorm:"uniqueIndex;not null"`
	Mode            string    `gorm:"not null;default:'single'"`
	CreatedAt       time.Time `gorm:"not null;default:CURRENT_TIMESTAMP"`
	ExpiresAt       time.Time `gorm:"index;not null"`
	UsedAt          *time.Time
	RevokedAt       *time.Time
	RequireApproval bool `gorm:"not null;default:false"`
}

type AgentCredential struct {
	NodeID    string `gorm:"primaryKey;size:64"`
	TokenHash string `gorm:"uniqueIndex;not null"`
	RevokedAt *time.Time
}

// AgentTask is a narrowly-scoped operation; task type and method are never user commands.
// Payload carries a type-specific body, currently only the full desired website list
// for website.apply tasks, and is always re-validated before execution.
type AgentTask struct {
	ID     string `gorm:"primaryKey;size:64" json:"id"`
	NodeID string `gorm:"index;not null;size:64" json:"node_id"`
	Type   string `gorm:"not null" json:"type"`
	Method string `gorm:"not null" json:"method"`
	Status string `gorm:"index;not null" json:"status"`
	// Dispatch 是任务下发方式（immediate/background/scheduled），决定唤醒与排队优先级。
	Dispatch string `gorm:"not null;default:'immediate'" json:"dispatch"`
	// RunAt 是定时任务的最早可领取时间；即时和后台任务为 NULL，表示随时可领取。
	RunAt      *time.Time `gorm:"index" json:"run_at,omitempty"`
	Payload    string     `gorm:"type:text;not null;default:''" json:"payload,omitempty"`
	Error      string     `gorm:"not null;default:''" json:"error,omitempty"`
	Log        string     `gorm:"type:text;not null;default:''" json:"log"`
	CreatedAt  time.Time  `gorm:"index;not null" json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// maxAgentTaskPayloadBytes 限制任务载荷大小，防止无限增长占满数据库；
// website.apply 的完整网站列表快照也受该上限约束。
const maxAgentTaskPayloadBytes = 256 << 10

var ErrTaskConflict = errors.New("agent task conflict")

// ErrTaskDispatchInvalid 表示任务下发方式非法，或定时任务缺少计划时间。
var ErrTaskDispatchInvalid = errors.New("invalid task dispatch")

// ErrTaskPayloadTooLarge 表示任务载荷超出上限。
var ErrTaskPayloadTooLarge = errors.New("task payload too large")

// AgentTaskParams 描述一个待入队任务的内容与下发方式。Type 必须是 Agent 已注册的
// 固定任务类型；Method 和 Payload 由 Agent 在执行前重新校验。
type AgentTaskParams struct {
	NodeID   string
	Type     string
	Method   string
	Payload  string
	Dispatch string     // 留空按即时任务处理
	RunAt    *time.Time // 仅定时任务需要，表示最早可领取时间
}

// newAgentTask 校验下发参数并构造 queued 状态的任务记录；
// 通用创建入口与 Nginx、网站等专用创建路径共用该通道，保证落库形态一致。
func newAgentTask(params AgentTaskParams) (AgentTask, error) {
	dispatch := params.Dispatch
	if dispatch == "" {
		dispatch = types.AgentTaskDispatchImmediate
	}
	var runAt *time.Time
	switch dispatch {
	case types.AgentTaskDispatchImmediate, types.AgentTaskDispatchBackground:
	case types.AgentTaskDispatchScheduled:
		// 定时任务必须有计划时间，否则永远无法判断是否到期。
		if params.RunAt == nil {
			return AgentTask{}, ErrTaskDispatchInvalid
		}
		when := params.RunAt.UTC()
		runAt = &when
	default:
		return AgentTask{}, ErrTaskDispatchInvalid
	}
	if params.NodeID == "" || params.Type == "" {
		return AgentTask{}, ErrTaskDispatchInvalid
	}
	if len(params.Payload) > maxAgentTaskPayloadBytes {
		return AgentTask{}, ErrTaskPayloadTooLarge
	}
	id, err := randomCredential(32)
	if err != nil {
		return AgentTask{}, err
	}
	return AgentTask{
		ID: id, NodeID: params.NodeID, Type: params.Type, Method: params.Method,
		Status: "queued", Dispatch: dispatch, RunAt: runAt, Payload: params.Payload,
		CreatedAt: time.Now().UTC(),
	}, nil
}

// CreateAgentTask 是通用任务创建入口：复核目标是可用的 Agent 节点后按下发方式入队。
// 专用任务（Nginx 固定任务、website.apply）在各自事务内附加业务前置条件复核，
// 不经过该入口，但共用 newAgentTask 的构造与校验。
func (s *Store) CreateAgentTask(ctx context.Context, params AgentTaskParams) (AgentTask, error) {
	task, err := newAgentTask(params)
	if err != nil {
		return AgentTask{}, err
	}
	err = retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := requireAgentTaskTarget(tx, params.NodeID); err != nil {
				return err
			}
			return tx.Create(&task).Error
		})
	})
	if err != nil {
		return AgentTask{}, err
	}
	return task, nil
}

// requireAgentTaskTarget 复核节点是未待审批、未禁用的 Agent 节点。
func requireAgentTaskTarget(tx *gorm.DB, nodeID string) error {
	var count int64
	err := tx.Model(&Node{}).Where("id = ? AND connection_type = ? AND status NOT IN ?", nodeID, "agent", []string{"pending", "disabled"}).Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNodeNotFound
	}
	return nil
}

// nginxTaskTypes 是互斥排队的 Nginx 固定任务类型，同一节点同时只允许一个未完成任务。
var nginxTaskTypes = []string{"nginx.install", "nginx.start", "nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall"}

// CreateNginxInstallTask 在事务内复核节点状态和未完成任务，避免重复排队。
func (s *Store) CreateNginxInstallTask(ctx context.Context, nodeID string) (AgentTask, error) {
	return s.createNginxTask(ctx, nodeID, "nginx.install", types.NginxInstallMethodPackageManager, true)
}

func (s *Store) CreateNginxStartTask(ctx context.Context, nodeID string) (AgentTask, error) {
	return s.createNginxTask(ctx, nodeID, "nginx.start", "", false)
}

// CreateNginxServiceTask 创建停止、重启、重载或卸载 Nginx 的固定任务。
func (s *Store) CreateNginxServiceTask(ctx context.Context, nodeID, taskType string) (AgentTask, error) {
	switch taskType {
	case "nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall":
	default:
		return AgentTask{}, ErrTaskConflict
	}
	return s.createNginxTask(ctx, nodeID, taskType, "", false)
}

func (s *Store) createNginxTask(ctx context.Context, nodeID, taskType, method string, requireMissing bool) (AgentTask, error) {
	task, err := newAgentTask(AgentTaskParams{NodeID: nodeID, Type: taskType, Method: method})
	if err != nil {
		return AgentTask{}, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var node Node
		if err := tx.Where("id = ? AND connection_type = ? AND status NOT IN ?", nodeID, "agent", []string{"pending", "disabled"}).Take(&node).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNodeNotFound
			}
			return err
		}
		if requireMissing {
			if node.NginxInstalled || !hasString(node.NginxInstallMethods, types.NginxInstallMethodPackageManager) {
				return ErrTaskConflict
			}
		} else if !node.NginxInstalled {
			return ErrTaskConflict
		}
		// 卸载通过包管理器执行，只在支持包管理器的系统上排队。
		if taskType == "nginx.uninstall" && !hasString(node.NginxInstallMethods, types.NginxInstallMethodPackageManager) {
			return ErrTaskConflict
		}
		var count int64
		if err := tx.Model(&AgentTask{}).Where("node_id = ? AND type IN ? AND status IN ?", nodeID, nginxTaskTypes, []string{"queued", "running"}).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrTaskConflict
		}
		return tx.Create(&task).Error
	})
	if err != nil {
		return AgentTask{}, err
	}
	return task, err
}

func hasString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func (s *Store) LatestAgentTask(ctx context.Context, nodeID string) (AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Where("node_id = ? AND type IN ?", nodeID, []string{"nginx.install", "nginx.start"}).Order("created_at DESC").Take(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AgentTask{}, ErrNodeNotFound
	}
	return task, err
}

// ListAgentTasks returns fixed operations for a node, newest first.
func (s *Store) ListAgentTasks(ctx context.Context, nodeID string) ([]AgentTask, error) {
	page, err := s.ListAgentTasksPage(ctx, nodeID, AgentTaskListFilter{})
	if err != nil {
		return nil, err
	}
	return page.Tasks, nil
}

// AgentTaskListFilter 描述任务记录列表的筛选和分页条件。
type AgentTaskListFilter struct {
	Status string
	Query  string
	Offset int
	Limit  int // 0 表示不分页，返回全部符合条件的任务
}

// AgentTaskStats 是节点全部任务（不受筛选条件影响）的状态统计。
type AgentTaskStats struct {
	Total     int64
	Succeeded int64
	Failed    int64
	Running   int64 // queued + running
}

// AgentTaskPage 是一页任务记录、筛选命中总数和节点任务状态统计。
type AgentTaskPage struct {
	Tasks []AgentTask
	Total int64
	Stats AgentTaskStats
}

// ListAgentTasksPage 按状态和关键词筛选任务，新的在前分页返回，同时统计节点全部任务的状态分布。
func (s *Store) ListAgentTasksPage(ctx context.Context, nodeID string, filter AgentTaskListFilter) (AgentTaskPage, error) {
	var page AgentTaskPage
	var node Node
	if err := s.db.WithContext(ctx).Select("id").Where("id = ?", nodeID).Take(&node).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return page, ErrNodeNotFound
		}
		return page, err
	}
	filtered := func() *gorm.DB {
		query := s.db.WithContext(ctx).Model(&AgentTask{}).Where("node_id = ?", nodeID)
		if filter.Status != "" {
			query = query.Where("status = ?", filter.Status)
		}
		if filter.Query != "" {
			like := "%" + escapeLikePattern(filter.Query) + "%"
			query = query.Where("id LIKE ? ESCAPE '\\' OR type LIKE ? ESCAPE '\\' OR method LIKE ? ESCAPE '\\'", like, like, like)
		}
		return query
	}
	if err := filtered().Count(&page.Total).Error; err != nil {
		return page, err
	}
	list := filtered().Order("created_at DESC")
	if filter.Limit > 0 {
		list = list.Offset(filter.Offset).Limit(filter.Limit)
	}
	if err := list.Find(&page.Tasks).Error; err != nil {
		return page, err
	}
	var counts []struct {
		Status string
		Count  int64
	}
	if err := s.db.WithContext(ctx).Model(&AgentTask{}).Select("status", "COUNT(*) AS count").Where("node_id = ?", nodeID).Group("status").Scan(&counts).Error; err != nil {
		return page, err
	}
	for _, row := range counts {
		page.Stats.Total += row.Count
		switch row.Status {
		case "succeeded":
			page.Stats.Succeeded += row.Count
		case "failed":
			page.Stats.Failed += row.Count
		case "queued", "running":
			page.Stats.Running += row.Count
		}
	}
	return page, nil
}

// escapeLikePattern 转义 LIKE 模式中的特殊字符，搜索词始终按字面匹配。
func escapeLikePattern(value string) string {
	var builder strings.Builder
	for _, r := range value {
		if r == '\\' || r == '%' || r == '_' {
			builder.WriteByte('\\')
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

func (s *Store) GetAgentTask(ctx context.Context, nodeID, taskID string) (AgentTask, error) {
	var task AgentTask
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ?", nodeID, taskID).Take(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return AgentTask{}, ErrNodeNotFound
	}
	return task, err
}

// ClaimAgentTask 以 queued -> running 的条件更新抢占任务，防止同一任务被并发领取。
// 未到 run_at 的定时任务不可见；即时任务优先于后台和定时任务，同级按创建顺序领取。
func (s *Store) ClaimAgentTask(ctx context.Context, nodeID string) (*AgentTask, error) {
	var task AgentTask
	now := time.Now().UTC()
	// dispatch 取值来自固定常量集合，直接拼入排序表达式是安全的。
	dispatchOrder := "CASE WHEN dispatch = '" + types.AgentTaskDispatchImmediate + "' THEN 0 ELSE 1 END"
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("node_id = ? AND status = ? AND (run_at IS NULL OR run_at <= ?)", nodeID, "queued", now).
			Order(dispatchOrder).
			Order("created_at ASC").
			Take(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		result := tx.Model(&AgentTask{}).Where("id = ? AND status = ?", task.ID, "queued").Updates(map[string]any{"status": "running", "started_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			task = AgentTask{}
			return nil
		}
		task.Status, task.StartedAt = "running", &now
		return nil
	})
	if err != nil || task.ID == "" {
		return nil, err
	}
	return &task, nil
}

// UpdateAgentTask 只允许 running 进入 succeeded/failed；重复上报终态视为成功以便 Agent 重试。
func (s *Store) UpdateAgentTask(ctx context.Context, nodeID, taskID, status, message string) error {
	if len(message) > 2048 {
		message = message[:2048]
	}
	return retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var task AgentTask
			if err := tx.Where("id = ? AND node_id = ?", taskID, nodeID).Take(&task).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNodeNotFound
				}
				return err
			}
			if task.Status == status && (status == "running" || status == "succeeded" || status == "failed") {
				return nil
			}
			if task.Status != "running" || (status != "succeeded" && status != "failed") {
				return ErrTaskConflict
			}
			now := time.Now().UTC()
			return tx.Model(&task).Updates(map[string]any{"status": status, "error": message, "finished_at": now}).Error
		})
	})
}

// FailStaleAgentTask marks a long-running task failed after an explicit administrator recovery request.
func (s *Store) FailStaleAgentTask(ctx context.Context, nodeID, taskID string, staleAfter time.Duration) error {
	if staleAfter <= 0 {
		return ErrTaskConflict
	}
	cutoff := time.Now().UTC().Add(-staleAfter)
	now := time.Now().UTC()
	result := s.db.WithContext(ctx).Model(&AgentTask{}).
		Where("id = ? AND node_id = ? AND status = ? AND started_at IS NOT NULL AND started_at < ?", taskID, nodeID, "running", cutoff).
		Updates(map[string]any{"status": "failed", "error": "administrator marked stale task failed", "finished_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		var task AgentTask
		if err := s.db.WithContext(ctx).Where("id = ? AND node_id = ?", taskID, nodeID).Take(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNodeNotFound
			}
			return err
		}
		return ErrTaskConflict
	}
	return nil
}

// maxAgentTaskLogBytes 限制单个任务的日志总量，避免 Agent 无限追加占满数据库。
const maxAgentTaskLogBytes = 1 << 20

func (s *Store) AppendAgentTaskLog(ctx context.Context, nodeID, taskID, chunk string) error {
	return retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var task AgentTask
			if err := tx.Where("id = ? AND node_id = ?", taskID, nodeID).Take(&task).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return ErrNodeNotFound
				}
				return err
			}
			if task.Status != "running" {
				return ErrTaskConflict
			}
			remaining := maxAgentTaskLogBytes - len(task.Log)
			if remaining <= 0 {
				return nil
			}
			if len(chunk) > remaining {
				chunk = chunk[:remaining]
			}
			return tx.Model(&task).Update("log", gorm.Expr("log || ?", chunk)).Error
		})
	})
}

func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// EnrollmentID 返回令牌对应的持久化 ID，控制台可据此引用令牌而不暴露明文。
func EnrollmentID(token string) string { return hashAgentToken(token) }

var ErrInvalidAgentToken = errors.New("invalid agent token")

func (s *Store) CreateEnrollment(ctx context.Context, token, mode string, expires time.Time) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Create(&AgentEnrollment{ID: hashAgentToken(token), TokenHash: hashAgentToken(token), Mode: mode, CreatedAt: now, ExpiresAt: expires}).Error
}

// CreateApprovalEnrollment creates a credential whose first node must be approved in the console.
func (s *Store) CreateApprovalEnrollment(ctx context.Context, token, mode string, expires time.Time) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Create(&AgentEnrollment{ID: hashAgentToken(token), TokenHash: hashAgentToken(token), Mode: mode, CreatedAt: now, ExpiresAt: expires, RequireApproval: true}).Error
}

// EnrollAgent 校验注册令牌并签发节点凭据；单次令牌在事务内标记已用，节点和凭据同时创建。
func (s *Store) EnrollAgent(ctx context.Context, token string, node types.Node) (string, string, error) {
	credential, err := randomCredential(64)
	if err != nil {
		return "", "", err
	}
	nodeID, err := randomCredential(32)
	if err != nil {
		return "", "", err
	}
	node.ID = "agent_" + nodeID
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var enrollment AgentEnrollment
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ? AND revoked_at IS NULL AND expires_at > ? AND (mode = ? OR used_at IS NULL)", hashAgentToken(token), time.Now().UTC(), "batch").Take(&enrollment).Error; err != nil {
			return ErrInvalidAgentToken
		}
		node.ConnectionType = "agent"
		if enrollment.RequireApproval {
			node.Status = "pending"
			if err := savePendingNodeTx(ctx, tx, node); err != nil {
				return err
			}
		} else {
			node.Status = "online"
			if err := saveNodeTx(ctx, tx, node); err != nil {
				return err
			}
		}
		if err := tx.Create(&AgentCredential{NodeID: node.ID, TokenHash: hashAgentToken(credential)}).Error; err != nil {
			return err
		}
		if enrollment.Mode != "batch" {
			now := time.Now().UTC()
			if err := tx.Model(&enrollment).Update("used_at", now).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return node.ID, credential, nil
}

type EnrollmentInfo struct {
	ID        string     `json:"id"`
	Mode      string     `json:"mode"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func (s *Store) ListEnrollments(ctx context.Context) ([]EnrollmentInfo, error) {
	var rows []AgentEnrollment
	if err := s.db.WithContext(ctx).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EnrollmentInfo, 0, len(rows))
	for _, row := range rows {
		out = append(out, EnrollmentInfo{ID: row.ID, Mode: row.Mode, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, UsedAt: row.UsedAt, RevokedAt: row.RevokedAt})
	}
	return out, nil
}

func (s *Store) RevokeEnrollment(ctx context.Context, id string) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Model(&AgentEnrollment{}).Where("id = ? AND revoked_at IS NULL", id).Update("revoked_at", now).Error
}

// AgentNode 解析 Agent 凭据；已撤销凭据、待审批或已禁用的节点都视为无效。
func (s *Store) AgentNode(ctx context.Context, token string) (string, error) {
	var credential AgentCredential
	err := s.db.WithContext(ctx).Where("token_hash = ? AND revoked_at IS NULL", hashAgentToken(token)).Take(&credential).Error
	if err != nil {
		return "", ErrInvalidAgentToken
	}
	var node Node
	if err := s.db.WithContext(ctx).Select("status").Where("id = ?", credential.NodeID).Take(&node).Error; err != nil || node.Status == "pending" || node.Status == "disabled" {
		return "", ErrInvalidAgentToken
	}
	return credential.NodeID, nil
}

type PendingNodeInfo struct {
	types.Node
	FirstSeenAt string `json:"first_seen_at,omitempty"`
}

func (s *Store) ListPendingNodes(ctx context.Context) ([]PendingNodeInfo, error) {
	var rows []Node
	if err := s.db.WithContext(ctx).Where("connection_type = ? AND status = ?", "agent", "pending").Order("created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PendingNodeInfo, 0, len(rows))
	for _, row := range rows {
		node := row.toTypes()
		out = append(out, PendingNodeInfo{Node: node, FirstSeenAt: row.CreatedAt.UTC().Format(time.RFC3339)})
	}
	return out, nil
}

// ApprovePendingNode 把待审批节点置为 offline，等待下一次心跳再转为 online。
func (s *Store) ApprovePendingNode(ctx context.Context, id string) error {
	result := s.db.WithContext(ctx).Model(&Node{}).Where("id = ? AND connection_type = ? AND status = ?", id, "agent", "pending").Update("status", "offline")
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNodeNotFound
	}
	return nil
}

func (s *Store) RejectPendingNode(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("id = ? AND connection_type = ? AND status = ?", id, "agent", "pending").Delete(&Node{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNodeNotFound
		}
		return tx.Model(&AgentCredential{}).Where("node_id = ?", id).Update("revoked_at", time.Now().UTC()).Error
	})
}

func (s *Store) RevokeAgent(ctx context.Context, nodeID string) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Model(&AgentCredential{}).Where("node_id = ? AND revoked_at IS NULL", nodeID).Update("revoked_at", now).Error
}

// SaveAgentNode 保存心跳上报；已禁用的节点不能通过心跳自行恢复。
func (s *Store) SaveAgentNode(ctx context.Context, node types.Node) error {
	node.ConnectionType = "agent"
	node.Status = "online"
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing Node
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("status").Where("id = ?", node.ID).Take(&existing).Error
		if err == nil && existing.Status == "disabled" {
			return ErrNodeInactive
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return saveNodeTx(ctx, tx, node)
	})
}

func (s *Store) SetNodeDisabled(ctx context.Context, id string, disabled bool) error {
	if id == "local" {
		return errors.New("local node cannot be disabled")
	}
	status := "offline"
	if disabled {
		status = "disabled"
	}
	result := s.db.WithContext(ctx).Model(&Node{}).Where("id = ? AND connection_type = ? AND status <> ?", id, "agent", "pending").Update("status", status)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNodeNotFound
	}
	return nil
}

func (s *Store) DeleteNode(ctx context.Context, id string) error {
	if id == "local" {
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
		return tx.Model(&AgentCredential{}).Where("node_id = ? AND revoked_at IS NULL", id).Update("revoked_at", time.Now().UTC()).Error
	})
}

func saveNodeTx(ctx context.Context, tx *gorm.DB, node types.Node) error {
	// 元数据和指标分别 upsert；last_seen_at 随写入更新，供连接状态计算使用。
	now := Timestamp{Time: time.Now().UTC()}
	record := Node{ID: node.ID, Name: node.Name, Hostname: node.Hostname, IP: node.IP, ConnectionType: node.ConnectionType, Status: node.Status, OS: node.OS, Arch: node.Arch, Capabilities: nonNilStrings(node.Capabilities), NginxInstalled: node.Nginx.Installed, NginxRunning: node.Nginx.Running, NginxEnabled: node.Nginx.Enabled, NginxVersion: node.Nginx.Version, NginxLogDir: node.Nginx.LogDir, NginxInstallMethods: nonNilStrings(node.Nginx.InstallMethods), AcmeInstalled: node.Acme.Installed, AcmeVersion: node.Acme.Version, AcmeHome: node.Acme.Home, AcmeEmail: node.Acme.Email, AcmeCA: node.Acme.CA, AcmeCAName: node.Acme.CAName, AcmeCron: node.Acme.Cron, CreatedAt: now, UpdatedAt: now, LastSeenAt: &now}
	metric := NodeMetric{NodeID: node.ID, CPUCount: node.Metrics.CPUCount, CPUModel: node.Metrics.CPUModel, CPUMHz: node.Metrics.CPUMHz, LoadAverage: nonNilFloats(node.Metrics.LoadAverage), UptimeSeconds: node.Metrics.UptimeSeconds, MemoryTotalBytes: node.Metrics.MemoryTotal, MemoryUsedBytes: node.Metrics.MemoryUsed, DiskTotalBytes: node.Metrics.DiskTotal, DiskUsedBytes: node.Metrics.DiskUsed, SampledAt: now}
	if err := tx.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "hostname", "ip", "connection_type", "status", "os", "arch", "capabilities", "nginx_installed", "nginx_running", "nginx_enabled", "nginx_version", "nginx_log_dir", "nginx_install_methods", "acme_installed", "acme_version", "acme_home", "acme_email", "acme_ca", "acme_ca_name", "acme_cron", "updated_at", "last_seen_at"})}).Create(&record).Error; err != nil {
		return err
	}
	return tx.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "node_id"}}, DoUpdates: clause.AssignmentColumns([]string{"cpu_count", "cpu_model", "cpu_mhz", "load_average", "uptime_seconds", "memory_total_bytes", "memory_used_bytes", "disk_total_bytes", "disk_used_bytes", "sampled_at"})}).Create(&metric).Error
}

// savePendingNodeTx 只保存待审批节点的基本信息，审批通过后由心跳补齐指标。
func savePendingNodeTx(ctx context.Context, tx *gorm.DB, node types.Node) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := Node{ID: node.ID, Name: node.Name, Hostname: node.Hostname, IP: node.IP, ConnectionType: "agent", Status: "pending", OS: node.OS, Arch: node.Arch, Capabilities: nonNilStrings(node.Capabilities), CreatedAt: now, UpdatedAt: now}
	return tx.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "hostname", "ip", "os", "arch", "capabilities", "updated_at"})}).Create(&record).Error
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
