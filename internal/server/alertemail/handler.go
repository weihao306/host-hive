// Package alertemail owns the console node-level alert email API: SMTP
// destination configurations per node, the collection switches, test sends, and
// the notification log. 告警邮件按节点独立配置并由该节点自行发出。邮件配置与
// 通知日志保存在节点自己的 SQLite 数据库中：本机节点即控制中心主库，由控制台
// 直接读写；Agent 节点即该节点的本地数据库，其配置读写、测试发送与日志查询
// 全部通过 GET/PUT /api/agent/alert-emails 的 pull channel 在目标节点上执行，
// 控制中心不保存任何副本（与监控历史的节点本地库约定一致）。开关是唯一例外：
// 预留开关只保存在控制中心，目前不影响手动测试。
package alertemail

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

// apiError 与 apiStatus 是 swagger 文档中错误与状态响应的共享模型别名。
type apiError = schema.ApiError   // @name server.apiError
type apiStatus = schema.ApiStatus // @name server.apiStatus

// Store 是本功能使用的窄存储接口，与监控功能的 Store 约定一致。对控制中心
// 它是主数据库（本机节点的数据）；Agent 进程用同一接口读写该节点自己的数据库。
type Store interface {
	GetNode(ctx context.Context, id string) (types.Node, error)
	AgentNode(ctx context.Context, token string) (string, error)
	GetAlertEmailSettings(ctx context.Context, nodeID string) (types.AlertEmailSettings, error)
	SetAlertEmailSettings(ctx context.Context, nodeID string, enabled, pushEnabled bool) (types.AlertEmailSettings, error)
	ListAlertEmails(ctx context.Context, nodeID string) ([]types.AlertEmail, error)
	GetAlertEmail(ctx context.Context, nodeID, id string) (types.AlertEmail, string, error)
	CreateAlertEmail(ctx context.Context, nodeID string, cfg types.AlertEmailInput, password string) (types.AlertEmail, error)
	UpdateAlertEmail(ctx context.Context, nodeID, id string, cfg types.AlertEmailInput, password string) (types.AlertEmail, error)
	DeleteAlertEmail(ctx context.Context, nodeID, id string) error
	RecordAlertNotification(ctx context.Context, nodeID string, entry types.AlertNotificationInput) error
	ListAlertNotifications(ctx context.Context, nodeID string, filter storage.AlertNotificationFilter) (types.AlertNotificationList, error)
	GetAlertNotification(ctx context.Context, nodeID, id string) (types.AlertNotification, error)
	ListAlertEmailTests(ctx context.Context, nodeID, configID string) ([]types.AlertEmailTestLog, error)
}

// sendTestFunc 抽象一次带主题与正文的 SMTP 提交，便于处理器测试注入；
// 默认实现直接使用 pkg/email。
type sendTestFunc func(ctx context.Context, target email.Target, subject, body string) error

// Handler 提供告警邮件的页面 API 与 Agent pull channel。alerts 只存在于进程
// 内存：等待 Agent 回报的请求与证书文件、监控通道同形，超时作废。
type Handler struct {
	store    Store
	logger   *slog.Logger
	wakeNode func(nodeID string)
	sendTest sendTestFunc

	alertMu sync.Mutex
	alerts  map[string]*agentAlertEmailRequest
	// Wait 限制一次 pull channel 往返（测试发送在目标节点上最长 15 秒）；
	// 测试与部署可调短。
	Wait time.Duration
}

// New wires the feature to the shared store and the Agent wake callback
// (agents.WakeNode in initFeatures, same as monitoring uses).
func New(store Store, logger *slog.Logger, wake func(nodeID string)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		store:    store,
		logger:   logger,
		wakeNode: wake,
		sendTest: func(ctx context.Context, target email.Target, subject, body string) error {
			return email.Send(ctx, target, subject, body)
		},
	}
}

// Register mounts routes on a console group protected by session authentication.
func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/alert-emails/settings", s.GetSettings)
	r.PUT("/nodes/:id/alert-emails/settings", s.UpdateSettings)
	r.GET("/nodes/:id/alert-emails", s.ListEmails)
	r.POST("/nodes/:id/alert-emails", s.CreateEmail)
	r.POST("/nodes/:id/alert-emails/test", s.TestEmail)
	r.GET("/nodes/:id/alert-emails/notifications", s.ListNotifications)
	r.GET("/nodes/:id/alert-emails/notifications/:logID", s.GetNotification)
	r.GET("/nodes/:id/alert-emails/:configID/tests", s.ListTests)
	r.PUT("/nodes/:id/alert-emails/:configID", s.UpdateEmail)
	r.DELETE("/nodes/:id/alert-emails/:configID", s.DeleteEmail)
}

// alertNode 读取目标节点，未知 id 返回 404。
func (s *Handler) alertNode(c *gin.Context, id string) (types.Node, bool) {
	node, err := s.store.GetNode(c.Request.Context(), id)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return types.Node{}, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return types.Node{}, false
	}
	return node, true
}

// GetSettings 返回节点告警邮件开关。
//
// @Summary 告警邮件节点开关
// @Description 返回控制中心保存的预留开关。未保存过时默认 enabled 为 true、push_enabled 为 false、updated_at 为空。自动告警与主动推送尚未接入，手动测试不受这些开关影响。需要管理员会话。
// @Tags 告警邮件
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.AlertEmailSettings "当前开关"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取开关"
// @Router /api/nodes/{id}/alert-emails/settings [get]
func (s *Handler) GetSettings(c *gin.Context) {
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.store.GetAlertEmailSettings(c.Request.Context(), node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取告警邮件开关"})
		return
	}
	c.JSON(http.StatusOK, settings)
}

// UpdateSettings 保存节点告警邮件开关。
//
// @Summary 保存告警邮件节点开关
// @Description 在控制中心保存预留的 enabled 和 push_enabled 开关，两个字段都必须出现。当前仅保存设置，手动测试不受影响。写请求要求同源 Origin。需要管理员会话。
// @Tags 告警邮件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body types.AlertEmailSettingsInput true "开关状态"
// @Success 200 {object} types.AlertEmailSettings "已保存的开关"
// @Failure 400 {object} apiError "请求格式无效或字段缺失"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法保存开关"
// @Router /api/nodes/{id}/alert-emails/settings [put]
func (s *Handler) UpdateSettings(c *gin.Context) {
	if !requireSameOrigin(c) {
		return
	}
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	var input types.AlertEmailSettingsInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if input.Enabled == nil || input.PushEnabled == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "enabled 与 push_enabled 都必须提供"})
		return
	}
	settings, err := s.store.SetAlertEmailSettings(c.Request.Context(), node.ID, *input.Enabled, *input.PushEnabled)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存告警邮件开关"})
		return
	}
	c.JSON(http.StatusOK, settings)
}

// requireSameOrigin 是写请求的同源检查，失败时直接给出 403。
func requireSameOrigin(c *gin.Context) bool {
	if httpguard.SameOrigin(c) {
		return true
	}
	c.JSON(http.StatusForbidden, gin.H{"error": "请求来源不一致"})
	return false
}

// splitRecipients 拆分逗号分隔的收件人列表，去除空白项。
func splitRecipients(raw string) []string {
	parts := strings.Split(raw, ",")
	recipients := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			recipients = append(recipients, value)
		}
	}
	return recipients
}
