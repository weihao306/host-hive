package alertemail

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// notificationStub 返回一个带一条日志和事件选项的列表，并让 stub 记录调用。
func notificationStub(t *testing.T, router *stubStore) {
	t.Helper()
	created := time.Now().UTC()
	router.listResult = types.AlertNotificationList{
		Logs: []types.AlertNotification{{
			ID: "mail_1", Event: types.AlertEventTest, EventLabel: types.AlertEventTestLabel,
			ConfigID: "eml_1", ConfigName: "运维告警", Recipients: "ops@example.com",
			TriggeredAt: created, Attempts: 1, Status: types.AlertNotificationStatusFailed,
			Detail: "连接 smtp.example.com:465 超时", CreatedAt: created,
		}},
		Total:         7,
		PageSize:      5,
		RetentionDays: storage.AlertNotificationRetention(),
		Events:        []types.AlertNotificationOption{{Event: types.AlertEventTest, Label: types.AlertEventTestLabel, Count: 7}},
	}
}

// TestLocalNotificationListUsesNormalizedFilters 覆盖本机节点的列表路径：筛选参数
// 归一化成存储层条件（窗口按 range 计算、页码换算成偏移），响应里补上页码与
// 保留天数，并保证 logs/events 是数组。
func TestLocalNotificationListUsesNormalizedFilters(t *testing.T) {
	handler, router, _ := newChannelTest(t, 2*time.Second)
	notificationStub(t, handler.store.(*stubStore))

	recorder := consoleRequest(router, http.MethodGet,
		"/api/nodes/local/alert-emails/notifications?range=24h&status=failed&search=%E8%B6%85%E6%97%B6&event=test&page=2&page_size=5", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("list = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var list types.AlertNotificationList
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.Total != 7 || list.Page != 2 || list.PageSize != 5 {
		t.Fatalf("list meta = %+v, want the requested page echoed", list)
	}
	if list.RetentionDays != storage.AlertNotificationRetention() {
		t.Fatalf("retention_days = %d, want the shared retention value", list.RetentionDays)
	}
	if len(list.Logs) != 1 || list.Logs[0].Status != types.AlertNotificationStatusFailed {
		t.Fatalf("logs = %+v, want the stored row", list.Logs)
	}
	calls := handler.store.(*stubStore).notificationCalls
	if len(calls) != 1 || calls[0].nodeID != "local" {
		t.Fatalf("store calls = %+v, want one read of the local node", calls)
	}
	filter := calls[0].filter
	if filter.Status != types.AlertNotificationStatusFailed || filter.Event != "test" || filter.Query != "超时" {
		t.Fatalf("filter = %+v, want the status, event and search filters", filter)
	}
	if filter.Offset != 5 || filter.Limit != 5 {
		t.Fatalf("paging = offset %d limit %d, want page 2 of 5 rows", filter.Offset, filter.Limit)
	}
	wantWindow := 24 * time.Hour
	if got := time.Now().UTC().Sub(filter.Since); got < wantWindow-time.Minute || got > wantWindow+time.Minute {
		t.Fatalf("window start = %v (%v ago), want about 24 h ago", filter.Since, got)
	}
}

// TestNotificationListRejectsInvalidFilters 覆盖筛选参数：写错的取值返回 400，
// 不静默当成「查看全部」。
func TestNotificationListRejectsInvalidFilters(t *testing.T) {
	handler, router, _ := newChannelTest(t, 2*time.Second)
	notificationStub(t, handler.store.(*stubStore))
	for _, query := range []string{
		"range=90d",
		"status=maybe",
		"page=0",
		"page=-3",
		"page_size=0",
		"page_size=101",
		"search=" + strings.Repeat("a", 201),
	} {
		recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/alert-emails/notifications?"+query, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("query %q = %d %s, want 400", query, recorder.Code, recorder.Body.String())
		}
	}
	// 默认窗口是 7d，且非法参数不会触达存储层。
	if calls := handler.store.(*stubStore).notificationCalls; len(calls) != 0 {
		t.Fatalf("store calls = %d, want none for invalid filters", len(calls))
	}
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/alert-emails/notifications", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("default list = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	calls := handler.store.(*stubStore).notificationCalls
	if len(calls) != 1 || calls[0].filter.Limit != 25 {
		t.Fatalf("store calls = %+v, want the default page size", calls)
	}
	if got := time.Now().UTC().Sub(calls[0].filter.Since); got < 7*24*time.Hour-time.Minute || got > 7*24*time.Hour+time.Minute {
		t.Fatalf("default window = %v ago, want 7 days", got)
	}
}

// TestLocalNotificationDetailStatusCodes 覆盖详情：存在返回 200，不存在返回 404，
// 节点不存在返回 404。
func TestLocalNotificationDetailStatusCodes(t *testing.T) {
	handler, router, _ := newChannelTest(t, 2*time.Second)
	stub := handler.store.(*stubStore)
	now := time.Now().UTC()
	stub.recordResult = types.AlertNotification{
		ID: "mail_1", Event: types.AlertEventTest, EventLabel: types.AlertEventTestLabel,
		ConfigID: "eml_1", ConfigName: "运维告警", Recipients: "ops@example.com, oncall@example.com",
		TriggeredAt: now, Attempts: 1, Status: types.AlertNotificationStatusFailed,
		Detail: "连接 smtp.example.com:465 超时。", CreatedAt: now,
	}

	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/alert-emails/notifications/mail_1", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("detail = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var record types.AlertNotification
	if err := json.Unmarshal(recorder.Body.Bytes(), &record); err != nil {
		t.Fatalf("decode detail: %v", err)
	}
	if record.ID != "mail_1" || record.Status != types.AlertNotificationStatusFailed || record.Detail == "" {
		t.Fatalf("detail = %+v, want the failure reason", record)
	}

	if got := consoleRequest(router, http.MethodGet, "/api/nodes/local/alert-emails/notifications/mail_missing", ""); got.Code != http.StatusNotFound {
		t.Fatalf("missing detail = %d %s, want 404", got.Code, got.Body.String())
	}
	if got := consoleRequest(router, http.MethodGet, "/api/nodes/agent_missing/alert-emails/notifications/mail_1", ""); got.Code != http.StatusNotFound {
		t.Fatalf("missing node = %d %s, want 404", got.Code, got.Body.String())
	}
}

// TestAgentNotificationQueriesRunOnTheNode 覆盖 Agent 节点：列表与详情都在目标节点
// 上执行，控制中心把自己的归一化查询原样下发、不读主库；节点回报的列表直接
// 写给控制台，回报「没有这条记录」时控制台返回 404。
func TestAgentNotificationQueriesRunOnTheNode(t *testing.T) {
	handler, router, woken := newChannelTest(t, 4*time.Second)
	notificationStub(t, handler.store.(*stubStore))

	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/alert-emails/notifications?range=24h&status=failed&page=2&page_size=5", "")
	awaitWake(t, woken, "agent_1")
	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	claimed := pulled.Requests[0]
	if claimed.Kind != types.AgentAlertEmailNotifications || claimed.List == nil {
		t.Fatalf("claimed request = %+v, want a notification list query", claimed)
	}
	if claimed.List.Range != "24h" || claimed.List.Status != "failed" || claimed.List.Page != 2 || claimed.List.PageSize != 5 {
		t.Fatalf("query = %+v, want the normalized query sent to the node", claimed.List)
	}
	reported := types.AlertNotificationList{
		Logs:          []types.AlertNotification{{ID: "mail_node", Event: types.AlertEventTest, EventLabel: types.AlertEventTestLabel, Status: types.AlertNotificationStatusSent, Summary: "SMTP 服务器已接受邮件"}},
		Total:         1,
		Events:        []types.AlertNotificationOption{{Event: types.AlertEventTest, Label: types.AlertEventTestLabel, Count: 1}},
		RetentionDays: storage.AlertNotificationRetention(),
	}
	if rec := agentReport(t, router, "node-token", types.AgentAlertEmailResult{ID: claimed.ID, Kind: claimed.Kind, OK: true, Notifications: &reported}); rec.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", rec.Code, rec.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusOK {
		t.Fatalf("list through agent = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var list types.AlertNotificationList
	if err := json.Unmarshal(recorder.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	if list.Total != 1 || list.Page != 2 || list.PageSize != 5 || len(list.Logs) != 1 || list.Logs[0].ID != "mail_node" {
		t.Fatalf("list = %+v, want the node's own rows", list)
	}
	if list.RetentionDays != storage.AlertNotificationRetention() {
		t.Fatalf("retention_days = %d, want the shared retention value", list.RetentionDays)
	}

	// 详情：节点说没有这条记录时，控制台返回 404，而不是空对象。
	detailDone := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/alert-emails/notifications/mail_missing", "")
	awaitWake(t, woken, "agent_1")
	detailPull := agentPull(t, router, "node-token")
	if len(detailPull.Requests) != 1 || detailPull.Requests[0].Kind != types.AgentAlertEmailNotification {
		t.Fatalf("detail pull = %+v, want one detail request", detailPull.Requests)
	}
	if detailPull.Requests[0].NotificationID != "mail_missing" {
		t.Fatalf("detail id = %q, want the requested id", detailPull.Requests[0].NotificationID)
	}
	if rec := agentReport(t, router, "node-token", types.AgentAlertEmailResult{ID: detailPull.Requests[0].ID, Kind: types.AgentAlertEmailNotification, OK: true}); rec.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if got := awaitConsole(t, detailDone); got.Code != http.StatusNotFound {
		t.Fatalf("detail through agent = %d %s, want 404", got.Code, got.Body.String())
	}

	if calls := handler.store.(*stubStore).notificationCalls; len(calls) != 0 {
		t.Fatalf("store calls = %+v, want the control plane to read nothing for agent nodes", calls)
	}
}

func TestLegacyAlertEmailHistoryThroughAgent(t *testing.T) {
	_, router, woken := newChannelTest(t, 4*time.Second)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/alert-emails/eml_1/tests", "")
	awaitWake(t, woken, "agent_1")
	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 || pulled.Requests[0].Kind != "logs" || pulled.Requests[0].ConfigID != "eml_1" {
		t.Fatalf("legacy history request = %+v", pulled.Requests)
	}
	result := types.AgentAlertEmailResult{
		ID: pulled.Requests[0].ID, Kind: "logs", OK: true,
		Tests: []types.AlertEmailTestLog{{ID: "test_1", Message: "SMTP timeout"}},
	}
	if got := agentReport(t, router, "node-token", result); got.Code != http.StatusOK {
		t.Fatalf("legacy report = %d %s", got.Code, got.Body.String())
	}
	response := awaitConsole(t, done)
	var records []types.AlertEmailTestLog
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &records) != nil || len(records) != 1 || records[0].Message != "SMTP timeout" {
		t.Fatalf("legacy history = %d %s", response.Code, response.Body.String())
	}
}

// TestAgentNotificationListFailureAnswersBadGateway 覆盖 Agent 本地数据库不可用时
// 的回报：在线节点立即给出原因，控制台以 502 转达。
func TestAgentNotificationListFailureAnswersBadGateway(t *testing.T) {
	_, router, woken := newChannelTest(t, 4*time.Second)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/alert-emails/notifications", "")
	awaitWake(t, woken, "agent_1")
	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	message := "该节点的本地数据库不可用，无法读取通知日志"
	if rec := agentReport(t, router, "node-token", types.AgentAlertEmailResult{ID: pulled.Requests[0].ID, Kind: types.AgentAlertEmailNotifications, OK: false, Error: message}); rec.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", rec.Code, rec.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("list through agent = %d %s, want 502", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), message) {
		t.Fatalf("error response = %s, want the node's own message", recorder.Body.String())
	}
}
