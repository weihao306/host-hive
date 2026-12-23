package firewall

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
	systemfirewall "host-hive/internal/system/firewall"
	"host-hive/pkg/types"
)

// stubStore 只实现防火墙功能需要的节点查询与 Agent 凭据解析；防火墙不落库，
// 存储层没有任何规则相关方法。
type stubStore struct {
	nodes  map[string]types.Node
	tokens map[string]string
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

// stubFirewallAPI 替换真实 firewalld 客户端，记录调用并返回预设结果；
// 与真实客户端一样尊重 ctx：ctx 已结束时不执行（模拟真实实现的过期保护）。
type stubFirewallAPI struct {
	status       types.FirewallStatus
	statusErr    error
	applyErr     error
	statusZone   string
	applied      []types.FirewallChange
	hadDeadline  bool
	ctxCancelled bool
}

func (s *stubFirewallAPI) Status(ctx context.Context, zone string) (types.FirewallStatus, error) {
	s.statusZone = zone
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	return s.status, s.statusErr
}

func (s *stubFirewallAPI) Apply(ctx context.Context, change types.FirewallChange) (types.FirewallStatus, error) {
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	s.applied = append(s.applied, change)
	return s.status, s.applyErr
}

// ctxHasDeadline 判断 ctx 是否带有截止时间（处理器必须为本机路径设置总预算）。
func ctxHasDeadline(ctx context.Context) bool {
	_, ok := ctx.Deadline()
	return ok
}

// newChannelTest 组装只含防火墙路由的处理器；woken 记录被唤醒的节点。
func newChannelTest(t *testing.T, wait time.Duration, api FirewallAPI) (*Handler, *gin.Engine, <-chan string, *stubFirewallAPI) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	if api == nil {
		api = &stubFirewallAPI{status: types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Zones: []string{"public"}, Rules: []types.FirewallRule{}}}
	}
	store := &stubStore{
		nodes: map[string]types.Node{
			"agent_1":   {ID: "agent_1", Name: "agent-01", ConnectionType: types.NodeConnectionAgent, Capabilities: []string{types.AgentCapabilityFirewall}},
			"agent_old": {ID: "agent_old", Name: "agent-old", ConnectionType: types.NodeConnectionAgent},
			"local":     {ID: "local", Name: "control-center", ConnectionType: types.NodeConnectionLocal},
		},
		tokens: map[string]string{"node-token": "agent_1", "old-token": "agent_old", "other-token": "agent_2"},
	}
	woken := make(chan string, 8)
	handler := New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), func(nodeID string) {
		woken <- nodeID
	})
	handler.Wait = wait
	handler.api = api
	router := gin.New()
	handler.Register(router.Group("/api"))
	router.GET("/api/agent/firewall", handler.ListAgentFirewall)
	router.PUT("/api/agent/firewall", handler.ReportAgentFirewall)
	return handler, router, woken, api.(*stubFirewallAPI)
}

// consoleRequest 发出一次控制台请求；Origin 与 Host 一致以满足同源检查。
func consoleRequest(router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	return consoleRequestCtx(router, method, path, body, context.Background())
}

// consoleRequestCtx 以给定请求 context 发出一次控制台请求。
func consoleRequestCtx(router http.Handler, method, path, body string, ctx context.Context) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request = request.WithContext(ctx)
	request.Host = "console.example"
	request.Header.Set("Origin", "http://console.example")
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

func agentPull(t *testing.T, router http.Handler, token string) agentFirewallListResponse {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, "/api/agent/firewall", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("agent pull = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var response agentFirewallListResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode agent pull response: %v", err)
	}
	return response
}

func agentReport(t *testing.T, router http.Handler, token string, result types.AgentFirewallResult) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(agentFirewallReportRequest{Results: []types.AgentFirewallResult{result}})
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPut, "/api/agent/firewall", strings.NewReader(string(body)))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	return recorder
}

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

func requestConsole(router http.Handler, method, path, body string) <-chan *httptest.ResponseRecorder {
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- consoleRequest(router, method, path, body) }()
	return done
}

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

func TestLocalGetReturnsStatus(t *testing.T) {
	want := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", DefaultZone: "public",
		Zones: []string{"public", "home"},
		Rules: []types.FirewallRule{{FirewallRuleSpec: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP}, Runtime: true, Permanent: true}}}
	_, router, _, api := newChannelTest(t, time.Second, &stubFirewallAPI{status: want})

	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var got types.FirewallStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != types.FirewallStateRunning || len(got.Rules) != 1 || !got.Rules[0].Permanent {
		t.Fatalf("status = %+v, want the stub's status", got)
	}
	if api.statusZone != "" {
		t.Fatalf("zone passed to API = %q, want the default (empty)", api.statusZone)
	}
}

func TestLocalGetPassesZone(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?zone=home", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if api.statusZone != "home" {
		t.Fatalf("zone passed to API = %q, want home", api.statusZone)
	}
}

func TestLocalGetInvalidZone(t *testing.T) {
	_, router, _, _ := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?zone=../etc", "")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("GET = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
}

func TestLocalGetErrorMapping(t *testing.T) {
	_, router, _, _ := newChannelTest(t, time.Second, &stubFirewallAPI{statusErr: &systemfirewall.Error{Code: http.StatusNotFound, Message: "区域 work 不存在"}})
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?zone=work", "")
	if recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), "区域 work 不存在") {
		t.Fatalf("GET = %d %s, want 404 with the message", recorder.Code, recorder.Body.String())
	}

	_, router, _, _ = newChannelTest(t, time.Second, &stubFirewallAPI{statusErr: io.ErrUnexpectedEOF})
	recorder = consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall", "")
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("GET with generic error = %d, want 500", recorder.Code)
	}
}

func TestLocalPutRequiresSameOrigin(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, nil)
	request := httptest.NewRequest(http.MethodPut, "/api/nodes/local/firewall", strings.NewReader(`{"zone":"public","operation":"add","rule":{"kind":"ports","port":"80","protocol":"tcp"}}`))
	request.Host = "console.example"
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("PUT without Origin = %d, want 403", recorder.Code)
	}
	if len(api.applied) != 0 {
		t.Fatal("change was applied without same-origin check")
	}
}

func TestLocalPutAppliesChange(t *testing.T) {
	want := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	_, router, _, api := newChannelTest(t, time.Second, &stubFirewallAPI{status: want})
	body := `{"zone":" public ","operation":"add","rule":{"kind":"ports","port":"80","protocol":"tcp"}}`
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall", body)
	if recorder.Code != http.StatusOK {
		t.Fatalf("PUT = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if len(api.applied) != 1 || api.applied[0].Zone != "public" {
		t.Fatalf("applied = %+v, want one change with the trimmed zone", api.applied)
	}
}

func TestLocalPutInvalidBody(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall", `{`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("PUT with malformed body = %d, want 400", recorder.Code)
	}
	if len(api.applied) != 0 {
		t.Fatal("malformed body reached the API")
	}
}

func TestLocalPutErrorMapping(t *testing.T) {
	_, router, _, _ := newChannelTest(t, time.Second, &stubFirewallAPI{applyErr: &systemfirewall.Error{Code: http.StatusUnprocessableEntity, Message: "该规则不存在，无需移除"}})
	body := `{"zone":"public","operation":"remove","rule":{"kind":"ports","port":"9999","protocol":"tcp"}}`
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall", body)
	if recorder.Code != http.StatusUnprocessableEntity || !strings.Contains(recorder.Body.String(), "该规则不存在") {
		t.Fatalf("PUT = %d %s, want 422 with the message", recorder.Code, recorder.Body.String())
	}
}

func TestLocalPutRequiresZone(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall", `{"operation":"add","rule":{"kind":"ports","port":"80","protocol":"tcp"}}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("PUT without zone = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
	if len(api.applied) != 0 {
		t.Fatal("change without an explicit zone reached the API")
	}
}

func TestLocalPutCenterValidatesBeforeApplying(t *testing.T) {
	// 控制中心在下发或执行前先校验并归一化：无效规则不触达节点。
	_, router, woken, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/agent_1/firewall", `{"zone":"public","operation":"add","rule":{"kind":"ports","port":"80","protocol":"icmp"}}`)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("PUT with invalid rule = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
	if len(api.applied) != 0 {
		t.Fatalf("invalid rule reached the API: %+v", api.applied)
	}
	select {
	case got := <-woken:
		t.Fatalf("agent node was woken for an invalid change: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestLocalPutUsesRequestBudgetContext(t *testing.T) {
	// 本机路径必须把带总预算的 context 传给执行层；请求 context 已取消时
	// 不得再执行。
	api := &stubFirewallAPI{}
	_, router, _, _ := newChannelTest(t, time.Second, api)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if !api.hadDeadline {
		t.Fatal("local path did not pass a budget context to the API")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	api2 := &stubFirewallAPI{}
	_, router2, _, _ := newChannelTest(t, time.Second, api2)
	recorder = consoleRequestCtx(router2, http.MethodPut, "/api/nodes/local/firewall", `{"zone":"public","operation":"add","rule":{"kind":"ports","port":"80","protocol":"tcp"}}`, ctx)
	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("PUT with cancelled request = %d %s, want 504", recorder.Code, recorder.Body.String())
	}
	if !api2.ctxCancelled || len(api2.applied) != 0 {
		t.Fatalf("cancelled request reached the API: cancelled=%v applied=%+v", api2.ctxCancelled, api2.applied)
	}
}

func TestAgentGetOldVersionReportsUnavailable(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/agent_old/firewall", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var status types.FirewallStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if status.State != types.FirewallStateUnavailable {
		t.Fatalf("state = %q, want unavailable for the old agent", status.State)
	}
	select {
	case got := <-woken:
		t.Fatalf("old agent was woken: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAgentPutOldVersionIsNotImplemented(t *testing.T) {
	_, router, _, _ := newChannelTest(t, time.Second, nil)
	body := `{"zone":"public","operation":"add","rule":{"kind":"ports","port":"80","protocol":"tcp"}}`
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/agent_old/firewall", body)
	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("PUT = %d %s, want 501", recorder.Code, recorder.Body.String())
	}
}

func TestAgentGetRoundTrip(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/firewall?zone=home", "")
	awaitWake(t, woken, "agent_1")

	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	request := pulled.Requests[0]
	if request.Change != nil || request.Zone != "home" {
		t.Fatalf("request = %+v, want a status read of zone home", request)
	}
	if request.RemainingMillis <= 0 || request.RemainingMillis > 4000 {
		t.Fatalf("remaining_millis = %d, want a positive value within the wait window", request.RemainingMillis)
	}
	if again := agentPull(t, router, "node-token"); len(again.Requests) != 0 {
		t.Fatalf("claimed request was offered again: %+v", again.Requests)
	}

	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "home", Rules: []types.FirewallRule{}}
	if recorder := agentReport(t, router, "node-token", types.AgentFirewallResult{ID: request.ID, OK: true, Status: status}); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET through agent = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var got types.FirewallStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Zone != "home" || got.State != types.FirewallStateRunning {
		t.Fatalf("status = %+v, want the node's own status", got)
	}
}

func TestAgentPutRoundTripIsClaimedOnce(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
	body := `{"zone":"public","operation":"add","rule":{"kind":"sources","source":"10.0.0.0/8","action":"accept"}}`
	done := requestConsole(router, http.MethodPut, "/api/nodes/agent_1/firewall", body)
	awaitWake(t, woken, "agent_1")

	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	request := pulled.Requests[0]
	if request.Change == nil || request.Change.Operation != types.FirewallOperationAdd || request.Change.Rule.Kind != types.FirewallRuleSources {
		t.Fatalf("request = %+v, want the add-sources change", request)
	}
	if request.RemainingMillis <= 0 || request.RemainingMillis > 4000 {
		t.Fatalf("remaining_millis = %d, want a positive value within the wait window", request.RemainingMillis)
	}

	// 未知 id、未领取的 id 和其他节点的回报都不能满足这条请求。
	for _, probe := range []struct {
		token  string
		result types.AgentFirewallResult
	}{
		{token: "node-token", result: types.AgentFirewallResult{ID: "req_unknown", OK: true}},
		{token: "other-token", result: types.AgentFirewallResult{ID: request.ID, OK: true}},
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

	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	if recorder := agentReport(t, router, "node-token", types.AgentFirewallResult{ID: request.ID, OK: true, Status: status}); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusOK {
		t.Fatalf("PUT through agent = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
}

func TestAgentReportedFailureIsMapped(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
	done := requestConsole(router, http.MethodPut, "/api/nodes/agent_1/firewall", `{"zone":"public","operation":"remove","rule":{"kind":"ports","port":"9999","protocol":"tcp"}}`)
	awaitWake(t, woken, "agent_1")
	pulled := agentPull(t, router, "node-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	message := "该规则不存在，无需移除"
	if recorder := agentReport(t, router, "node-token", types.AgentFirewallResult{ID: pulled.Requests[0].ID, OK: false, Code: http.StatusUnprocessableEntity, Error: message}); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusUnprocessableEntity {
		t.Fatalf("PUT through agent = %d %s, want 422", recorder.Code, recorder.Body.String())
	}
	if !strings.Contains(recorder.Body.String(), message) {
		t.Fatalf("error response = %s, want the node's own message", recorder.Body.String())
	}
}

func TestAgentReportedFailureWithoutCodeUsesBadGateway(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/firewall", "")
	awaitWake(t, woken, "agent_1")
	pulled := agentPull(t, router, "node-token")
	if recorder := agentReport(t, router, "node-token", types.AgentFirewallResult{ID: pulled.Requests[0].ID, OK: false, Error: "firewalld 不可用"}); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("GET through agent = %d %s, want 502", recorder.Code, recorder.Body.String())
	}
}

func TestAgentReportedAuthCodesAreClamped(t *testing.T) {
	// 节点回报的 401/403 不得透传：那会让浏览器误判会话过期或触发登录流程，
	// 一律按 502 处理。
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
		done := requestConsole(router, http.MethodGet, "/api/nodes/agent_1/firewall", "")
		awaitWake(t, woken, "agent_1")
		pulled := agentPull(t, router, "node-token")
		if len(pulled.Requests) != 1 {
			t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
		}
		report := types.AgentFirewallResult{ID: pulled.Requests[0].ID, OK: false, Code: code, Error: "节点回报的会话类错误"}
		if recorder := agentReport(t, router, "node-token", report); recorder.Code != http.StatusOK {
			t.Fatalf("agent report = %d %s, want 200", recorder.Code, recorder.Body.String())
		}
		recorder := awaitConsole(t, done)
		if recorder.Code != http.StatusBadGateway {
			t.Fatalf("console GET with reported code %d = %d, want 502", code, recorder.Code)
		}
	}
}

func TestAgentUnansweredRequestTimesOut(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, 300*time.Millisecond, nil)
	done := requestConsole(router, http.MethodPut, "/api/nodes/agent_1/firewall", `{"zone":"public","operation":"add","rule":{"kind":"ports","port":"80","protocol":"tcp"}}`)
	awaitWake(t, woken, "agent_1")
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("PUT without agent = %d %s, want 504", recorder.Code, recorder.Body.String())
	}
	if after := agentPull(t, router, "node-token"); len(after.Requests) != 0 {
		t.Fatalf("expired request was offered again: %+v", after.Requests)
	}
}

func TestAgentEndpointsRequireValidCredential(t *testing.T) {
	_, router, _, _ := newChannelTest(t, time.Second, nil)
	pull := httptest.NewRequest(http.MethodGet, "/api/agent/firewall", nil)
	pullRec := httptest.NewRecorder()
	router.ServeHTTP(pullRec, pull)
	if pullRec.Code != http.StatusUnauthorized {
		t.Fatalf("agent pull without credential = %d, want 401", pullRec.Code)
	}
	report := httptest.NewRequest(http.MethodPut, "/api/agent/firewall", strings.NewReader(`{"results":[]}`))
	report.Header.Set("Content-Type", "application/json")
	reportRec := httptest.NewRecorder()
	router.ServeHTTP(reportRec, report)
	if reportRec.Code != http.StatusUnauthorized {
		t.Fatalf("agent report without credential = %d, want 401", reportRec.Code)
	}
}
