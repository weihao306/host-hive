// Package ssh 提供节点级 SSH 管理 API：服务状态、生效配置、账号与公钥、
// 登录日志，以及受支持的独立操作（服务启动、公钥导入/移除）。基本设置只读。
// 本机节点由控制中心直接调用 internal/system/ssh，Agent 节点通过
// GET/PUT /api/agent/ssh 的 pull channel 在目标节点执行。
package ssh

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/pending"
	"host-hive/internal/server/respond"
	"host-hive/internal/server/schema"
	systemssh "host-hive/internal/system/ssh"
	"host-hive/pkg/types"
)

// apiError 与 apiStatus 是 swagger 文档中错误与状态响应的共享模型别名。
type apiError = schema.ApiError   // @name server.apiError
type apiStatus = schema.ApiStatus // @name server.apiStatus

// Store 是本功能使用的窄存储接口：SSH 不落控制中心数据库，只需要查节点与
// 解析 Agent 凭据。
type Store interface {
	GetNode(ctx context.Context, id string) (types.Node, error)
	AgentNode(ctx context.Context, token string) (string, error)
}

// Handler 提供 SSH 的控制台 API 与 Agent pull channel。ssh 只存在于进程内存：
// 等待 Agent 回报的请求与监控、告警邮件通道同形，超时作废。
type Handler struct {
	store    Store
	logger   *slog.Logger
	wakeNode func(nodeID string)
	api      *systemssh.Client

	mu  sync.Mutex
	ssh *pending.Store[types.AgentSSHRequest, types.AgentSSHResult]
	// Wait 限制一次 pull channel 往返。
	Wait time.Duration
}

// maxAgentSSHBatch 是单次拉取/回报的请求列表长度上限（与防火墙、监控、证书文件、
// 告警邮件通道同形；超出的请求等待下一轮拉取）。
const maxAgentSSHBatch = 5

// New 把功能接到共享存储与 Agent 唤醒回调（agents.WakeNode）。
func New(store Store, logger *slog.Logger, wake func(nodeID string)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		store:    store,
		logger:   logger,
		wakeNode: wake,
		api:      systemssh.NewClient(),
		Wait:     pending.DefaultWait,
	}
}

// Register mounts routes on a console group protected by session authentication.
func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/ssh/status", s.GetStatus)
	r.GET("/nodes/:id/ssh/settings", s.GetSettings)
	r.GET("/nodes/:id/ssh/log-summary", s.GetLogSummary)
	r.GET("/nodes/:id/ssh/logs", s.GetLogs)
	r.GET("/nodes/:id/ssh/accounts", s.GetAccounts)
	r.GET("/nodes/:id/ssh/accounts/:account/keys", s.GetAccountKeys)
	r.POST("/nodes/:id/ssh/accounts/:account/keys", s.ImportKey)
	r.DELETE("/nodes/:id/ssh/accounts/:account/keys", s.RemoveKey)
	r.POST("/nodes/:id/ssh/service/start", s.StartService)
}

// apiFailure 是一条可直接写给客户端的错误（状态码与文案），由 pull channel
// 的失败路径产生。
type apiFailure struct {
	status int
	text   string
}

func (f *apiFailure) write(c *gin.Context) {
	respond.Error(c, f.status, f.text)
}

// sshRequests 返回内存中的请求登记簿（惰性创建）。
func (s *Handler) sshRequests() *pending.Store[types.AgentSSHRequest, types.AgentSSHResult] {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ssh == nil {
		s.ssh = pending.NewStore[types.AgentSSHRequest, types.AgentSSHResult](pending.Options[types.AgentSSHResult]{
			ListLimit: maxAgentSSHBatch,
			Claimed:   true,
			ResultID:  func(result types.AgentSSHResult) string { return result.ID },
			Wake:      s.wakeNode,
		})
	}
	return s.ssh
}

// Close 关闭登记簿，以「服务已退出」中断仍在等待 Agent 回报的控制台请求。
func (s *Handler) Close() {
	if s.ssh != nil {
		s.ssh.Close()
	}
}

// requestAgentSSH 下发一次 SSH 请求并等待回报。
func (s *Handler) requestAgentSSH(c *gin.Context, node types.Node, request types.AgentSSHRequest) (*types.AgentSSHResult, *apiFailure) {
	id, err := pending.NewID()
	if err != nil {
		return nil, &apiFailure{http.StatusInternalServerError, err.Error()}
	}
	request.ID = id
	result, err := s.sshRequests().Do(c.Request.Context(), node.ID, id, request, s.Wait)
	if err != nil {
		switch {
		case err == pending.ErrTimeout, err == pending.ErrCanceled:
			return nil, &apiFailure{http.StatusGatewayTimeout, err.Error()}
		case err == pending.ErrClosed:
			return nil, &apiFailure{http.StatusServiceUnavailable, err.Error()}
		default:
			return nil, &apiFailure{http.StatusInternalServerError, err.Error()}
		}
	}
	if !result.OK {
		code := result.Code
		switch code {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity,
			http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		default:
			code = http.StatusBadGateway
		}
		message := result.Error
		if message == "" {
			message = "该节点未能完成此操作"
		}
		return nil, &apiFailure{code, message}
	}
	return &result, nil
}

// writeSSHError 把节点侧错误写给客户端：SSHError 按其状态码返回，其余按 502。
func (s *Handler) writeSSHError(c *gin.Context, err error) {
	if _, ok := err.(*systemssh.SSHError); ok {
		respond.Error(c, systemssh.StatusCode(err), err.Error())
		return
	}
	s.logger.Error("ssh operation failed", "error", err)
	respond.Error(c, http.StatusBadGateway, err.Error())
}

// GetStatus 返回节点 sshd 服务状态。
//
// @Summary 节点 SSH 服务状态
// @Description 返回 sshd 运行状态、开机自启与实际监听地址（套接字探测）。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.SSHStatus "SSH 服务状态"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/ssh/status [get]
func (s *Handler) GetStatus(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		status, err := s.api.Status(c.Request.Context())
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		c.JSON(http.StatusOK, status)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "status"})
	if fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, result.Status)
}

// GetSettings 返回节点 sshd 当前生效配置（只读）。
//
// @Summary 节点 SSH 生效配置
// @Description 返回监听端口、密码登录、公钥登录与 root 登录策略（只读）。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.SSHSettings "生效配置"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/ssh/settings [get]
func (s *Handler) GetSettings(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		settings, err := s.api.Settings(c.Request.Context())
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		c.JSON(http.StatusOK, settings)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "settings"})
	if fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, result.Settings)
}

// GetLogSummary 返回最近 24 小时登录结果汇总。
//
// @Summary 最近 24 小时登录概览
// @Description 统计最近 24 小时 SSH 成功与失败登录次数。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.SSHLogSummary "登录概览"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/ssh/log-summary [get]
func (s *Handler) GetLogSummary(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		summary, err := s.api.LogSummary(c.Request.Context())
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		c.JSON(http.StatusOK, summary)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "log_summary"})
	if fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, result.Summary)
}

// GetLogs 返回登录日志。
//
// @Summary 登录日志
// @Description 按时间窗口、结果、账号和来源筛选登录日志（最近优先）。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param range query string false "时间窗口：24h/7d/30d，默认 24h"
// @Param result query string false "结果：all/success/failed，默认 all"
// @Param user query string false "账号精确匹配"
// @Param source query string false "来源 IP 包含匹配"
// @Param limit query int false "每页条数，默认 50，上限 200"
// @Param offset query int false "偏移量，默认 0"
// @Success 200 {array} types.SSHLog "登录日志"
// @Failure 400 {object} apiError "参数无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/ssh/logs [get]
func (s *Handler) GetLogs(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	rangeStr := c.DefaultQuery("range", "24h")
	result := c.DefaultQuery("result", "all")
	user := c.Query("user")
	source := c.Query("source")
	limit := atoiDefault(c.Query("limit"), 50)
	offset := atoiDefault(c.Query("offset"), 0)
	switch rangeStr {
	case "24h", "7d", "30d":
	default:
		respond.Error(c, http.StatusBadRequest, "range 必须为 24h、7d 或 30d")
		return
	}
	switch result {
	case "all", "success", "failed":
	default:
		respond.Error(c, http.StatusBadRequest, "result 必须为 all、success 或 failed")
		return
	}
	if limit <= 0 || limit > 200 {
		respond.Error(c, http.StatusBadRequest, "limit 必须为 1–200")
		return
	}
	if offset < 0 {
		respond.Error(c, http.StatusBadRequest, "offset 不能为负数")
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		logs, err := s.api.Logs(c.Request.Context(), rangeStr, result, user, source, limit, offset)
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		if logs == nil {
			logs = []types.SSHLog{}
		}
		c.JSON(http.StatusOK, logs)
		return
	}
	resultResp, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{
		Kind: "logs", Range: rangeStr, Result: result, User: user, Source: source, Limit: limit, Offset: offset,
	})
	if fail != nil {
		fail.write(c)
		return
	}
	if resultResp.Logs == nil {
		resultResp.Logs = []types.SSHLog{}
	}
	c.JSON(http.StatusOK, resultResp.Logs)
}

func atoiDefault(s string, def int) int {
	if s == "" {
		return def
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return def
	}
	return n
}

// GetAccounts 列出本地系统账号。
//
// @Summary 本地系统账号
// @Description 列出节点本地账号、登录限制、公钥数量与最近成功登录。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {array} types.SSHAccount "账号列表"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/ssh/accounts [get]
func (s *Handler) GetAccounts(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		accounts, err := s.api.Accounts(c.Request.Context())
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		if accounts == nil {
			accounts = []types.SSHAccount{}
		}
		c.JSON(http.StatusOK, accounts)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "accounts"})
	if fail != nil {
		fail.write(c)
		return
	}
	if result.Accounts == nil {
		result.Accounts = []types.SSHAccount{}
	}
	c.JSON(http.StatusOK, result.Accounts)
}

// GetAccountKeys 列出账号的公钥。
//
// @Summary 账号公钥
// @Description 列出账号 AuthorizedKeysFile 中的公钥（指纹、类型与备注）。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param account path string true "账号名"
// @Success 200 {array} types.SSHKey "公钥列表"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或账号不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/ssh/accounts/{account}/keys [get]
func (s *Handler) GetAccountKeys(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	account := c.Param("account")
	if node.ConnectionType != types.NodeConnectionAgent {
		keys, _, err := s.api.AccountKeys(c.Request.Context(), account)
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		if keys == nil {
			keys = []types.SSHKey{}
		}
		c.JSON(http.StatusOK, keys)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "account_keys", User: account})
	if fail != nil {
		fail.write(c)
		return
	}
	if result.Keys == nil {
		result.Keys = []types.SSHKey{}
	}
	c.JSON(http.StatusOK, result.Keys)
}

// ImportKey 向账号导入一条公钥。
//
// @Summary 导入公钥
// @Description 向账号的 AuthorizedKeysFile 追加一条公钥。写请求要求同源 Origin。需要管理员会话。
// @Tags SSH
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param account path string true "账号名"
// @Param body body importKeyRequest true "公钥文本"
// @Success 200 {object} types.SSHKey "导入的公钥"
// @Failure 400 {object} apiError "公钥格式无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点或账号不存在"
// @Failure 409 {object} apiError "公钥已存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或执行超时"
// @Router /api/nodes/{id}/ssh/accounts/{account}/keys [post]
func (s *Handler) ImportKey(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	var body importKeyRequest
	if !respond.ReadJSON(c, &body) {
		return
	}
	if body.Key == "" {
		respond.Error(c, http.StatusBadRequest, "请填写公钥")
		return
	}
	account := c.Param("account")
	if node.ConnectionType != types.NodeConnectionAgent {
		key, err := s.api.ImportKey(c.Request.Context(), account, body.Key)
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		c.JSON(http.StatusOK, key)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "import_key", User: account, Key: body.Key})
	if fail != nil {
		fail.write(c)
		return
	}
	if len(result.Keys) == 0 {
		respond.Error(c, http.StatusBadGateway, "节点未返回导入的公钥")
		return
	}
	c.JSON(http.StatusOK, result.Keys[0])
}

// RemoveKey 从账号移除一条公钥。
//
// @Summary 移除公钥
// @Description 按列表序号从账号的 AuthorizedKeysFile 移除一条公钥。写请求要求同源 Origin。需要管理员会话。
// @Tags SSH
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param account path string true "账号名"
// @Param body body removeKeyRequest true "公钥序号"
// @Success 200 {object} apiStatus "移除成功"
// @Failure 400 {object} apiError "序号无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点、账号或公钥不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或执行超时"
// @Router /api/nodes/{id}/ssh/accounts/{account}/keys [delete]
func (s *Handler) RemoveKey(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	var body removeKeyRequest
	if !respond.ReadJSON(c, &body) {
		return
	}
	if body.Index == nil {
		respond.Error(c, http.StatusBadRequest, "请填写公钥序号")
		return
	}
	if *body.Index < 0 {
		respond.Error(c, http.StatusBadRequest, "公钥序号不能为负数")
		return
	}
	account := c.Param("account")
	if node.ConnectionType != types.NodeConnectionAgent {
		if err := s.api.RemoveKey(c.Request.Context(), account, *body.Index); err != nil {
			s.writeSSHError(c, err)
			return
		}
		c.JSON(http.StatusOK, apiStatus{Status: "ok"})
		return
	}
	if _, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "remove_key", User: account, Index: *body.Index}); fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, apiStatus{Status: "ok"})
}

// StartService 启动已停止的 sshd 服务。
//
// @Summary 启动 SSH 服务
// @Description 启动已停止的 sshd 服务，不修改开机自启。写请求要求同源 Origin。需要管理员会话。
// @Tags SSH
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.SSHStatus "启动后的状态"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "服务已在运行"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 503 {object} apiError "sshd 未安装或不可用"
// @Router /api/nodes/{id}/ssh/service/start [post]
func (s *Handler) StartService(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		status, err := s.api.Start(c.Request.Context())
		if err != nil {
			s.writeSSHError(c, err)
			return
		}
		c.JSON(http.StatusOK, status)
		return
	}
	result, fail := s.requestAgentSSH(c, node, types.AgentSSHRequest{Kind: "start"})
	if fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, result.Status)
}

type importKeyRequest struct {
	Key string `json:"key" binding:"required"`
}

type removeKeyRequest struct {
	Index *int `json:"index"`
}

var _ = time.Now
