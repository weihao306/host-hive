// 本文件是测试发送的编排：已保存的配置从该节点自己的数据库读取（密码在
// 该节点解密），请求中出现且合法的字段临时覆盖同名保存值；发送失败与成功
// 都写入该节点的测试记录（未保存配置的临时测试不写记录）。本机节点由控制
// 中心直接提交 SMTP；Agent 节点把测试输入原样交给 pull channel，在目标节点
// 上完成同样的解析、发送与记录。
package alertemail

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

// TestEmail 向邮件服务器提交一封测试邮件。
//
// @Description mode config_id 时读取该节点已保存的配置（含本地密码），请求中出现的非空字段临时覆盖同名保存值，成功与失败都在该节点写一条测试记录；config_id 为空时使用请求参数直接发送（用于尚未保存的新配置，不写记录）。不要求配置处于启用状态。本机节点由控制中心直接提交 SMTP（单次提交上限 15 秒）；Agent 节点在目标节点上执行同样流程，未响应返回 504。写请求要求同源 Origin。需要管理员会话。
//
// @Summary 测试告警邮件发送
// @Tags 告警邮件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body types.AlertEmailTestInput true "测试目标：config_id 或临时参数"
// @Success 200 {object} types.AlertEmailTestStatus "发送成功与结果说明"
// @Failure 400 {object} apiError "请求格式或发送参数无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点或已保存配置不存在"
// @Failure 500 {object} apiError "无法读取配置或写入记录"
// @Failure 502 {object} apiError "SMTP 提交失败或该节点报告失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails/test [post]
func (s *Handler) TestEmail(c *gin.Context) {
	if !requireSameOrigin(c) {
		return
	}
	node, ok := s.alertNode(c, c.Param("id"))
	if !ok {
		return
	}
	var input types.AlertEmailTestInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if node.ConnectionType != "local" {
		// 已保存配置的密码在该节点解密，Agent 在本地完成发送与记录。
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind: types.AgentAlertEmailTest,
			Test: &input,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		c.JSON(http.StatusOK, types.AlertEmailTestStatus{Status: "ok", Message: result.Message})
		return
	}

	target, name, err := s.resolveLocalTestTarget(c, node, input)
	if err != nil {
		return // resolveLocalTestTarget 已经写出响应
	}
	subject := email.TestSubject(name)
	body := email.TestBody(fmt.Sprintf("%s（%s）", node.Hostname, node.ID), name, target, time.Now())
	if err := s.sendTest(c.Request.Context(), target, subject, body); err != nil {
		s.recordAlertTest(c, node.ID, input.ConfigID, name, target, err)
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	s.recordAlertTest(c, node.ID, input.ConfigID, name, target, nil)
	message := email.Summary(target)
	c.JSON(http.StatusOK, types.AlertEmailTestStatus{Status: "ok", Message: message})
}

// resolveLocalTestTarget 解析本机测试的发送目标与记录名称：config_id 为空
// 时校验请求参数；非空时读取已保存配置并应用覆盖（Password 为空用保存的
// 密码）。解析失败时已经写出响应。
func (s *Handler) resolveLocalTestTarget(c *gin.Context, node types.Node, input types.AlertEmailTestInput) (email.Target, string, error) {
	if input.ConfigID == "" {
		target, err := targetFromInput(input.AlertEmailInput)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return email.Target{}, "", errAlreadyWritten{}
		}
		name := strings.TrimSpace(input.Name)
		if name == "" {
			name = "未保存配置"
		}
		return target, name, nil
	}
	saved, password, err := s.store.GetAlertEmail(c.Request.Context(), node.ID, input.ConfigID)
	if errors.Is(err, storage.ErrAlertEmailNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "邮件配置不存在"})
		return email.Target{}, "", errAlreadyWritten{}
	}
	if err != nil {
		s.logger.Error("get alert email for test failed", "node_id", node.ID, "config_id", input.ConfigID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取邮件配置"})
		return email.Target{}, "", errAlreadyWritten{}
	}
	target, err := mergeTestInput(saved, password, input)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return email.Target{}, "", errAlreadyWritten{}
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		name = saved.Name
	}
	return target, name, nil
}

// mergeTestInput 以已保存的配置为底，用测试请求中出现的非空字段覆盖，得到
// 本次测试的发送参数；随后按同一规则校验。
func mergeTestInput(saved types.AlertEmail, savedPassword string, in types.AlertEmailTestInput) (email.Target, error) {
	// 复用配置解析的归一化与校验：把保存值与覆盖值合并成一份输入。
	input := types.AlertEmailInput{
		Name:     saved.Name,
		SMTPHost: saved.SMTPHost,
		SMTPPort: saved.SMTPPort,
		Security: saved.Security,
		Username: saved.Username,
		Password: savedPassword,
		From:     saved.From,
		To:       saved.To,
	}
	if host := strings.TrimSpace(in.SMTPHost); host != "" {
		input.SMTPHost = host
	}
	if in.SMTPPort != 0 {
		input.SMTPPort = in.SMTPPort
	}
	if security := strings.ToLower(strings.TrimSpace(in.Security)); security != "" {
		input.Security = security
	}
	if username := strings.TrimSpace(in.Username); username != "" {
		input.Username = username
	}
	if from := strings.TrimSpace(in.From); from != "" {
		input.From = from
	}
	if to := strings.TrimSpace(in.To); to != "" {
		input.To = to
	}
	if password := in.Password; password != "" {
		input.Password = password
	}
	return targetFromInput(input)
}

// recordAlertTest 把一次测试发送写进该节点的通知日志（成功与失败都记录，
// 未保存配置的直接发送同样记录，config_id 留空）。日志是展示用审计，写入
// 失败只记日志，不影响测试发送本身的响应。
func (s *Handler) recordAlertTest(c *gin.Context, nodeID, configID, configName string, target email.Target, sendErr error) {
	entry := types.AlertNotificationInput{
		Event:      types.AlertEventTest,
		EventLabel: types.AlertEventTestLabel,
		ConfigID:   configID,
		ConfigName: configName,
		Recipients: strings.Join(target.To, ", "),
		Object:     configName,
		Attempts:   1,
		Success:    sendErr == nil,
	}
	if sendErr != nil {
		entry.Detail = sendErr.Error()
	} else {
		entry.Summary = email.Summary(target)
	}
	if err := s.store.RecordAlertNotification(c.Request.Context(), nodeID, entry); err != nil {
		s.logger.Warn("record alert notification failed", "node_id", nodeID, "config_id", configID, "error", err)
	}
}

// errAlreadyWritten 表示响应已经写出，调用方只需返回。
type errAlreadyWritten struct{}

func (errAlreadyWritten) Error() string { return "response written" }
