package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	systemfirewall "host-hive/internal/system/firewall"
	"host-hive/pkg/types"
)

// stubAgentFirewall 替换节点上的真实 firewalld 客户端，记录调用并返回预设结果；
// 与真实客户端一样尊重 ctx：ctx 已结束时不执行（模拟真实实现的过期保护）。
type stubAgentFirewall struct {
	status        types.FirewallStatus
	statusErr     error
	applyErr      error
	statusZone    string
	applied       []types.FirewallChange
	applyDeadline time.Time
	ctxCancelled  bool
}

func (s *stubAgentFirewall) Status(ctx context.Context, zone string) (types.FirewallStatus, error) {
	s.statusZone = zone
	s.ctxCancelled = ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, errors.New("请求剩余时间不足，未执行")
	}
	return s.status, s.statusErr
}

func (s *stubAgentFirewall) Apply(ctx context.Context, change types.FirewallChange) (types.FirewallStatus, error) {
	s.applied = append(s.applied, change)
	s.ctxCancelled = ctx.Err() != nil
	if deadline, ok := ctx.Deadline(); ok {
		s.applyDeadline = deadline
	}
	if ctx.Err() != nil {
		return types.FirewallStatus{}, errors.New("请求剩余时间不足，未执行")
	}
	return s.status, s.applyErr
}

// withStubFirewall 把包级 agentFirewall 换成 stub，测试结束后恢复。
func withStubFirewall(t *testing.T, stub agentFirewallAPI) {
	t.Helper()
	old := agentFirewall
	agentFirewall = stub
	t.Cleanup(func() { agentFirewall = old })
}

func TestExecuteAgentFirewallStatusRead(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Zone: "public", RemainingMillis: 5000})
	if !result.OK || result.ID != "req_1" || result.Status.State != types.FirewallStateRunning {
		t.Fatalf("result = %+v, want the node's status", result)
	}
	if stub.statusZone != "public" {
		t.Fatalf("zone = %q, want public", stub.statusZone)
	}
}

func TestExecuteAgentFirewallApply(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Change: &change, RemainingMillis: 5000})
	if !result.OK || len(stub.applied) != 1 {
		t.Fatalf("result = %+v applied = %+v, want one applied change", result, stub.applied)
	}
}

func TestExecuteAgentFirewallErrorMapping(t *testing.T) {
	withStubFirewall(t, &stubAgentFirewall{applyErr: &systemfirewall.Error{Code: http.StatusUnprocessableEntity, Message: "该规则不存在，无需移除"}})
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationRemove, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "9999", Protocol: types.FirewallProtocolTCP,
	}}
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Change: &change, RemainingMillis: 5000})
	if result.OK || result.Code != http.StatusUnprocessableEntity || !strings.Contains(result.Error, "该规则不存在") {
		t.Fatalf("result = %+v, want ok=false with the node's code and message", result)
	}

	withStubFirewall(t, &stubAgentFirewall{statusErr: errors.New("boom")})
	result = executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_2", Zone: "public", RemainingMillis: 5000})
	if result.OK || result.Code != http.StatusBadGateway {
		t.Fatalf("result = %+v, want ok=false with 502 for generic errors", result)
	}
}

func TestExecuteAgentFirewallSkipsExpiredRequest(t *testing.T) {
	stub := &stubAgentFirewall{}
	withStubFirewall(t, stub)
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Zone: "public", RemainingMillis: 0})
	if result.OK || !strings.Contains(result.Error, "剩余时间不足") {
		t.Fatalf("result = %+v, want a skipped expired request", result)
	}
	if stub.statusZone != "" {
		t.Fatal("expired request still touched firewalld")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result = executeAgentFirewall(ctx, types.AgentFirewallRequest{ID: "req_2", Zone: "public", RemainingMillis: 5000})
	if result.OK {
		t.Fatalf("result = %+v, want a cancelled request to fail", result)
	}
}

// newFirewallServer 搭一个最小控制中心：GET 只在第一次返回待执行请求（模拟
// 领取后不再重复下发），之后的 GET 返回空；PUT 按批次收集回报。
func newFirewallServer(t *testing.T, requests []types.AgentFirewallRequest, batches *[][]types.AgentFirewallResult) *httptest.Server {
	t.Helper()
	var served bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case http.MethodGet:
			offered := requests
			if served {
				offered = nil
			}
			served = true
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": offered})
		case http.MethodPut:
			var body struct {
				Results []types.AgentFirewallResult `json:"results"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode report: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			*batches = append(*batches, body.Results)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

func TestDrainAgentFirewallRoundTrip(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	requests := []types.AgentFirewallRequest{{ID: "req_1", Change: &change, RemainingMillis: 5000}}
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, requests, &batches)

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token"); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(batches) != 1 || len(batches[0]) != 1 || !batches[0][0].OK || batches[0][0].ID != "req_1" {
		t.Fatalf("reported = %+v, want one batch with one ok result", batches)
	}
	if len(stub.applied) != 1 {
		t.Fatalf("applied = %+v, want one change", stub.applied)
	}
	// 执行截止应落在 remaining_millis 窗口内，并留出回报预留时间。
	if stub.applyDeadline.IsZero() {
		t.Fatal("apply context carried no deadline")
	}
}

func TestDrainAgentFirewallReportsEachItemSeparately(t *testing.T) {
	// 逐条回报：两条请求产生两次独立的 PUT，而不是批末一起报告。
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	requests := []types.AgentFirewallRequest{
		{ID: "req_1", Zone: "public", RemainingMillis: 5000},
		{ID: "req_2", Change: &types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
			Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
		}}, RemainingMillis: 4000},
	}
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, requests, &batches)

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token"); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(batches) != 2 {
		t.Fatalf("batches = %+v, want one report per request", batches)
	}
	if len(batches[0]) != 1 || len(batches[1]) != 1 {
		t.Fatalf("batches = %+v, want exactly one result per report", batches)
	}
	if batches[0][0].ID != "req_1" || batches[1][0].ID != "req_2" {
		t.Fatalf("reported ids = %q/%q, want req_1 then req_2", batches[0][0].ID, batches[1][0].ID)
	}
}

func TestDrainAgentFirewallReportsFailure(t *testing.T) {
	stub := &stubAgentFirewall{statusErr: &systemfirewall.Error{Code: http.StatusServiceUnavailable, Message: "firewalld 不可用"}}
	withStubFirewall(t, stub)
	requests := []types.AgentFirewallRequest{{ID: "req_1", Zone: "public", RemainingMillis: 5000}}
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, requests, &batches)

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token"); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(batches) != 1 || len(batches[0]) != 1 || batches[0][0].OK || batches[0][0].Code != http.StatusServiceUnavailable {
		t.Fatalf("reported = %+v, want one failed result with the node's code", batches)
	}
}

func TestDrainAgentFirewallSkipsOldControlCenter(t *testing.T) {
	// 旧版控制中心没有注册防火墙通道：GET 返回 404，排空静默跳过而不是报错。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	t.Cleanup(server.Close)
	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token"); err != nil {
		t.Fatalf("drain against old control center = %v, want nil", err)
	}
}

func TestDrainAgentFirewallWithoutRequests(t *testing.T) {
	stub := &stubAgentFirewall{}
	withStubFirewall(t, stub)
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, nil, &batches)
	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token"); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if batches != nil {
		t.Fatalf("reported = %+v, want no report when there are no requests", batches)
	}
	if stub.statusZone != "" || len(stub.applied) != 0 {
		t.Fatal("firewalld was touched without requests")
	}
}

func TestDrainAgentFirewallSkipsExpiredRequests(t *testing.T) {
	// remaining_millis 已耗尽的请求不执行也不回报（控制中心自行超时）。
	stub := &stubAgentFirewall{}
	withStubFirewall(t, stub)
	requests := []types.AgentFirewallRequest{
		{ID: "req_1", Zone: "public", RemainingMillis: 0},
		{ID: "req_2", Zone: "public", RemainingMillis: -1},
	}
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, requests, &batches)

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token"); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(batches) != 0 {
		t.Fatalf("reported = %+v, want expired requests skipped without a report", batches)
	}
	if stub.statusZone != "" || len(stub.applied) != 0 {
		t.Fatal("firewalld was touched for expired requests")
	}
}
