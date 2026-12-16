// 本文件是测试发送的编排：已保存的配置从该节点自己的数据库读取（密码在
// 该节点解密），请求中出现且合法的字段临时覆盖同名保存值；发送失败与成功
// 都写入该节点的测试记录（未保存配置的临时测试不写记录）。本机节点由控制
// 中心直接提交 SMTP；Agent 节点把测试输入原样交给 pull channel，在目标节点
// 上完成同样的解析、发送与记录。解析、生成邮件与记录条目的规则只有一份，
// 在 pkg/email 的 alerttest.go。
package alertemail

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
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
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	var input types.AlertEmailTestInput
	if !respond.ReadJSON(c, &input) {
		return
	}
	if node.ConnectionType != types.NodeConnectionLocal {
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
	message, err := email.RunTest(c.Request.Context(), s.sendTest, target, email.NodeDescription(node.Hostname, node.ID), name)
	s.recordAlertTest(c, node.ID, input.ConfigID, name, target, err)
	if err != nil {
		respond.Error(c, http.StatusBadGateway, err.Error())
		return
	}
	c.JSON(http.StatusOK, types.AlertEmailTestStatus{Status: "ok", Message: message})
}

// resolveLocalTestTarget 解析本机测试的发送目标与记录名称：config_id 为空
// 时校验请求参数；非空时读取已保存配置并应用覆盖（Password 为空用保存的
// 密码）。解析失败时已经写出响应。
func (s *Handler) resolveLocalTestTarget(c *gin.Context, node types.Node, input types.AlertEmailTestInput) (email.Target, string, error) {
	if input.ConfigID == "" {
		target, err := email.TargetFromInput(input.AlertEmailInput)
		if err != nil {
			respond.Error(c, http.StatusBadRequest, err.Error())
			return email.Target{}, "", errAlreadyWritten{}
		}
		return target, email.TestConfigName(input, ""), nil
	}
	saved, password, err := s.store.GetAlertEmail(c.Request.Context(), node.ID, input.ConfigID)
	if errors.Is(err, storage.ErrAlertEmailNotFound) {
		respond.Error(c, http.StatusNotFound, "邮件配置不存在")
		return email.Target{}, "", errAlreadyWritten{}
	}
	if err != nil {
		s.logger.Error("get alert email for test failed", "node_id", node.ID, "config_id", input.ConfigID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取邮件配置")
		return email.Target{}, "", errAlreadyWritten{}
	}
	target, err := email.MergeTestOverrides(email.TargetFromSaved(saved, password), input)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return email.Target{}, "", errAlreadyWritten{}
	}
	return target, email.TestConfigName(input, saved.Name), nil
}

// recordAlertTest 记录已保存配置的测试发送结果；写入失败不影响测试响应。
func (s *Handler) recordAlertTest(c *gin.Context, nodeID, configID, configName string, target email.Target, sendErr error) {
	entry, ok := email.TestNotificationEntry(configID, configName, target, sendErr)
	if !ok {
		return
	}
	if err := s.store.RecordAlertNotification(c.Request.Context(), nodeID, entry); err != nil {
		s.logger.Warn("record alert notification failed", "node_id", nodeID, "config_id", configID, "error", err)
	}
}

// errAlreadyWritten 表示响应已经写出，调用方只需返回。
type errAlreadyWritten struct{}

func (errAlreadyWritten) Error() string { return "response written" }
