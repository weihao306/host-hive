// 本文件是节点告警邮件的通知日志查询：一次发送（无论成功失败）一行，新的在前，
// 按节点保留最近 30 天。日志保存在该节点自己的 SQLite 数据库里——本机节点即
// 控制中心主库，直接读取；Agent 节点即该节点的本地库，查询通过 pull channel
// 在目标节点上执行，控制中心不留副本（与邮件配置、监控历史同一约定）。
//
// 时间窗口与分页在控制中心归一化后原样下发给 Agent 节点，两侧用同一份取值表
// （storage.AlertNotificationWindow），各自按本地时钟计算窗口起点。
package alertemail

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// 列表接口的关键词长度约束；分页取值来自 storage（AlertNotificationDefaultPageSize
// 与 AlertNotificationMaxPageSize），控制中心与 Agent 用同一份取值。
const maxNotificationSearchLength = 200

// parseNotificationQuery 读取并归一化列表的筛选参数。range 为空取默认窗口；
// event、status、search、config_id、page、page_size 非法时返回错误，处理器
// 据此给出 400，避免一次写错的筛选被静默当成「查看全部」。
func parseNotificationQuery(c *gin.Context) (types.AlertNotificationQuery, error) {
	var query types.AlertNotificationQuery
	rawRange := strings.TrimSpace(c.Query("range"))
	if _, err := storage.AlertNotificationWindow(rawRange); err != nil {
		return query, err
	}
	if rawRange == "" {
		rawRange = storage.AlertNotificationDefaultRange
	}
	query.Range = rawRange

	event := strings.TrimSpace(c.Query("event"))
	if utf8.RuneCountInString(event) > storage.MaxNotificationEventLength {
		return query, errors.New("event 参数过长")
	}
	query.Event = event

	status := strings.TrimSpace(c.Query("status"))
	switch status {
	case "", types.AlertNotificationStatusSent, types.AlertNotificationStatusFailed:
		query.Status = status
	default:
		return query, errors.New("status 必须是 sent 或 failed")
	}

	search := strings.TrimSpace(c.Query("search"))
	if utf8.RuneCountInString(search) > maxNotificationSearchLength {
		return query, errors.New("搜索关键词最长 200 个字符")
	}
	query.Search = search

	configID := strings.TrimSpace(c.Query("config_id"))
	if utf8.RuneCountInString(configID) > storage.MaxNotificationConfigIDLength {
		return query, errors.New("config_id 参数过长")
	}
	query.ConfigID = configID

	page := 1
	if raw := strings.TrimSpace(c.Query("page")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			return query, errors.New("page 必须是 1 或更大的整数")
		}
		page = value
	}
	query.Page = page

	pageSize := storage.AlertNotificationDefaultPageSize
	if raw := strings.TrimSpace(c.Query("page_size")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > storage.AlertNotificationMaxPageSize {
			return query, errors.New("page_size 必须是 1 到 100 的整数")
		}
		pageSize = value
	}
	query.PageSize = pageSize
	return query, nil
}

// notificationFilter 把归一化后的查询换算成存储层的筛选条件，窗口起点用本地时钟
// 计算；Agent 节点收到同一个查询后在自己的库上做同样的换算。
func notificationFilter(query types.AlertNotificationQuery) (storage.AlertNotificationFilter, error) {
	window, err := storage.AlertNotificationWindow(query.Range)
	if err != nil {
		return storage.AlertNotificationFilter{}, err
	}
	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 {
		pageSize = storage.AlertNotificationDefaultPageSize
	}
	return storage.AlertNotificationFilter{
		Since:    time.Now().UTC().Add(-window),
		Event:    query.Event,
		Status:   query.Status,
		Query:    query.Search,
		ConfigID: query.ConfigID,
		Offset:   (page - 1) * pageSize,
		Limit:    pageSize,
	}, nil
}

// notificationList 补齐 Agent 回报中可能缺失的数组字段，保证响应里 logs 和
// events 始终是数组而不是 null。
func notificationList(list *types.AlertNotificationList) types.AlertNotificationList {
	result := types.AlertNotificationList{
		Logs:          []types.AlertNotification{},
		Events:        []types.AlertNotificationOption{},
		RetentionDays: storage.AlertNotificationRetention(),
	}
	if list != nil {
		result.Logs = nonNil(list.Logs)
		result.Events = nonNil(list.Events)
		result.Total = list.Total
		result.Page = list.Page
		result.PageSize = list.PageSize
		if list.RetentionDays > 0 {
			result.RetentionDays = list.RetentionDays
		}
	}
	return result
}

// ListNotifications 按时间窗口、事件、发送结果和关键词检索通知日志。
//
// @Summary 告警通知日志
// @Description 按时间窗口、事件、发送结果和关键词检索该节点的告警邮件发送记录，新的在前分页返回；同时返回保留窗口内出现过的事件选项供筛选下拉使用。range 取 24h、7d、30d（缺省 7d），status 取 sent 或 failed，config_id 只看某个邮件配置的发送记录，search 匹配事件名称、收件人、说明和摘要。日志保存在节点自己的数据库中：本机节点直接读取主库；Agent 节点通过 pull channel 在该节点上查询，未响应返回 504。非法筛选返回 400。需要管理员会话。
// @Tags 告警邮件
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param range query string false "时间窗口：24h、7d、30d，缺省 7d"
// @Param event query string false "事件代码，缺省表示全部事件"
// @Param status query string false "发送结果：sent 或 failed"
// @Param search query string false "关键词，匹配事件名称、收件人、说明和摘要"
// @Param config_id query string false "邮件配置 ID，只看该配置的发送记录"
// @Param page query integer false "页码，从 1 开始，缺省 1"
// @Param page_size query integer false "每页条数，1 到 100，缺省 25"
// @Success 200 {object} types.AlertNotificationList "通知日志、命中总数与事件选项"
// @Failure 400 {object} apiError "筛选参数无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取通知日志"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails/notifications [get]
func (s *Handler) ListNotifications(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	query, err := parseNotificationQuery(c)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	if node.ConnectionType != types.NodeConnectionLocal {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind: types.AgentAlertEmailNotifications,
			List: &query,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		list := notificationList(result.Notifications)
		list.Page, list.PageSize = query.Page, query.PageSize
		c.JSON(http.StatusOK, list)
		return
	}
	filter, err := notificationFilter(query)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	list, err := s.store.ListAlertNotifications(c.Request.Context(), node.ID, filter)
	if err != nil {
		s.logger.Error("list alert notifications failed", "node_id", node.ID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取通知日志")
		return
	}
	list.Page = query.Page
	list.PageSize = query.PageSize
	c.JSON(http.StatusOK, notificationList(&list))
}

// GetNotification 返回单条通知日志的发送详情。
//
// @Summary 告警通知详情
// @Description 返回一条通知日志的完整发送详情：通知事件、触发对象与触发时间、邮件配置与收件人、尝试次数、发送状态、失败原因或结果说明、通知内容摘要。记录保存在该节点自己的数据库中；Agent 节点通过 pull channel 在该节点上读取，未响应返回 504。记录不存在返回 404。需要管理员会话。
// @Tags 告警邮件
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param logID path string true "通知日志编号"
// @Success 200 {object} types.AlertNotification "通知日志详情"
// @Failure 400 {object} apiError "编号为空"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或记录不存在"
// @Failure 500 {object} apiError "无法读取通知日志"
// @Failure 502 {object} apiError "该节点报告执行失败"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/alert-emails/notifications/{logID} [get]
func (s *Handler) GetNotification(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	logID := strings.TrimSpace(c.Param("logID"))
	if logID == "" {
		respond.Error(c, http.StatusBadRequest, "缺少记录编号")
		return
	}
	if node.ConnectionType != types.NodeConnectionLocal {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind:           types.AgentAlertEmailNotification,
			NotificationID: logID,
		})
		if failure != nil {
			failure.write(c)
			return
		}
		if result.Notification == nil {
			respond.Error(c, http.StatusNotFound, "通知日志不存在")
			return
		}
		c.JSON(http.StatusOK, result.Notification)
		return
	}
	record, err := s.store.GetAlertNotification(c.Request.Context(), node.ID, logID)
	if errors.Is(err, storage.ErrAlertNotificationNotFound) {
		respond.Error(c, http.StatusNotFound, "通知日志不存在")
		return
	}
	if err != nil {
		s.logger.Error("get alert notification failed", "node_id", node.ID, "log_id", logID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取通知日志")
		return
	}
	c.JSON(http.StatusOK, record)
}

// ListTests 保留配置页的测试历史接口，兼容仍使用 logs 请求的旧版 Agent。
//
// @Summary 邮件配置最近的测试记录
// @Description 返回当前节点指定配置的最近 10 条测试记录，新记录在前。兼容新版与旧版 Agent。需要管理员会话。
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
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	configID := c.Param("configID")
	if node.ConnectionType != types.NodeConnectionLocal {
		result, failure := s.requestAgentAlertEmail(c, node, types.AgentAlertEmailRequest{
			Kind: types.AgentAlertEmailLogs, ConfigID: configID,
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
		respond.Error(c, http.StatusInternalServerError, "无法读取测试记录")
		return
	}
	c.JSON(http.StatusOK, nonNil(logs))
}
