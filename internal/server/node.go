package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

const localNodeID = "local"

func (s *Server) Metrics(c *gin.Context) {
	ctx := c.Request.Context()
	if err := s.refreshLocalNode(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, "无法读取主机数据")
		return
	}

	node, err := s.store.GetNode(ctx, localNodeID)
	if err != nil {
		s.logger.Error("read local node from database", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	// The dashboard expects a JSON array of nodes and reads the first item.
	c.JSON(http.StatusOK, []system.Node{node})
}

// ListNodes returns all nodes stored by the control center.
func (s *Server) ListNodes(c *gin.Context) {
	ctx := c.Request.Context()
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		s.logger.Error("list nodes", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	// 数据库为空通常意味着首次启动时采集失败，尝试补采本机节点。
	if len(nodes) == 0 {
		if refreshErr := s.refreshLocalNode(ctx); refreshErr != nil {
			s.logger.Warn("local node resample failed", "error", refreshErr)
		} else if nodes, err = s.store.ListNodes(ctx); err != nil {
			s.logger.Error("list nodes after local sample", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
			return
		}
	}

	c.JSON(http.StatusOK, nodes)
}

// GetNode returns a single persisted node by ID.
func (s *Server) GetNode(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")

	node, err := s.store.GetNode(ctx, id)
	if errors.Is(err, storage.ErrNodeNotFound) && id == localNodeID {
		// 本机节点缺失时重新采集一次，避免数据库首次写入失败导致页面不可用。
		if refreshErr := s.refreshLocalNode(ctx); refreshErr == nil {
			node, err = s.store.GetNode(ctx, id)
		}
	}
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("get node", "id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	c.JSON(http.StatusOK, node)
}

func (s *Server) SetNodeStatus(c *gin.Context) {
	var request struct {
		Disabled bool `json:"disabled"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid node status"})
		return
	}
	if err := s.store.SetNodeDisabled(c.Request.Context(), c.Param("id"), request.Disabled); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "无法修改节点状态"})
		return
	}
	if request.Disabled {
		s.closeNodeTerminal(c.Param("id"), "node_disabled")
	}
	c.JSON(http.StatusOK, gin.H{"status": map[bool]string{true: "disabled", false: "enabled"}[request.Disabled]})
}

func (s *Server) DeleteNode(c *gin.Context) {
	if err := s.store.DeleteNode(c.Request.Context(), c.Param("id")); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "无法删除节点"})
		return
	}
	s.closeNodeTerminal(c.Param("id"), "node_deleted")
	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}

type nginxInstallRequest struct {
	Method    string `json:"method"`
	Confirmed bool   `json:"confirmed"`
}

// InstallNginx runs an explicitly confirmed package-manager install on the local host only.
func (s *Server) InstallNginx(c *gin.Context) {
	if c.Param("id") != localNodeID {
		// 远程节点只创建任务，由 Agent 拉取执行；本机节点在下方直接安装。
		s.QueueAgentNginxInstall(c)
		return
	}
	if !isLoopbackRequest(c.Request.RemoteAddr) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Nginx 安装仅允许通过本机回环地址访问控制台"})
		return
	}

	var request nginxInstallRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if !request.Confirmed {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先确认安装操作"})
		return
	}
	if request.Method != types.NginxInstallMethodPackageManager {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "此安装方式暂未开放"})
		return
	}

	s.nginxInstall.Lock()
	defer s.nginxInstall.Unlock()

	// Refresh before checking capability and installation state to avoid acting on a stale snapshot.
	if err := s.refreshLocalNode(c.Request.Context()); err != nil {
		s.logger.Error("refresh local node before Nginx install", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
		return
	}
	node, err := s.store.GetNode(c.Request.Context(), localNodeID)
	if err != nil {
		s.logger.Error("read local node before Nginx install", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
		return
	}
	if node.Nginx.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "Nginx 已安装"})
		return
	}
	if !containsString(node.Nginx.InstallMethods, request.Method) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "当前系统不支持包管理器安装"})
		return
	}

	install := s.installNginx
	if install == nil {
		install = system.InstallNginx
	}
	if err := install(c.Request.Context(), request.Method); err != nil {
		s.logger.Warn("Nginx package installation failed", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("安装失败：%v", err)})
		return
	}

	if err := s.refreshLocalNode(c.Request.Context()); err != nil {
		s.logger.Error("refresh local node after Nginx install", "error", err)
		c.JSON(http.StatusOK, gin.H{
			"message": "安装命令已成功执行，但无法刷新本机状态，请重新加载页面确认。Host Hive 未主动启动服务。",
			"nginx":   types.Nginx{Installed: true, InstallMethods: node.Nginx.InstallMethods},
		})
		return
	}
	node, err = s.store.GetNode(c.Request.Context(), localNodeID)
	if err != nil {
		s.logger.Error("read local node after Nginx install", "error", err)
		c.JSON(http.StatusOK, gin.H{"message": "安装命令已成功执行，请重新加载页面确认 Nginx 状态。Host Hive 未主动启动服务。"})
		return
	}
	message := "Nginx 安装命令已成功执行，但未检测到 nginx 可执行文件，请检查 PATH。Host Hive 未主动启动服务。"
	if node.Nginx.Installed {
		message = "Nginx 安装完成。Host Hive 未主动启用或启动服务。"
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "nginx": node.Nginx})
}

func (s *Server) QueueAgentNginxInstall(c *gin.Context) {
	var request nginxInstallRequest
	if c.ShouldBindJSON(&request) != nil || !request.Confirmed || request.Method != types.NginxInstallMethodPackageManager {
		c.JSON(http.StatusBadRequest, gin.H{"error": "确认安装并选择 package_manager 是必需的"})
		return
	}
	task, err := s.store.CreateNginxInstallTask(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 节点不存在或不可用"})
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": "节点已安装 Nginx、不支持该方式或已有未完成任务"})
		return
	}
	if err != nil {
		s.logger.Error("queue agent Nginx install", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建安装任务"})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

func (s *Server) GetAgentNginxInstall(c *gin.Context) {
	task, err := s.store.LatestAgentTask(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有安装任务"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取安装任务"})
		return
	}
	c.JSON(http.StatusOK, task)
}

// StartNginx starts Nginx now and enables its systemd unit at boot.
func (s *Server) StartNginx(c *gin.Context) {
	var request struct {
		Confirmed bool `json:"confirmed"`
	}
	if c.ShouldBindJSON(&request) != nil || !request.Confirmed {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先确认启动并设置开机自启"})
		return
	}
	if c.Param("id") == localNodeID {
		if !isLoopbackRequest(c.Request.RemoteAddr) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Nginx 服务操作仅允许通过本机回环地址访问控制台"})
			return
		}
		s.nginxStart.Lock()
		defer s.nginxStart.Unlock()
		if err := s.refreshLocalNode(c.Request.Context()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
			return
		}
		node, err := s.store.GetNode(c.Request.Context(), localNodeID)
		if err != nil || !node.Nginx.Installed {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
			return
		}
		if err := system.StartNginx(c.Request.Context()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("启动 Nginx 失败：%v", err)})
			return
		}
		if err := s.refreshLocalNode(c.Request.Context()); err != nil {
			c.JSON(http.StatusOK, gin.H{"message": "Nginx 启动命令已成功执行，但无法刷新状态，请重新加载页面。", "nginx": node.Nginx})
			return
		}
		node, err = s.store.GetNode(c.Request.Context(), localNodeID)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"message": "Nginx 启动命令已成功执行，请重新加载页面确认状态。"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": "Nginx 已启动并设置为开机自启", "nginx": node.Nginx})
		return
	}
	if c.Param("id") == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	task, err := s.store.CreateNginxStartTask(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 节点不存在或不可用"})
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": "Nginx 未安装或已有未完成任务"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建启动任务"})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

type taskSummary struct {
	ID         string     `json:"id"`
	NodeID     string     `json:"node_id"`
	Type       string     `json:"type"`
	Method     string     `json:"method"`
	Status     string     `json:"status"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

func (s *Server) failStaleTask(c *gin.Context) {
	const staleTaskAfter = 10 * time.Minute
	err := s.store.FailStaleAgentTask(c.Request.Context(), c.Param("id"), c.Param("taskID"), staleTaskAfter)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": "任务未运行或运行时间不足 10 分钟"})
		return
	}
	if err != nil {
		s.logger.Error("mark stale task failed", "task_id", c.Param("taskID"), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法结束卡住的任务"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "failed"})
}

func summarizeTask(task storage.AgentTask) taskSummary {
	return taskSummary{ID: task.ID, NodeID: task.NodeID, Type: task.Type, Method: task.Method, Status: task.Status, Error: task.Error, CreatedAt: task.CreatedAt, StartedAt: task.StartedAt, FinishedAt: task.FinishedAt}
}

func (s *Server) ListTasks(c *gin.Context) {
	tasks, err := s.store.ListAgentTasks(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("list agent tasks", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取任务记录"})
		return
	}
	result := make([]taskSummary, 0, len(tasks))
	for _, task := range tasks {
		result = append(result, summarizeTask(task))
	}
	c.JSON(http.StatusOK, result)
}

func (s *Server) GetTask(c *gin.Context) {
	task, err := s.store.GetAgentTask(c.Request.Context(), c.Param("id"), c.Param("taskID"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if err != nil {
		s.logger.Error("get agent task", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取任务记录"})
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
		"status": task.Status, "error": task.Error, "created_at": task.CreatedAt,
		"started_at": task.StartedAt, "finished_at": task.FinishedAt,
		"log": task.Log[offset:], "log_offset": len(task.Log),
	})
}

func (s *Server) ListTerminalSessions(c *gin.Context) {
	sessions, err := s.store.ListTerminalSessions(c.Request.Context(), c.Param("id"), 200)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("list terminal sessions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取终端会话记录"})
		return
	}
	c.JSON(http.StatusOK, sessions)
}

// isLoopbackRequest 只检查 TCP 连接来源，不信任 X-Forwarded-For 等请求头。
// 经本机反向代理转发时请求都会表现为回环，访问控制需由代理负责。
func isLoopbackRequest(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// refreshLocalNode 采集本机信息并写入数据库。
func (s *Server) refreshLocalNode(ctx context.Context) error {
	collect := s.localNode
	if collect == nil {
		collect = system.LocalNode
	}
	node, err := collect()
	if err != nil {
		return err
	}
	return s.store.SaveNode(ctx, node)
}
