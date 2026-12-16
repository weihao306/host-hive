package storage

import (
	"context"
	"errors"
	"strings"
	"time"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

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
		Status: types.AgentTaskStatusQueued, Dispatch: dispatch, RunAt: runAt, Payload: params.Payload,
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
	err := tx.Model(&Node{}).Where("id = ? AND connection_type = ? AND status NOT IN ?", nodeID, types.NodeConnectionAgent, []string{types.NodeStatusPending, types.NodeStatusDisabled}).Count(&count).Error
	if err != nil {
		return err
	}
	if count == 0 {
		return ErrNodeNotFound
	}
	return nil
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
		case types.AgentTaskStatusSucceeded:
			page.Stats.Succeeded += row.Count
		case types.AgentTaskStatusFailed:
			page.Stats.Failed += row.Count
		case types.AgentTaskStatusQueued, types.AgentTaskStatusRunning:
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
		if err := tx.Where("node_id = ? AND status = ? AND (run_at IS NULL OR run_at <= ?)", nodeID, types.AgentTaskStatusQueued, now).
			Order(dispatchOrder).
			Order("created_at ASC").
			Take(&task).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		result := tx.Model(&AgentTask{}).Where("id = ? AND status = ?", task.ID, types.AgentTaskStatusQueued).Updates(map[string]any{"status": types.AgentTaskStatusRunning, "started_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			task = AgentTask{}
			return nil
		}
		task.Status, task.StartedAt = types.AgentTaskStatusRunning, &now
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
			if task.Status == status && (status == types.AgentTaskStatusRunning || status == types.AgentTaskStatusSucceeded || status == types.AgentTaskStatusFailed) {
				return nil
			}
			if task.Status != types.AgentTaskStatusRunning || (status != types.AgentTaskStatusSucceeded && status != types.AgentTaskStatusFailed) {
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
		Where("id = ? AND node_id = ? AND status = ? AND started_at IS NOT NULL AND started_at < ?", taskID, nodeID, types.AgentTaskStatusRunning, cutoff).
		Updates(map[string]any{"status": types.AgentTaskStatusFailed, "error": "administrator marked stale task failed", "finished_at": now})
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
			if task.Status != types.AgentTaskStatusRunning {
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
