// 本文件是邮件配置的增删改查。配置行保存在节点自己的 SQLite 数据库中：
// 本机节点直接读写控制中心主库；Agent 节点的每次读写都通过 pull channel 在
// 该节点上执行，控制中心不保存副本，Agent 未响应时以 504 说明稍后重试。
package alertemail

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

// 配置字段长度上限：名称、密码。
const (
	maxConfigNameLength = 64
	maxPasswordLength   = 1024
)

func nonNil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

// ListEmails 返回该节点的全部邮件配置。
//
// @Summary 告警邮件配置列表
// @Description 返回该节点的全部 SMTP 邮件配置（不含密码）。配置保存在节点自己的数据库中：本机节点直接读取主库；Agent 节点通过 pull channel 在该节点上读取，未响应返回 504。最多 32 个，无配置时返回空列表。需要管理员会话。
// @Tags 告警邮件
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.AlertEmailList "配置列表"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取配置"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails [get]
func (s *Handler) ListEmails(c *gin.Context) {
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != "local" {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{Kind: types.AgentAlertEmailConfigs})
		if failure != nil {
			failure.write(c)
			return
		}
		c.JSON(http.StatusOK, types.AlertEmailList{Configs: nonNil(result.Configs)})
		return
	}
	configs, err := s.store.ListAlertEmails(c.Request.Context(), node.ID)
	if err != nil {
		s.logger.Error("list alert email configs failed", "node_id", node.ID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取邮件配置"})
		return
	}
	c.JSON(http.StatusOK, types.AlertEmailList{Configs: configs})
}

// CreateEmail 新建邮件配置。
//
// @Summary 新建告警邮件配置
// @Description 保存一份 SMTP 配置到该节点自己的数据库。名称必填最长 64 字符；地址与邮箱按格式校验，端口为空按加密方式取默认端口（TLS 465、STARTTLS 587、无加密 25）；enabled 缺失按启用；每节点最多 32 个配置。Agent 节点通过 pull channel 在该节点上创建（密码随请求在该节点加密保存），未响应返回 504。写请求要求同源 Origin。需要管理员会话。
// @Tags 告警邮件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body types.AlertEmailInput true "配置内容与密码"
// @Success 201 {object} types.AlertEmail "已创建的配置"
// @Failure 400 {object} apiError "请求格式或字段无效、配置数量已达上限"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法保存配置"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails [post]
func (s *Handler) CreateEmail(c *gin.Context) {
	if !requireSameOrigin(c) {
		return
	}
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := parseEmailInput(c)
	if !ok {
		return
	}
	if node.ConnectionType != "local" {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind:  types.AgentAlertEmailConfigCreate,
			Input: &input,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		c.JSON(http.StatusCreated, result.Config)
		return
	}
	config, err := s.store.CreateAlertEmail(c.Request.Context(), node.ID, input, input.Password)
	if err != nil {
		writeEmailSaveFailure(s, c, err, "无法保存邮件配置")
		return
	}
	c.JSON(http.StatusCreated, config)
}

// UpdateEmail 更新邮件配置。
//
// @Summary 更新告警邮件配置
// @Description 用请求内容覆盖该节点数据库中已保存的配置（保存语义与新建相同）。Password 为空表示保留该节点已保存的密码不变。配置不存在返回 404。Agent 节点通过 pull channel 在该节点上执行，未响应返回 504。写请求要求同源 Origin。需要管理员会话。
// @Tags 告警邮件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param configID path string true "配置 ID"
// @Param body body types.AlertEmailInput true "配置内容与密码"
// @Success 200 {object} types.AlertEmail "已更新的配置"
// @Failure 400 {object} apiError "请求格式或字段无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点或配置不存在"
// @Failure 500 {object} apiError "无法保存配置"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails/{configID} [put]
func (s *Handler) UpdateEmail(c *gin.Context) {
	if !requireSameOrigin(c) {
		return
	}
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := parseEmailInput(c)
	if !ok {
		return
	}
	configID := c.Param("configID")
	if node.ConnectionType != "local" {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind:     types.AgentAlertEmailConfigUpdate,
			ConfigID: configID,
			Input:    &input,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		c.JSON(http.StatusOK, result.Config)
		return
	}
	config, err := s.store.UpdateAlertEmail(c.Request.Context(), node.ID, configID, input, input.Password)
	if err != nil {
		writeEmailSaveFailure(s, c, err, "无法保存邮件配置")
		return
	}
	c.JSON(http.StatusOK, config)
}

// DeleteEmail 删除邮件配置。
//
// @Summary 删除告警邮件配置
// @Description 在该节点自己的数据库中删除配置并一并删除其测试记录。配置不存在返回 404。Agent 节点通过 pull channel 在该节点上执行，未响应返回 504（该节点上可能已删除，重试删除仍是 404，安全）。写请求要求同源 Origin。需要管理员会话。
// @Tags 告警邮件
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param configID path string true "配置 ID"
// @Success 204 "已删除"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点或配置不存在"
// @Failure 500 {object} apiError "无法删除配置"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails/{configID} [delete]
func (s *Handler) DeleteEmail(c *gin.Context) {
	if !requireSameOrigin(c) {
		return
	}
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	configID := c.Param("configID")
	if node.ConnectionType != "local" {
		_, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind:     types.AgentAlertEmailConfigDelete,
			ConfigID: configID,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		c.Status(http.StatusNoContent)
		return
	}
	if err := s.store.DeleteAlertEmail(c.Request.Context(), node.ID, configID); err != nil {
		if errors.Is(err, storage.ErrAlertEmailNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "邮件配置不存在"})
			return
		}
		s.logger.Error("delete alert email config failed", "node_id", node.ID, "config_id", configID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法删除邮件配置"})
		return
	}
	c.Status(http.StatusNoContent)
}

// ListTests 返回某个配置的最近测试发送记录。
//
// @Summary 测试发送记录
// @Description 返回该配置最近的测试发送记录（最多 10 次，新在前）。记录保存在该节点自己的数据库中；Agent 节点通过 pull channel 读取，未响应返回 504。需要管理员会话。
// @Tags 告警邮件
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param configID path string true "配置 ID"
// @Success 200 {array} types.AlertEmailTestLog "测试记录（可为空数组）"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取测试记录"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails/{configID}/tests [get]
func (s *Handler) ListTests(c *gin.Context) {
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	configID := c.Param("configID")
	if node.ConnectionType != "local" {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind:     types.AgentAlertEmailLogs,
			ConfigID: configID,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		c.JSON(http.StatusOK, nonNil(result.Tests))
		return
	}
	logs, err := s.store.ListAlertEmailTests(c.Request.Context(), node.ID, configID)
	if err != nil {
		s.logger.Error("list alert email tests failed", "node_id", node.ID, "config_id", configID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取测试记录"})
		return
	}
	c.JSON(http.StatusOK, logs)
}

// parseEmailInput 读取并校验配置输入，失败时直接给出 400。返回的 input 已
// 归一化：端口与加密方式填充默认值，收件人拆分为列表，地址去除首尾空白。
func parseEmailInput(c *gin.Context) (types.AlertEmailInput, bool) {
	var input types.AlertEmailInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return types.AlertEmailInput{}, false
	}
	normalized, err := normalizeEmailInput(input)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return types.AlertEmailInput{}, false
	}
	return normalized, true
}

// normalizeEmailInput 校验并归一化配置输入，错误信息面向控制台直接展示。
// 发送参数复用 pkg/email 的校验（与 Agent 端同一实现）；收件人列表以逗号
// 分隔的规范形式回写，便于直接存入节点数据库。
func normalizeEmailInput(in types.AlertEmailInput) (types.AlertEmailInput, error) {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return types.AlertEmailInput{}, fmt.Errorf("配置名称不能为空")
	}
	if utf8.RuneCountInString(in.Name) > maxConfigNameLength {
		return types.AlertEmailInput{}, fmt.Errorf("配置名称最长 %d 个字符", maxConfigNameLength)
	}
	if len(in.Password) > maxPasswordLength {
		return types.AlertEmailInput{}, fmt.Errorf("密码长度超出限制")
	}
	target, err := targetFromInput(in)
	if err != nil {
		return types.AlertEmailInput{}, err
	}
	in.SMTPHost = target.Host
	in.SMTPPort = target.Port
	in.Security = target.Security
	in.Username = target.Username
	in.From = target.From
	in.To = strings.Join(target.To, ", ")
	return in, nil
}

// targetFromInput 归一化发送参数：端口与加密为空时取默认值，收件人拆分。
func targetFromInput(in types.AlertEmailInput) (email.Target, error) {
	security := strings.ToLower(strings.TrimSpace(in.Security))
	if security == "" {
		security = email.SecurityTLS
	}
	port := in.SMTPPort
	if port == 0 {
		port = email.DefaultPort(security)
	}
	target := email.Target{
		Host:     strings.TrimSpace(in.SMTPHost),
		Port:     port,
		Security: security,
		Username: strings.TrimSpace(in.Username),
		Password: in.Password,
		From:     strings.TrimSpace(in.From),
		To:       splitRecipients(in.To),
	}
	if err := target.Validate(); err != nil {
		return email.Target{}, err
	}
	return target, nil
}

// writeEmailSaveFailure maps storage errors to the response: limit and missing
// config are input errors, anything else is a server failure with a log line.
func writeEmailSaveFailure(s *Handler, c *gin.Context, err error, fallback string) {
	switch {
	case errors.Is(err, storage.ErrAlertEmailLimit):
		c.JSON(http.StatusBadRequest, gin.H{"error": "邮件配置最多 32 个"})
	case errors.Is(err, storage.ErrAlertEmailNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "邮件配置不存在"})
	default:
		s.logger.Error(fallback, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fallback})
	}
}
