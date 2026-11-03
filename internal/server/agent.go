package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

const agentOfflineAfter = 90 * time.Second

func registerAgentRoutes(r *gin.Engine, s *Server) {
	if s.taskWake == nil {
		s.taskWake = newAgentTaskWake()
	}
	r.POST("/api/agent/enroll", s.enrollAgent)
	r.PUT("/api/agent/heartbeat", s.agentHeartbeat)
	r.PUT("/api/agent/tasks/:taskID", s.updateAgentTask)
	r.PUT("/api/agent/tasks/:taskID/log", s.appendAgentTaskLog)
	r.GET("/api/agent/tasks/next", s.claimAgentTask)
	// Agent 在自己的主机上探测网站代理目标的连通性，读取目标列表并回报结果。
	r.GET("/api/agent/websites", s.listAgentWebsites)
	r.PUT("/api/agent/websites/reachability", s.reportAgentWebsiteReachability)
}

func bearer(c *gin.Context) string {
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

// createAgentEnrollment 生成注册令牌；明文只返回给调用方，数据库只保存哈希。
func (s *Server) createAgentEnrollment(c *gin.Context) {
	var request struct {
		TTLSeconds      int    `json:"ttl_seconds"`
		Mode            string `json:"mode"`
		RequireApproval bool   `json:"require_approval"`
	}
	if c.ShouldBindJSON(&request) != nil || request.TTLSeconds < 60 || request.TTLSeconds > 86400 || (request.Mode != "" && request.Mode != "single" && request.Mode != "batch") {
		c.JSON(http.StatusBadRequest, gin.H{"error": "mode must be single or batch and ttl_seconds must be between 60 and 86400"})
		return
	}
	if request.Mode == "" {
		request.Mode = "single"
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not generate token"})
		return
	}
	token := hex.EncodeToString(raw)
	expiresAt := time.Now().UTC().Add(time.Duration(request.TTLSeconds) * time.Second)
	create := s.store.CreateEnrollment
	if request.RequireApproval {
		create = s.store.CreateApprovalEnrollment
	}
	if err := create(c.Request.Context(), token, request.Mode, expiresAt); err != nil {
		s.logger.Error("create agent enrollment", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create enrollment"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"id": storage.EnrollmentID(token), "mode": request.Mode, "require_approval": request.RequireApproval, "token": token, "expires_at": expiresAt.Format(time.RFC3339)})
}

func (s *Server) listPendingNodes(c *gin.Context) {
	rows, err := s.store.ListPendingNodes(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取待审批节点"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

func (s *Server) approvePendingNode(c *gin.Context) {
	if err := s.store.ApprovePendingNode(c.Request.Context(), c.Param("id")); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "待审批节点不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法接纳节点"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "approved"})
}

func (s *Server) rejectPendingNode(c *gin.Context) {
	if err := s.store.RejectPendingNode(c.Request.Context(), c.Param("id")); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "待审批节点不存在"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法拒绝节点"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "rejected"})
}

func (s *Server) listAgentEnrollments(c *gin.Context) {
	rows, err := s.store.ListEnrollments(c.Request.Context())
	if err != nil {
		s.logger.Error("list agent enrollments", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list enrollment tokens"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

func (s *Server) revokeAgentEnrollment(c *gin.Context) {
	if err := s.store.RevokeEnrollment(c.Request.Context(), c.Param("id")); err != nil {
		s.logger.Error("revoke agent enrollment", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not revoke enrollment token"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "revoked"})
}

// enrollAgent 用注册令牌换取节点专属凭据；单次令牌注册后即失效，批量令牌可重复使用。
func (s *Server) enrollAgent(c *gin.Context) {
	var request struct {
		Token string     `json:"token"`
		Node  types.Node `json:"node"`
	}
	if c.ShouldBindJSON(&request) != nil || request.Token == "" || request.Node.Name == "" || request.Node.Hostname == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "token and valid node metadata are required"})
		return
	}
	nodeID, credential, err := s.store.EnrollAgent(c.Request.Context(), request.Token, request.Node)
	if err != nil {
		if errors.Is(err, storage.ErrInvalidAgentToken) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired enrollment token"})
			return
		}
		s.logger.Error("enroll agent", "error", err)
		c.JSON(http.StatusConflict, gin.H{"error": "could not enroll node"})
		return
	}
	c.JSON(http.StatusCreated, gin.H{"node_id": nodeID, "credential": credential})
}

// 心跳只能更新凭据绑定的节点，请求体中的节点 ID 必须与凭据一致。
func (s *Server) agentHeartbeat(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var node types.Node
	if c.ShouldBindJSON(&node) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid node report"})
		return
	}
	if node.ID != nodeID {
		c.JSON(http.StatusForbidden, gin.H{"error": "credential is not valid for this node"})
		return
	}
	if err := s.store.SaveAgentNode(c.Request.Context(), node); err != nil {
		if errors.Is(err, storage.ErrNodeInactive) || errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusUnauthorized, gin.H{"error": "node is inactive"})
			return
		}
		s.logger.Error("save agent report", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save node report"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) updateAgentTask(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid task result"})
		return
	}
	if err := s.store.UpdateAgentTask(c.Request.Context(), nodeID, c.Param("taskID"), request.Status, request.Error); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
			return
		}
		if errors.Is(err, storage.ErrTaskConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "invalid task state transition"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not update task"})
		return
	}
	// website.apply 任务结束后回写网站状态；失败不影响任务上报本身。
	if err := s.store.CompleteWebsiteApply(c.Request.Context(), nodeID, c.Param("taskID")); err != nil {
		s.logger.Error("complete website apply task", "node_id", nodeID, "task_id", c.Param("taskID"), "error", err)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// claimAgentTask 让 Agent 领取下一个待执行任务。
// 带 ?wait=<秒> 时为长轮询：没有任务就挂起，直到该节点有新任务入队或等待超时才返回 {"task": null}，
// 使网站编辑等操作的等待时间取决于 Agent 的执行耗时，而不是心跳周期。
// 不带 wait 参数时保持原有一次性查询行为。
func (s *Server) claimAgentTask(c *gin.Context) {
	ctx := c.Request.Context()
	nodeID, err := s.store.AgentNode(ctx, bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	wakes := s.agentTaskWakes()
	deadline := time.Now().Add(agentTaskWait(c.Query("wait")))
	for {
		if ctx.Err() != nil {
			return
		}
		// 先登记等待再查询：任务恰好在查询与登记之间入队时，唤醒信号不会丢失。
		wake := wakes.subscribe(nodeID)
		task, err := s.store.ClaimAgentTask(ctx, nodeID)
		if err != nil {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not claim agent task"})
			return
		}
		if task != nil {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusOK, gin.H{"task": task})
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusOK, gin.H{"task": nil})
			return
		}
		select {
		case <-ctx.Done():
			// Agent 断开或请求被取消：不写响应，只清理登记。
			wakes.unsubscribe(nodeID, wake)
			return
		case <-wake:
		case <-time.After(remaining):
		}
		wakes.unsubscribe(nodeID, wake)
	}
}

// 单次日志块上限 64 KiB，数据库侧还会限制任务日志总量。
func (s *Server) appendAgentTaskLog(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Chunk string `json:"chunk"`
	}
	if c.ShouldBindJSON(&request) != nil || len(request.Chunk) > 64*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid task log chunk"})
		return
	}
	if err := s.store.AppendAgentTaskLog(c.Request.Context(), nodeID, c.Param("taskID"), request.Chunk); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
			return
		}
		if errors.Is(err, storage.ErrTaskConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "task is not running"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not append task log"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

func (s *Server) revokeAgentCredential(c *gin.Context) {
	if err := s.store.RevokeAgent(c.Request.Context(), c.Param("id")); err != nil {
		s.logger.Error("revoke agent credential", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not revoke credential"})
		return
	}
	s.closeNodeTerminal(c.Param("id"), "credential_revoked")
	c.JSON(http.StatusOK, gin.H{"status": "revoked"})
}
