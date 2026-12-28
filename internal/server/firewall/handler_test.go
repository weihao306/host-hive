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
	status         types.FirewallStatus
	statusErr      error
	applyErr       error
	setRunningErr  error
	detectState    string
	detectStateErr error
	confirmErr     error
	confirmStatus  types.FirewallStatus
	statusZone     string
	statusCalls    int
	applied        []types.FirewallChange
	running        []bool
	confirmed      []bool
	detected       bool
	hadDeadline    bool
	ctxCancelled   bool
}

func (s *stubFirewallAPI) Status(ctx context.Context, zone string) (types.FirewallStatus, error) {
	s.statusZone = zone
	s.statusCalls++
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	return s.status, s.statusErr
}

func (s *stubFirewallAPI) DetectState(ctx context.Context) (string, error) {
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return "", &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	s.detected = true
	return s.detectState, s.detectStateErr
}

func (s *stubFirewallAPI) Apply(ctx context.Context, change types.FirewallChange) (types.FirewallStatus, error) {
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	s.applied = append(s.applied, change)
	return s.status, s.applyErr
}

func (s *stubFirewallAPI) SetRunning(ctx context.Context, running bool) (types.FirewallStatus, error) {
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	s.running = append(s.running, running)
	return s.status, s.setRunningErr
}

func (s *stubFirewallAPI) SetRunningConfirm(ctx context.Context, running bool) (types.FirewallStatus, error) {
	s.hadDeadline, s.ctxCancelled = ctxHasDeadline(ctx), ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行"}
	}
	s.confirmed = append(s.confirmed, running)
	if s.confirmStatus.State != "" {
		return s.confirmStatus, s.confirmErr
	}
	return s.status, s.confirmErr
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
			"agent_1":     {ID: "agent_1", Name: "agent-01", ConnectionType: types.NodeConnectionAgent, Capabilities: []string{types.AgentCapabilityFirewall}},
			"agent_state": {ID: "agent_state", Name: "agent-state", ConnectionType: types.NodeConnectionAgent, Capabilities: []string{types.AgentCapabilityFirewall, types.AgentCapabilityFirewallState}},
			"agent_view":  {ID: "agent_view", Name: "agent-view", ConnectionType: types.NodeConnectionAgent, Capabilities: []string{types.AgentCapabilityFirewall, types.AgentCapabilityFirewallState, types.AgentCapabilityFirewallView}},
			"agent_fresh": {ID: "agent_fresh", Name: "agent-fresh", ConnectionType: types.NodeConnectionAgent, Capabilities: []string{types.AgentCapabilityFirewall, types.AgentCapabilityFirewallState, types.AgentCapabilityFirewallView, types.AgentCapabilityFirewallStateFresh}},
			"agent_old":   {ID: "agent_old", Name: "agent-old", ConnectionType: types.NodeConnectionAgent},
			"local":       {ID: "local", Name: "control-center", ConnectionType: types.NodeConnectionLocal},
		},
		tokens: map[string]string{"node-token": "agent_1", "state-token": "agent_state", "view-token": "agent_view", "fresh-token": "agent_fresh", "old-token": "agent_old", "other-token": "agent_2"},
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

func TestLocalGetViewStateReturnsObservationOnly(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, &stubFirewallAPI{
		status:      types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Zones: []string{"public"}, Rules: []types.FirewallRule{{}}},
		detectState: types.FirewallStateStopped,
	})
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?view=state", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if !api.detected {
		t.Fatal("view=state did not probe the live state")
	}
	if api.statusCalls != 0 {
		t.Fatalf("view=state called Status %d times, want 0 (no zone or rule reads)", api.statusCalls)
	}
	var got types.FirewallStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != types.FirewallStateStopped || len(got.Zones) != 0 || len(got.Rules) != 0 {
		t.Fatalf("status = %+v, want the detected state with empty zones and rules", got)
	}
	if got.ObservedAt == "" {
		t.Fatal("observed_at is empty")
	}
	if _, err := time.Parse(time.RFC3339, got.ObservedAt); err != nil {
		t.Fatalf("observed_at %q is not RFC3339: %v", got.ObservedAt, err)
	}
	if got.NeedsRefresh {
		t.Fatal("a live observation must not be marked stale")
	}
}

func TestLocalGetViewRulesReadsLive(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?view=rules&zone=home", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if api.statusCalls != 1 || api.statusZone != "home" {
		t.Fatalf("Status calls = %d zone %q, want one live read of home", api.statusCalls, api.statusZone)
	}
	if api.detected {
		t.Fatal("view=rules must not take the state-only path")
	}
}

func TestLocalGetInvalidView(t *testing.T) {
	_, router, _, _ := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?view=all", "")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("GET = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
}

func TestLocalGetEmptyViewKeepsLegacyContract(t *testing.T) {
	_, router, _, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?view=", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if api.statusCalls != 1 || api.detected {
		t.Fatalf("empty view must keep the legacy full-status read (status=%d detected=%v)", api.statusCalls, api.detected)
	}
}

func TestAgentGetViewWithoutCapabilityIsRejected(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/agent_1/firewall?view=state", "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET = %d %s, want 503", recorder.Code, recorder.Body.String())
	}
	select {
	case got := <-woken:
		t.Fatalf("agent without the view capability was woken: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAgentGetViewRoundTrip(t *testing.T) {
	_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_view/firewall?view=state", "")
	awaitWake(t, woken, "agent_view")

	pulled := agentPull(t, router, "view-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	request := pulled.Requests[0]
	if request.View != types.FirewallViewState {
		t.Fatalf("request view = %q, want state", request.View)
	}
	observed := time.Now().UTC().Format(time.RFC3339)
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zones: []string{}, Rules: []types.FirewallRule{}, ObservedAt: observed}
	if recorder := agentReport(t, router, "view-token", types.AgentFirewallResult{ID: request.ID, OK: true, Status: status}); recorder.Code != http.StatusOK {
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
	if got.State != types.FirewallStateRunning || got.ObservedAt != observed {
		t.Fatalf("status = %+v, want the node's own observation", got)
	}
	if !got.CanSetRunning {
		t.Fatal("agent with firewall and firewall-state must advertise running control")
	}
}

func TestLocalGetViewStateFreshProbesLive(t *testing.T) {
	// fresh=1 仅适用于 view=state：本机路径本就是实时探测，fresh 不改变行为，
	// 只走 DetectState，不做区域与规则读取。
	_, router, _, api := newChannelTest(t, time.Second, &stubFirewallAPI{detectState: types.FirewallStateStopped})
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?view=state&fresh=1", "")
	if recorder.Code != http.StatusOK {
		t.Fatalf("GET = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if !api.detected || api.statusCalls != 0 {
		t.Fatalf("view=state&fresh=1 called Status %d times detected %v, want a live detect only", api.statusCalls, api.detected)
	}
}

func TestLocalGetFreshRequiresStateView(t *testing.T) {
	// fresh 只服务于 view=state 的实时核验：其他查询模式或非法取值按参数错误拒绝。
	_, router, _, _ := newChannelTest(t, time.Second, nil)
	for _, query := range []string{"?view=rules&fresh=1", "?fresh=1"} {
		recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall"+query, "")
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("GET %s = %d %s, want 400", query, recorder.Code, recorder.Body.String())
		}
	}
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/local/firewall?view=state&fresh=x", "")
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("GET ?view=state&fresh=x = %d %s, want 400", recorder.Code, recorder.Body.String())
	}
}

func TestAgentGetFreshWithoutCapabilityIsRejected(t *testing.T) {
	// 不具备 firewall-state-fresh 的 Agent 对 view=state 只回报缓存观测：
	// 实时核验直接报版本过旧，也不唤醒节点。
	_, router, woken, _ := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodGet, "/api/nodes/agent_view/firewall?view=state&fresh=1", "")
	if recorder.Code != http.StatusServiceUnavailable {
		t.Fatalf("GET = %d %s, want 503", recorder.Code, recorder.Body.String())
	}
	select {
	case got := <-woken:
		t.Fatalf("agent without the fresh capability was woken: %q", got)
	case <-time.After(100 * time.Millisecond):
	}
}

func TestAgentGetFreshRoundTrip(t *testing.T) {
	// 四种能力齐备的节点：实时核验请求携带 view=state 与 fresh 下发，节点回报
	// 的实时观测原样返回浏览器。
	_, router, woken, _ := newChannelTest(t, 4*time.Second, nil)
	done := requestConsole(router, http.MethodGet, "/api/nodes/agent_fresh/firewall?view=state&fresh=1", "")
	awaitWake(t, woken, "agent_fresh")

	pulled := agentPull(t, router, "fresh-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	request := pulled.Requests[0]
	if request.View != types.FirewallViewState || !request.Fresh {
		t.Fatalf("request = %+v, want view=state with fresh", request)
	}
	observed := time.Now().UTC().Format(time.RFC3339)
	status := types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}, ObservedAt: observed}
	if recorder := agentReport(t, router, "fresh-token", types.AgentFirewallResult{ID: request.ID, OK: true, Status: status}); recorder.Code != http.StatusOK {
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
	if got.State != types.FirewallStateStopped || got.ObservedAt != observed {
		t.Fatalf("status = %+v, want the node's own fresh observation", got)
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
	cases := []struct{ rule, message string }{
		{`{"kind":"ports","port":"80","protocol":"icmp"}`, "协议必须为 TCP 或 UDP"},
		{`{"kind":"forwards","port":" ","protocol":"tcp","to_port":"443"}`, "请填写入口端口"},
		{`{"kind":"forwards","port":"8443","protocol":"tcp","to_port":"80-90"}`, "目标端口必须为 1–65535 的单个端口"},
	}
	for _, tc := range cases {
		body := `{"zone":"public","operation":"add","rule":` + tc.rule + `}`
		recorder := consoleRequest(router, http.MethodPut, "/api/nodes/agent_1/firewall", body)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), tc.message) {
			t.Fatalf("PUT with %s = %d %s, want 400 with %q", tc.rule, recorder.Code, recorder.Body.String(), tc.message)
		}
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
	if got.CanSetRunning {
		t.Fatal("firewall-only Agent must not advertise running control")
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

func TestSetRunningLocalFalseAndValidation(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}}
	api := &stubFirewallAPI{status: status}
	_, router, _, _ := newChannelTest(t, time.Second, api)
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall/state", `{"running":false}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("PUT state = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var got types.FirewallStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != types.FirewallStateStopped || !got.CanSetRunning {
		t.Fatalf("status = %+v, want stopped and can_set_running", got)
	}
	if len(api.confirmed) != 1 || api.confirmed[0] || !api.hadDeadline {
		t.Fatalf("confirmed = %v, hadDeadline = %v, want one explicit false through the confirm-only path with budget", api.confirmed, api.hadDeadline)
	}
	if len(api.running) != 0 {
		t.Fatalf("local toggle used the legacy SetRunning path: %v", api.running)
	}
	for _, body := range []string{`{}`, `{"running":null}`} {
		recorder = consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall/state", body)
		if recorder.Code != http.StatusBadRequest {
			t.Fatalf("PUT %s = %d, want 400", body, recorder.Code)
		}
	}
	if len(api.confirmed) != 1 {
		t.Fatalf("invalid bodies reached the API: %v", api.confirmed)
	}
}

func TestSetRunningLocalConfirmErrorMaps(t *testing.T) {
	// 本机确认路径的错误按自身状态码映射：核验被中断时返回 504，结果待核对。
	status := types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}}
	api := &stubFirewallAPI{status: status, confirmErr: &systemfirewall.Error{Code: http.StatusGatewayTimeout, Message: "核验被中断，结果待核对"}}
	_, router, _, _ := newChannelTest(t, time.Second, api)
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/local/firewall/state", `{"running":true}`)
	if recorder.Code != http.StatusGatewayTimeout {
		t.Fatalf("PUT local state = %d, want 504 from the confirm-only error mapping", recorder.Code)
	}
	if len(api.running) != 0 {
		t.Fatalf("local toggle used the legacy SetRunning path: %v", api.running)
	}
}

func TestSetRunningRequiresSameOrigin(t *testing.T) {
	api := &stubFirewallAPI{}
	_, router, _, _ := newChannelTest(t, time.Second, api)
	request := httptest.NewRequest(http.MethodPut, "/api/nodes/local/firewall/state", strings.NewReader(`{"running":true}`))
	request.Host = "console.example"
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("PUT without Origin = %d, want 403", recorder.Code)
	}
	if len(api.confirmed) != 0 || len(api.running) != 0 {
		t.Fatalf("cross-origin request reached the API: confirmed=%v running=%v", api.confirmed, api.running)
	}
}

func TestSetRunningOldAgentIsNotImplemented(t *testing.T) {
	_, router, woken, api := newChannelTest(t, time.Second, nil)
	recorder := consoleRequest(router, http.MethodPut, "/api/nodes/agent_1/firewall/state", `{"running":false}`)
	if recorder.Code != http.StatusNotImplemented {
		t.Fatalf("PUT old Agent state = %d, want 501", recorder.Code)
	}
	if len(api.running) != 0 || len(api.confirmed) != 0 || len(woken) != 0 {
		t.Fatalf("old Agent was dispatched: running=%v confirmed=%v woken=%v", api.running, api.confirmed, woken)
	}
}

func TestSetRunningAgentRoundTripPreservesFalseAndClaims(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}}
	api := &stubFirewallAPI{status: status}
	_, router, woken, _ := newChannelTest(t, 4*time.Second, api)
	done := requestConsole(router, http.MethodPut, "/api/nodes/agent_state/firewall/state", `{"running":false}`)
	awaitWake(t, woken, "agent_state")
	pulled := agentPull(t, router, "state-token")
	if len(pulled.Requests) != 1 {
		t.Fatalf("agent pull returned %d requests, want 1", len(pulled.Requests))
	}
	request := pulled.Requests[0]
	if request.Running == nil || *request.Running || request.Change != nil {
		t.Fatalf("request = %+v, want explicit false running and no rule change", request)
	}
	if request.RemainingMillis <= 0 {
		t.Fatalf("remaining_millis = %d, want a positive deadline", request.RemainingMillis)
	}
	if again := agentPull(t, router, "state-token"); len(again.Requests) != 0 {
		t.Fatalf("claimed request was offered again: %+v", again.Requests)
	}
	report := types.AgentFirewallResult{ID: request.ID, OK: true, Status: status}
	if recorder := agentReport(t, router, "state-token", report); recorder.Code != http.StatusOK {
		t.Fatalf("agent report = %d, want 200", recorder.Code)
	}
	recorder := awaitConsole(t, done)
	if recorder.Code != http.StatusOK {
		t.Fatalf("PUT through agent = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var got types.FirewallStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.State != types.FirewallStateStopped || !got.CanSetRunning {
		t.Fatalf("status = %+v, want stopped and can_set_running", got)
	}
}
