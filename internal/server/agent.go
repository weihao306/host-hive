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
	// Agent 在自己的主机上解析 SSL 证书文件，读取待解析列表并回报结果。
	r.GET("/api/agent/ssl/certificates", s.listAgentSSLCertificates)
	r.PUT("/api/agent/ssl/certificates", s.reportAgentSSLCertificates)
	// Agent 按控制中心的读取请求回传证书文件内容（查看/下载），只读且不写任务日志。
	r.GET("/api/agent/ssl/files", s.listAgentSSLFiles)
	r.PUT("/api/agent/ssl/files", s.reportAgentSSLFiles)
}

func bearer(c *gin.Context) string {
	parts := strings.Fields(c.GetHeader("Authorization"))
	if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
		return parts[1]
	}
	return ""
}

// createAgentEnrollment 生成注册令牌；明文只返回给调用方，数据库只保存哈希。
//
// @Summary 创建 Agent 注册凭据
// @Description 生成 Agent 注册令牌，用于 Agent 侧换取节点专属凭据。ttl_seconds 取值 60 至 86400 秒，
// @Description mode 为 single 时只能注册一次，为 batch 时可重复注册直至过期或撤销。
// @Description require_approval 为 true 时注册的节点进入待审批状态，管理员接纳后才允许心跳上报。
// @Description 令牌明文只在本次响应中返回一次，数据库只保存 SHA-256 哈希。需要管理员会话。
// @Tags Agent 接入
// @Accept json
// @Produce json
// @Param body body createEnrollmentRequest true "凭据有效期、模式和是否需要审批"
// @Success 201 {object} createEnrollmentResponse "创建成功，token 只在此处返回一次"
// @Failure 400 {object} apiError "mode 不是 single 或 batch，或 ttl_seconds 超出 60 至 86400"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法生成或保存令牌"
// @Router /api/agents/enrollment [post]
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

// listPendingNodes 列出等待管理员审批的 Agent 节点。
//
// @Summary 查看待审批 Agent 节点
// @Description 返回使用 require_approval 凭据注册、尚未被接纳或拒绝的节点及其主机身份信息，
// @Description 按注册时间升序排列。这些节点的心跳会被拒绝，直到管理员接纳。需要管理员会话。
// @Tags Agent 接入
// @Produce json
// @Success 200 {array} storage.PendingNodeInfo "待审批节点列表，first_seen_at 为首次注册时间"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法读取待审批节点"
// @Router /api/agents/pending [get]
func (s *Server) listPendingNodes(c *gin.Context) {
	rows, err := s.store.ListPendingNodes(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取待审批节点"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

// approvePendingNode 接纳待审批节点，之后允许其心跳上报指标。
//
// @Summary 接纳待审批 Agent 节点
// @Description 把待审批节点状态置为 offline，允许其后续心跳上报；节点在下一次心跳后转为 online。
// @Description 需要管理员会话。
// @Tags Agent 接入
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} apiStatus "已接纳，status 为 approved"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "待审批节点不存在"
// @Failure 500 {object} apiError "无法接纳节点"
// @Router /api/agents/pending/{id}/approve [post]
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

// rejectPendingNode 拒绝待审批节点并删除其记录和凭证。
//
// @Summary 拒绝待审批 Agent 节点
// @Description 删除待审批节点记录并撤销其节点凭证，该 Agent 无法再注册或上报。需要管理员会话。
// @Tags Agent 接入
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} apiStatus "已拒绝，status 为 rejected"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "待审批节点不存在"
// @Failure 500 {object} apiError "无法拒绝节点"
// @Router /api/agents/pending/{id} [delete]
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

// listAgentEnrollments 查看注册凭据的元数据。
//
// @Summary 查看 Agent 注册凭据列表
// @Description 返回全部注册凭据的元数据，按创建时间倒序排列；出于安全考虑不返回令牌明文，
// @Description 只包含 ID、模式、创建时间、过期时间、使用时间和撤销时间。需要管理员会话。
// @Tags Agent 接入
// @Produce json
// @Success 200 {array} storage.EnrollmentInfo "注册凭据元数据列表"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法读取注册凭据"
// @Router /api/agents/enrollment [get]
func (s *Server) listAgentEnrollments(c *gin.Context) {
	rows, err := s.store.ListEnrollments(c.Request.Context())
	if err != nil {
		s.logger.Error("list agent enrollments", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list enrollment tokens"})
		return
	}
	c.JSON(http.StatusOK, rows)
}

// revokeAgentEnrollment 撤销尚未过期的注册凭据。
//
// @Summary 撤销 Agent 注册凭据
// @Description 把凭据标记为已撤销，之后使用该令牌的注册请求返回 401。凭据不存在时同样返回 200。
// @Description 需要管理员会话。
// @Tags Agent 接入
// @Produce json
// @Param id path string true "注册凭据 ID，与创建响应中的 id 相同"
// @Success 200 {object} apiStatus "已撤销，status 为 revoked"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法撤销注册凭据"
// @Router /api/agents/enrollment/{id} [delete]
func (s *Server) revokeAgentEnrollment(c *gin.Context) {
	if err := s.store.RevokeEnrollment(c.Request.Context(), c.Param("id")); err != nil {
		s.logger.Error("revoke agent enrollment", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not revoke enrollment token"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "revoked"})
}

// enrollAgent 用注册令牌换取节点专属凭据；单次令牌注册后即失效，批量令牌可重复使用。
//
// @Summary Agent 注册
// @Description Agent 使用管理员创建的注册令牌提交本机信息，换取节点专属凭据。
// @Description 请求体中的 node 至少需要 name 和 hostname；node.id 由控制中心生成并忽略传入值。
// @Description 该接口不要求管理员会话，只校验注册令牌，因此应仅通过 HTTPS 暴露：
// @Description HTTP 下注册令牌和返回的节点凭据都可能被窃听。credential 只在此处明文返回一次。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body enrollAgentRequest true "注册令牌与节点信息"
// @Success 201 {object} enrollAgentResponse "注册成功，返回节点 ID 和凭据"
// @Failure 400 {object} apiError "缺少 token，或 node 缺少 name/hostname"
// @Failure 401 {object} apiError "注册令牌无效、已过期、已撤销或已被使用"
// @Failure 409 {object} apiError "无法注册节点"
// @Router /api/agent/enroll [post]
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
//
// @Summary Agent 心跳上报
// @Description Agent 周期性提交完整节点 JSON，包含主机信息、Nginx 状态和最新 metrics；
// @Description 请求体中的 id 必须与凭据绑定的节点一致，否则返回 403。
// @Description 连续约 30 秒未上报时节点显示连接异常，连续 90 秒未上报时标记为离线。
// @Description 被停用、待审批或凭据已撤销的节点返回 401。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body types.Node true "节点信息与最新指标快照"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的节点 JSON"
// @Failure 401 {object} apiError "凭据无效，或节点已停用、待审批"
// @Failure 403 {object} apiError "凭据与请求体中的节点 ID 不匹配"
// @Failure 500 {object} apiError "无法保存节点上报"
// @Security AgentBearer
// @Router /api/agent/heartbeat [put]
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

// updateAgentTask 接收 Agent 上报的任务状态变更。
//
// @Summary Agent 上报任务结果
// @Description Agent 在开始执行和执行结束时上报任务状态；status 为 running、succeeded 或 failed，
// @Description 失败时在 error 中说明原因。只能更新凭据所属节点自己的任务。
// @Description website.apply 任务结束后控制中心会回写对应网站的状态。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param taskID path string true "任务 ID"
// @Param body body agentTaskResultRequest true "任务状态与错误信息"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的任务结果"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 404 {object} apiError "任务不存在或不属于该节点"
// @Failure 409 {object} apiError "任务状态流转非法，例如已结束的任务再次上报"
// @Failure 500 {object} apiError "无法更新任务"
// @Security AgentBearer
// @Router /api/agent/tasks/{taskID} [put]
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
	// ssl.*/acme.* 任务结束后回写证书与部署状态；失败不影响任务上报本身。
	if err := s.store.CompleteSSLTask(c.Request.Context(), nodeID, c.Param("taskID")); err != nil {
		s.logger.Error("complete ssl task", "node_id", nodeID, "task_id", c.Param("taskID"), "error", err)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// claimAgentTask 让 Agent 领取下一个待执行任务。
// 带 ?wait=<秒> 时为长轮询：没有任务就挂起，直到该节点有新任务入队或等待超时才返回 {"task": null}，
// 使网站编辑等操作的等待时间取决于 Agent 的执行耗时，而不是心跳周期。
// 不带 wait 参数时保持原有一次性查询行为。
// 唤醒也可能来自非任务事件（证书文件读取请求）：被唤醒后重新查询仍无任务时立即返回
// {"task": null, "wake": true}，Agent 在每轮领取返回后会拉取文件读取请求，
// 不必等到长轮询超时；wake 标记同时让 Agent 知晓服务端支持长轮询，跳过回退轮询间隔。
//
// @Summary Agent 领取下一个任务
// @Description 领取凭据所属节点的下一个待执行任务并置为 running；即时任务优先于后台任务，
// @Description 到期的定时任务也可被领取（目前没有创建入口）。没有任务时 task 为 null。
// @Description 带 wait 参数时为长轮询：没有可领取任务则挂起，直到即时任务入队、发生非任务唤醒
// @Description （如证书文件读取请求）或等待超时；因非任务唤醒而返回空结果时携带 wake 为 true，
// @Description Agent 据此立即拉取证书文件读取请求并跳过回退轮询间隔。
// @Description wait 上限 55 秒，缺省和非法值按不等待处理。反向代理的读超时必须大于该等待时间
// @Description （Nginx 默认 proxy_read_timeout 为 60 秒）。Agent 执行完一个即时任务后会连续清空可领取队列。
// @Tags Agent 上报
// @Produce json
// @Param wait query int false "长轮询等待秒数，上限 55；不带该参数时立即返回" example(30)
// @Success 200 {object} agentTaskResponse "领取到的任务，或 task 为 null"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 500 {object} apiError "无法领取任务"
// @Security AgentBearer
// @Router /api/agent/tasks/next [get]
func (s *Server) claimAgentTask(c *gin.Context) {
	ctx := c.Request.Context()
	nodeID, err := s.store.AgentNode(ctx, bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	wakes := s.agentTaskWakes()
	deadline := time.Now().Add(agentTaskWait(c.Query("wait")))
	// woken 记录本次请求曾被唤醒：唤醒来自即时任务入队或证书文件读取等事件。
	// 被唤醒后重新查询仍无任务时立即返回空结果（带 wake 标记），让 Agent 有机会
	// 拉取文件读取请求；否则唤醒信号会被吞掉，文件请求只能等到长轮询超时才被处理。
	woken := false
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
			// ssl.*/acme.* 载荷中的敏感值（DNS 凭据、EAB）不落库，领取时注入。
			s.injectSSLTaskSecrets(ctx, nodeID, task)
			c.JSON(http.StatusOK, gin.H{"task": task})
			return
		}
		if woken {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusOK, gin.H{"task": nil, "wake": true})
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
			woken = true
		case <-time.After(remaining):
		}
		wakes.unsubscribe(nodeID, wake)
	}
}

// 单次日志块上限 64 KiB，数据库侧还会限制任务日志总量。
//
// @Summary Agent 追加任务日志
// @Description Agent 在执行过程中增量追加输出日志；单次日志块上限 64 KiB，任务日志总量另有数据库侧上限。
// @Description 只有处于 running 状态、且属于凭据所属节点的任务可以追加日志。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param taskID path string true "任务 ID"
// @Param body body agentTaskLogRequest true "本次追加的日志内容"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体格式错误，或日志块超过 64 KiB"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 404 {object} apiError "任务不存在或不属于该节点"
// @Failure 409 {object} apiError "任务未处于运行中"
// @Failure 500 {object} apiError "无法追加任务日志"
// @Security AgentBearer
// @Router /api/agent/tasks/{taskID}/log [put]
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

// revokeAgentCredential 撤销节点凭据，使其无法继续心跳、领取任务和建立终端连接。
//
// @Summary 撤销 Agent 节点凭据
// @Description 撤销后该节点的心跳、任务领取和终端连接都会返回 401，控制中心同时结束该节点的终端会话。
// @Description 节点记录和已保存的指标不会被删除。需要管理员会话。
// @Tags Agent 接入
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} apiStatus "已撤销，status 为 revoked"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法撤销节点凭据"
// @Router /api/agents/{id}/credentials [delete]
func (s *Server) revokeAgentCredential(c *gin.Context) {
	if err := s.store.RevokeAgent(c.Request.Context(), c.Param("id")); err != nil {
		s.logger.Error("revoke agent credential", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not revoke credential"})
		return
	}
	s.closeNodeTerminal(c.Param("id"), "credential_revoked")
	s.closeNodeFiles(c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"status": "revoked"})
}
