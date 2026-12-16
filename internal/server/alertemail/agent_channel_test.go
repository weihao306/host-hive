package alertemail

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// stubStore 只实现 pull channel 测试需要的节点与令牌解析。Agent 节点的邮件配置
// 保存在节点自己的数据库里，控制中心侧不应该调用任何配置读写方法。
type stubStore struct {
	nodes             map[string]types.Node
	tokens            map[string]string
	notificationCalls []notificationCall
	// listResult/recordResult 只在通知日志测试里使用；未设置时保持原有的
	// 「主库里没有东西」行为，让 Agent 节点的测试继续证明控制中心不读主库。
	listResult   types.AlertNotificationList
	listErr      error
	recordResult types.AlertNotification
	recordErr    error
	// emailConfig/emailPassword/emailErr 只在测试发送测试里使用；recorded 记录
	// 写进来的通知日志条目。
	emailConfig types.AlertEmail
	emailPass   string
	emailErr    error
	recordWrite error
	recorded    []recordedNotification
}

func (s *stubStore) GetNode(_ context.Context, id string) (types.Node, error) {
	node, ok := s.nodes[id]
	if !ok {
		return types.Node{}, storage.ErrNodeNotFound
	}
	return node, nil
}

func (s *stubStore) AgentNode(_ context.Context, token string) (string, error) {
	nodeID, ok := s.tokens[token]
	if !ok {
		return "", storage.ErrInvalidAgentToken
	}
	return nodeID, nil
}

func (s *stubStore) GetAlertEmailSettings(_ context.Context, _ string) (types.AlertEmailSettings, error) {
	return types.AlertEmailSettings{Enabled: true}, nil
}

func (s *stubStore) SetAlertEmailSettings(_ context.Context, _ string, enabled, pushEnabled bool) (types.AlertEmailSettings, error) {
	return types.AlertEmailSettings{Enabled: enabled, PushEnabled: pushEnabled}, nil
}

func (s *stubStore) ListAlertEmails(context.Context, string) ([]types.AlertEmail, error) {
	return nil, storage.ErrAlertEmailNotFound
}

func (s *stubStore) GetAlertEmail(_ context.Context, _ string, id string) (types.AlertEmail, string, error) {
	if s.emailErr != nil {
		return types.AlertEmail{}, "", s.emailErr
	}
	if s.emailConfig.ID != "" && s.emailConfig.ID == id {
		return s.emailConfig, s.emailPass, nil
	}
	return types.AlertEmail{}, "", storage.ErrAlertEmailNotFound
}

func (s *stubStore) CreateAlertEmail(context.Context, string, types.AlertEmailInput, string) (types.AlertEmail, error) {
	return types.AlertEmail{}, storage.ErrAlertEmailLimit
}

func (s *stubStore) UpdateAlertEmail(context.Context, string, string, types.AlertEmailInput, string) (types.AlertEmail, error) {
	return types.AlertEmail{}, storage.ErrAlertEmailNotFound
}

func (s *stubStore) DeleteAlertEmail(context.Context, string, string) error {
	return storage.ErrAlertEmailNotFound
}

func (s *stubStore) RecordAlertNotification(_ context.Context, nodeID string, entry types.AlertNotificationInput) error {
	s.recorded = append(s.recorded, recordedNotification{nodeID: nodeID, entry: entry})
	if s.recordWrite != nil {
		return s.recordWrite
	}
	return nil
}

func (s *stubStore) ListAlertEmailTests(context.Context, string, string) ([]types.AlertEmailTestLog, error) {
	return nil, nil
}

// listCalls 记录控制中心侧对通知日志方法的调用：Agent 节点的日志只存在节点
// 自己的数据库里，控制台请求不应触达主库。
type notificationCall struct {
	nodeID string
	filter storage.AlertNotificationFilter
}

// recordedNotification 是一次写进存储的通知日志条目，测试发送的测试用它确认
// 成功与失败都留下记录、临时配置不留下记录。
type recordedNotification struct {
	nodeID string
	entry  types.AlertNotificationInput
}

func (s *stubStore) ListAlertNotifications(_ context.Context, nodeID string, filter storage.AlertNotificationFilter) (types.AlertNotificationList, error) {
	s.notificationCalls = append(s.notificationCalls, notificationCall{nodeID: nodeID, filter: filter})
	if s.listErr != nil {
		return types.AlertNotificationList{}, s.listErr
	}
	return s.listResult, nil
}

func (s *stubStore) GetAlertNotification(_ context.Context, _ string, id string) (types.AlertNotification, error) {
	if s.recordErr != nil {
		return types.AlertNotification{}, s.recordErr
	}
	if s.recordResult.ID != "" && s.recordResult.ID == id {
		return s.recordResult, nil
	}
	return types.AlertNotification{}, storage.ErrAlertNotificationNotFound
}

// newChannelTest 组装只含告警邮件路由的处理器，返回处理器、唤醒记录与调用
// 控制台/Agent 接口的辅助函数。wait 是等待 Agent 回报的上限。
func newChannelTest(t *testing.T, wait time.Duration) (*Handler, *gin.Engine, <-chan string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store := &stubStore{
		nodes: map[string]types.Node{
			"agent_1": {ID: "agent_1", Name: "agent-01", ConnectionType: "agent"},
			"local":   {ID: "local", Name: "control-center", ConnectionType: "local"},
		},
		tokens: map[string]string{"node-token": "agent_1", "other-token": "agent_2"},
	}
	woken := make(chan string, 8)
	handler := New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), func(nodeID string) {
		woken <- nodeID
	})
	handler.Wait = wait
	router := gin.New()
	handler.Register(router.Group("/api"))
	router.GET("/api/agent/alert-emails", handler.ListAgentEmails)
	router.PUT("/api/agent/alert-emails", handler.ReportAgentEmails)
	return handler, router, woken
}

// consoleRequest 发出一次控制台请求；Origin 与 Host 一致以满足同源检查。
func consoleRequest(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Host = "console.example"
	request.Header.Set("Origin", "http://console.example")
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

// agentPull 以节点令牌拉取待执行的告警邮件请求。
func agentPull(t *testing.T, router http.Handler, token string) agentAlertEmailsListResponse {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/agent/alert-emails", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("agent pull = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var response agentAlertEmailsListResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode agent pull response: %v", err)
	}
	return response
}

// agentReport 上报一条执行结果。
func agentReport(t *testing.T, router http.Handler, token string, result types.AgentAlertEmailResult) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(agentAlertEmailsReportRequest{Results: []types.AgentAlertEmailResult{result}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/agent/alert-emails", strings.NewReader(string(body)))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

// awaitWake 等待控制中心唤醒该节点的任务长轮询。
func awaitWake(t *testing.T, woken <-chan string, nodeID string) {
	t.Helper()
	select {
	case got := <-woken:
		if got != nodeID {
			t.Fatalf("woken node = %q, want %q", got, nodeID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent node was not woken")
	}
}

// awaitConsole 等待阻塞在 pull channel 上的控制台请求返回。
func awaitConsole(t *testing.T, done <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case recorder := <-done:
		return recorder
	case <-time.After(5 * time.Second):
		t.Fatal("console request did not finish")
	}
	return nil
}

func requestConsole(router http.Handler, method, path, body string) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- consoleRequest(router, method, path, body) }()
	return done
}

// TestAgentAlertEmailRequestIsClaimedOnce 覆盖修复后的通道语义：请求唤醒节点、
// 下发剩余等待时间、被领取后不再重复下发，回报后唤醒中的控制台请求成功返回。
func TestAgentAlertEmailRequestIsClaimedOnce(t *testing.T) {
	_, router, woken := newChannelTest(t, 4*time.Second)
	body := `{"name":"ops-smtp","smtp_host":"smtp.example.com","from":"alerts@example.com","to":"ops@example.com","password":"secret-pass"}`
	done := requestConsole(router, http.MethodPost, "/api/nodes/agent_1/alert-emails", body)
	awaitWake(t, woken, "agent_1")

	first := agentPull(t, router, "node-token")
	if len(first.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(first.Requests))
	}
	claimed := first.Requests[0]
	if claimed.Kind != types.AgentAlertEmailConfigCreate || claimed.Input == nil || claimed.Input.Name != "ops-smtp" {
		t.Fatalf("unexpected claimable request: %+v", claimed)
	}
	if claimed.RemainingMillis == nil || *claimed.RemainingMillis <= 0 || *claimed.RemainingMillis > 4000 {
		t.Fatalf("remaining_millis = %v, want a positive value within the wait window", claimed.RemainingMillis)
	}
	if !first.Settings.Enabled {
		t.Fatalf("settings = %+v, want the reserved switch in the response", first.Settings)
	}

	if again := agentPull(t, router, "node-token"); len(again.Requests) != 0 {
		t.Fatalf("claimed request was offered again: %+v", again.Requests)
	}

	// 未知 id、未领取的 id 和其他节点的回报都不能满足这条请求。
	for _, probe := range []struct {
		token  string
		result types.AgentAlertEmailResult
	}{
		{token: "node-token", result: types.AgentAlertEmailResult{ID: "req_unknown", Kind: claimed.Kind, OK: true}},
		{token: "other-token", result: types.AgentAlertEmailResult{ID: claimed.ID, Kind: claimed.Kind, OK: true}},
	} {
		if recorder := agentReport(t, router, probe.token, probe.result); recorder.Code != http.StatusOK {
			t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
		}
	}
	select {
	case recorder := <-done:
		t.Fatalf("console request finished early: %d %s", recorder.Code, recorder.Body.String())
	case <-time.After(200 * time.Millisecond):
	}

	created := types.AlertEmail{ID: "eml_1", Name: "ops-smtp", SMTPHost: "smtp.example.com", SMTPPort: 465, Security: "tls", HasPassword: true}
	if recorder := agentReport(t, router, "node-token", types.AgentAlertEmailResult{ID: claimed.ID, Kind: claimed.Kind, OK: true, Config: &created}); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("create through agent = %d %s, want 201", recorder.Code, recorder.Body.String())
	}
	var echoed types.AlertEmail
	if err := json.Unmarshal(recorder.Body.Bytes(), &echoed); err != nil {
		t.Fatalf("decode create response: %v", err)
	}
	if echoed.ID != created.ID || !echoed.HasPassword {
		t.Fatalf("create response = %+v, want the node's config with its password flag", echoed)
	}
	if strings.Contains(recorder.Body.String(), "\"password\"") {
		t.Fatalf("create response carries a password: %s", recorder.Body.String())
	}
}

// TestAgentAlertEmailReportedFailureAnswersBadGateway 覆盖 Agent 本地数据库不可用
// 等已知失败的回报路径：在线节点立即给出原因，而不是等满整个等待窗口。
func TestAgentAlertEmailReportedFailureAnswersBadGateway(t *testing.T) {
	_, router, woken := newChannelTest(t, 4*time.Second)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/alert-emails", "")
	awaitWake(t, woken, "agent_1")

	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	message := "该节点的本地数据库不可用，无法读写邮件配置"
	if recorder := agentReport(t, router, "node-token", types.AgentAlertEmailResult{ID: pulled.Requests[0].ID, Kind: types.AgentAlertEmailConfigs, OK: false, Error: message}); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("list through agent = %d %s, want 502", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), message) {
		t.Fatalf("error response = %s, want the node's own message", recorder.Body.String())
	}
}

// TestAgentAlertEmailUnansweredRequestTimesOut 覆盖没有回报时的边界：等待上限后
// 返回 504，过期的请求不会被再次下发。
func TestAgentAlertEmailUnansweredRequestTimesOut(t *testing.T) {
	_, router, woken := newChannelTest(t, 300*time.Millisecond)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/alert-emails", "")
	awaitWake(t, woken, "agent_1")

	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("list without agent = %d %s, want 504", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), "Agent") {
		t.Fatalf("error response = %s, want a hint about the Agent", recorder.Body.String())
	}
	if after := agentPull(t, router, "node-token"); len(after.Requests) != 0 {
		t.Fatalf("expired request was offered again: %+v", after.Requests)
	}
}
