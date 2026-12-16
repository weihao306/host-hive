package tasks

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

type taskSummary = schema.TaskSummary // @name server.taskSummary

// failStaleTask 结束开始超过 10 分钟的运行中任务。
//
// @Summary 结束卡住的任务
// @Description 把开始时间超过 10 分钟、仍处于 running 状态的任务标记为 failed，
// @Description 使该节点可以重新接收同类任务。用于 Agent 崩溃后遗留的任务记录。需要管理员会话。
// @Tags 任务
// @Produce json
// @Param id path string true "节点 ID"
// @Param taskID path string true "任务 ID"
// @Success 200 {object} apiStatus "status 为 failed"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "任务不存在"
// @Failure 409 {object} apiError "任务未运行或运行时间不足 10 分钟"
// @Failure 500 {object} apiError "无法结束卡住的任务"
// @Router /api/nodes/{id}/tasks/{taskID}/fail-stale [post]
func (s *Handler) FailStale(c *gin.Context) {
	const staleTaskAfter = 10 * time.Minute
	err := s.store.FailStaleAgentTask(c.Request.Context(), c.Param("id"), c.Param("taskID"), staleTaskAfter)
	if errors.Is(err, storage.ErrNodeNotFound) {
		respond.Error(c, http.StatusNotFound, "任务不存在")
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		respond.Error(c, http.StatusConflict, "任务未运行或运行时间不足 10 分钟")
		return
	}
	if err != nil {
		s.logger.Error("mark stale task failed", "task_id", c.Param("taskID"), "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法结束卡住的任务")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": types.AgentTaskStatusFailed})
}

func summarizeTask(task storage.AgentTask) taskSummary {
	return taskSummary{ID: task.ID, NodeID: task.NodeID, Type: task.Type, Method: task.Method, Status: task.Status, Dispatch: task.Dispatch, RunAt: task.RunAt, Error: task.Error, CreatedAt: task.CreatedAt, StartedAt: task.StartedAt, FinishedAt: task.FinishedAt}
}

// taskListStatuses 是任务列表接口接受的筛选状态，未知状态按不筛选处理。
var taskListStatuses = map[string]bool{types.AgentTaskStatusQueued: true, types.AgentTaskStatusRunning: true, types.AgentTaskStatusSucceeded: true, types.AgentTaskStatusFailed: true, types.AgentTaskStatusExpired: true}

// ListTasks 分页返回节点的固定任务记录。
//
// @Summary 获取节点任务列表
// @Description 分页返回当前节点的固定任务记录，新的在前；同时返回节点全部任务的状态统计（不受筛选影响）。
// @Description q 匹配任务 ID、类型和 Method，超过 200 字符时截断；status 只接受 queued、running、
// @Description succeeded、failed、expired，其他值按不筛选处理。需要管理员会话。
// @Tags 任务
// @Produce json
// @Param id path string true "节点 ID"
// @Param page query int false "页码，从 1 开始" default(1)
// @Param page_size query int false "每页数量，默认 10，最大 200" default(10)
// @Param status query string false "状态筛选" Enums(queued,running,succeeded,failed,expired)
// @Param q query string false "关键词，匹配任务 ID、类型和 Method"
// @Success 200 {object} taskListResponse
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取任务记录"
// @Router /api/nodes/{id}/tasks [get]
func (s *Handler) ListTasks(c *gin.Context) {
	// 任务记录由服务端分页，避免节点任务较多时一次返回过长列表。
	page := 1
	if raw := c.Query("page"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 {
			page = parsed
		}
	}
	pageSize := 10
	if raw := c.Query("page_size"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil {
			pageSize = parsed
		}
	}
	pageSize = max(1, min(pageSize, 200))
	status := c.Query("status")
	if !taskListStatuses[status] {
		status = ""
	}
	query := strings.TrimSpace(c.Query("q"))
	if len(query) > 200 {
		query = query[:200]
	}
	result, err := s.store.ListAgentTasksPage(c.Request.Context(), c.Param("id"), storage.AgentTaskListFilter{
		Status: status,
		Query:  query,
		Offset: (page - 1) * pageSize,
		Limit:  pageSize,
	})
	if errors.Is(err, storage.ErrNodeNotFound) {
		respond.Error(c, http.StatusNotFound, "节点不存在")
		return
	}
	if err != nil {
		s.logger.Error("list agent tasks", "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取任务记录")
		return
	}
	tasks := make([]taskSummary, 0, len(result.Tasks))
	for _, task := range result.Tasks {
		tasks = append(tasks, summarizeTask(task))
	}
	c.JSON(http.StatusOK, gin.H{
		"tasks":     tasks,
		"total":     result.Total,
		"page":      page,
		"page_size": pageSize,
		"stats": gin.H{
			"total":     result.Stats.Total,
			"succeeded": result.Stats.Succeeded,
			"failed":    result.Stats.Failed,
			"running":   result.Stats.Running,
		},
	})
}

// GetTask 返回单个任务的状态与增量日志。
//
// @Summary 获取任务详情与日志
// @Description 返回任务状态和从 offset 起的新增日志；log_offset 是下一次轮询应传入的偏移量，
// @Description 避免日志增长时重复传输全文。offset 超过日志长度时返回剩余全部。需要管理员会话。
// @Tags 任务
// @Produce json
// @Param id path string true "节点 ID"
// @Param taskID path string true "任务 ID"
// @Param offset query int false "从第几个字节开始读取日志" default(0)
// @Success 200 {object} taskDetailResponse
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "任务不存在"
// @Failure 500 {object} apiError "无法读取任务记录"
// @Router /api/nodes/{id}/tasks/{taskID} [get]
func (s *Handler) GetTask(c *gin.Context) {
	task, err := s.store.GetAgentTask(c.Request.Context(), c.Param("id"), c.Param("taskID"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		respond.Error(c, http.StatusNotFound, "任务不存在")
		return
	}
	if err != nil {
		s.logger.Error("get agent task", "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取任务记录")
		return
	}
	// 管理页面以 offset 轮询日志，只返回尚未读取的字节，避免任务日志增长时重复传输全文。
	offset := 0
	if raw := c.Query("offset"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed >= 0 {
			offset = parsed
		}
	}
	if offset > len(task.Log) {
		offset = len(task.Log)
	}
	c.JSON(http.StatusOK, gin.H{
		"id": task.ID, "node_id": task.NodeID, "type": task.Type, "method": task.Method,
		"status": task.Status, "dispatch": task.Dispatch, "run_at": task.RunAt,
		"error": task.Error, "created_at": task.CreatedAt,
		"started_at": task.StartedAt, "finished_at": task.FinishedAt,
		"log": task.Log[offset:], "log_offset": len(task.Log),
	})
}
