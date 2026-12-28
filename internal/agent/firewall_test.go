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

	"host-hive/internal/storage"
	systemfirewall "host-hive/internal/system/firewall"
	"host-hive/pkg/types"
)

// stubAgentFirewall 替换节点上的真实 firewalld 客户端，记录调用并返回预设结果；
// 与真实客户端一样尊重 ctx：ctx 已结束时不执行（模拟真实实现的过期保护）。
type stubAgentFirewall struct {
	status               types.FirewallStatus
	statusErr            error
	applyErr             error
	setRunningErr        error
	setRunningConfirmErr error
	confirmStatus        types.FirewallStatus
	detectState          string
	detectStateErr       error
	statusZone           string
	applied              []types.FirewallChange
	running              []bool
	confirmed            []bool
	detected             bool
	applyDeadline        time.Time
	setRunningDeadline   time.Time
	confirmDeadline      time.Time
	ctxCancelled         bool
}

func (s *stubAgentFirewall) Status(ctx context.Context, zone string) (types.FirewallStatus, error) {
	s.statusZone = zone
	s.ctxCancelled = ctx.Err() != nil
	if ctx.Err() != nil {
		return types.FirewallStatus{}, errors.New("请求剩余时间不足，未执行")
	}
	return s.status, s.statusErr
}

func (s *stubAgentFirewall) DetectState(ctx context.Context) (string, error) {
	s.ctxCancelled = ctx.Err() != nil
	if ctx.Err() != nil {
		return "", errors.New("请求剩余时间不足，未执行")
	}
	s.detected = true
	return s.detectState, s.detectStateErr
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

func (s *stubAgentFirewall) SetRunning(ctx context.Context, running bool) (types.FirewallStatus, error) {
	s.running = append(s.running, running)
	s.ctxCancelled = ctx.Err() != nil
	if deadline, ok := ctx.Deadline(); ok {
		s.setRunningDeadline = deadline
	}
	if ctx.Err() != nil {
		return types.FirewallStatus{}, errors.New("请求剩余时间不足，未执行")
	}
	return s.status, s.setRunningErr
}

func (s *stubAgentFirewall) SetRunningConfirm(ctx context.Context, running bool) (types.FirewallStatus, error) {
	s.confirmed = append(s.confirmed, running)
	s.ctxCancelled = ctx.Err() != nil
	if deadline, ok := ctx.Deadline(); ok {
		s.confirmDeadline = deadline
	}
	if ctx.Err() != nil {
		return types.FirewallStatus{}, errors.New("请求剩余时间不足，未执行")
	}
	if s.confirmStatus.State != "" {
		return s.confirmStatus, s.setRunningConfirmErr
	}
	return s.status, s.setRunningConfirmErr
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

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Zone: "public", RemainingMillis: 5000}, nil)
	if !result.OK || result.ID != "req_1" || result.Status.State != types.FirewallStateRunning {
		t.Fatalf("result = %+v, want the node's status", result)
	}
	if stub.statusZone != "public" {
		t.Fatalf("zone = %q, want public", stub.statusZone)
	}
}

func TestExecuteAgentFirewallViewStateFallsBackToDetect(t *testing.T) {
	// 没有本地观测（firewallState 为 nil）时，view=state 回退实时探测运行状态，
	// 不做区域与规则读取。
	stub := &stubAgentFirewall{status: types.FirewallStatus{State: types.FirewallStateRunning}, detectState: types.FirewallStateStopped}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", View: types.FirewallViewState, RemainingMillis: 5000}, nil)
	if !result.OK || result.Status.State != types.FirewallStateStopped {
		t.Fatalf("result = %+v, want the detected state", result)
	}
	if !stub.detected {
		t.Fatal("view=state without a local observation must probe live")
	}
	if stub.statusZone != "" {
		t.Fatalf("zone passed to Status = %q, want no zone read", stub.statusZone)
	}
	if result.Status.ObservedAt == "" {
		t.Fatal("observed_at is empty")
	}
	if _, err := time.Parse(time.RFC3339, result.Status.ObservedAt); err != nil {
		t.Fatalf("observed_at %q is not RFC3339: %v", result.Status.ObservedAt, err)
	}
	if result.Status.NeedsRefresh {
		t.Fatal("a live observation must not be marked stale")
	}
}

func TestExecuteAgentFirewallViewRulesReadsLive(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status, detectState: types.FirewallStateStopped}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Zone: "public", View: types.FirewallViewRules, RemainingMillis: 5000}, nil)
	if !result.OK || result.Status.State != types.FirewallStateRunning {
		t.Fatalf("result = %+v, want the live status", result)
	}
	if stub.statusZone != "public" {
		t.Fatalf("zone passed to Status = %q, want public", stub.statusZone)
	}
	if stub.detected {
		t.Fatal("view=rules must not take the state-only path")
	}
}

func TestExecuteAgentFirewallDefaultViewReadsLiveDespiteObservation(t *testing.T) {
	// 旧契约（View 为空）始终实时读取区域与规则：缓存观测没有区域与规则，
	// 优先缓存会让旧版控制中心丢失规则列表与区域选择。
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateRunning, time.Now().Add(-10*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	stub := &stubAgentFirewall{status: types.FirewallStatus{
		State:       types.FirewallStateStopped,
		Zone:        "home",
		DefaultZone: "public",
		Zones:       []string{"public", "home"},
		Rules:       []types.FirewallRule{{FirewallRuleSpec: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP}}},
	}}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Zone: "home", RemainingMillis: 5000}, state)
	if !result.OK || result.Status.State != types.FirewallStateStopped {
		t.Fatalf("result = %+v, want the live status, not the cached observation", result)
	}
	if len(result.Status.Zones) != 2 || len(result.Status.Rules) != 1 {
		t.Fatalf("status = %+v, want the stub's zones and rules, not the cache's empty ones", result.Status)
	}
	if stub.statusZone != "home" {
		t.Fatalf("zone passed to Status = %q, want home", stub.statusZone)
	}
	if stub.detected {
		t.Fatal("the legacy contract reads zones and rules, not the state-only probe")
	}
}

func TestExecuteAgentFirewallViewStateFreshBypassesObservation(t *testing.T) {
	// Fresh 绕过观测缓存实时探测：启停结果待核对后的实时核验不能读到缓存；
	// 探测结果不发布观测，缓存仍由周期采样与启停确认驱动。
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateRunning, time.Now().Add(-10*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	stub := &stubAgentFirewall{detectState: types.FirewallStateStopped}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", View: types.FirewallViewState, Fresh: true, RemainingMillis: 5000}, state)
	if !result.OK || result.Status.State != types.FirewallStateStopped {
		t.Fatalf("result = %+v, want the freshly detected state, not the cached observation", result)
	}
	if !stub.detected {
		t.Fatal("fresh view=state must probe live")
	}
	if result.Status.ObservedAt == "" {
		t.Fatal("observed_at is empty")
	}
	if _, err := time.Parse(time.RFC3339, result.Status.ObservedAt); err != nil {
		t.Fatalf("observed_at %q is not RFC3339: %v", result.Status.ObservedAt, err)
	}
	if result.Status.NeedsRefresh {
		t.Fatal("a fresh probe must not be marked stale")
	}
	if len(result.Status.Zones) != 0 || len(result.Status.Rules) != 0 {
		t.Fatalf("status = %+v, want empty zones and rules", result.Status)
	}
	// 缓存不被探测结果覆盖：最新观测仍是数据库里播种的 running。
	got, _, err := state.ObserveState(context.Background())
	if err != nil || got.State != types.FirewallStateRunning {
		t.Fatalf("ObserveState = %+v err = %v, want the cached observation untouched", got, err)
	}
}

func TestExecuteAgentFirewallViewStateUsesStoredObservation(t *testing.T) {
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateRunning, time.Now().Add(-10*time.Second), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	stub := &stubAgentFirewall{detectState: types.FirewallStateStopped}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", View: types.FirewallViewState, RemainingMillis: 5000}, state)
	if !result.OK || result.Status.State != types.FirewallStateRunning {
		t.Fatalf("result = %+v, want the stored observation", result)
	}
	if stub.detected {
		t.Fatal("a stored observation must not trigger a live probe")
	}
	if result.Status.NeedsRefresh {
		t.Fatal("a recent observation must not be marked stale")
	}
	if len(result.Status.Zones) != 0 || len(result.Status.Rules) != 0 {
		t.Fatalf("status = %+v, want empty zones and rules", result.Status)
	}
}

func TestExecuteAgentFirewallViewStateMarksStaleObservation(t *testing.T) {
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.UpsertFirewallStateAt(context.Background(), "node_1", types.FirewallStateRunning, time.Now().Add(-2*firewallStateMaxAge), ""); err != nil {
		t.Fatal(err)
	}
	state := NewAgentFirewallState("node_1", store)
	stub := &stubAgentFirewall{detectState: types.FirewallStateStopped}
	withStubFirewall(t, stub)

	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", View: types.FirewallViewState, RemainingMillis: 5000}, state)
	if !result.OK || result.Status.State != types.FirewallStateRunning {
		t.Fatalf("result = %+v, want the stored observation", result)
	}
	if !result.Status.NeedsRefresh {
		t.Fatal("an observation older than the freshness window must be marked stale")
	}
	if stub.detected {
		t.Fatal("a stale observation is still served, the page decides whether to refresh")
	}
}

func TestExecuteAgentFirewallViewIgnoredWithWrite(t *testing.T) {
	// View 与规则变更同时出现时忽略 View，按变更执行。
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Change: &change, View: types.FirewallViewState, RemainingMillis: 5000}, nil)
	if !result.OK || len(stub.applied) != 1 || stub.detected {
		t.Fatalf("result = %+v applied = %+v detected = %v, want the change applied and View ignored", result, stub.applied, stub.detected)
	}
}

func TestExecuteAgentFirewallApply(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zone: "public", Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Change: &change, RemainingMillis: 5000}, nil)
	if !result.OK || len(stub.applied) != 1 {
		t.Fatalf("result = %+v applied = %+v, want one applied change", result, stub.applied)
	}
}

func TestExecuteAgentFirewallErrorMapping(t *testing.T) {
	withStubFirewall(t, &stubAgentFirewall{applyErr: &systemfirewall.Error{Code: http.StatusUnprocessableEntity, Message: "该规则不存在，无需移除"}})
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationRemove, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "9999", Protocol: types.FirewallProtocolTCP,
	}}
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Change: &change, RemainingMillis: 5000}, nil)
	if result.OK || result.Code != http.StatusUnprocessableEntity || !strings.Contains(result.Error, "该规则不存在") {
		t.Fatalf("result = %+v, want ok=false with the node's code and message", result)
	}

	withStubFirewall(t, &stubAgentFirewall{statusErr: errors.New("boom")})
	result = executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_2", Zone: "public", RemainingMillis: 5000}, nil)
	if result.OK || result.Code != http.StatusBadGateway {
		t.Fatalf("result = %+v, want ok=false with 502 for generic errors", result)
	}
}

func TestExecuteAgentFirewallSkipsExpiredRequest(t *testing.T) {
	stub := &stubAgentFirewall{}
	withStubFirewall(t, stub)
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_1", Zone: "public", RemainingMillis: 0}, nil)
	if result.OK || !strings.Contains(result.Error, "剩余时间不足") {
		t.Fatalf("result = %+v, want a skipped expired request", result)
	}
	if stub.statusZone != "" {
		t.Fatal("expired request still touched firewalld")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	result = executeAgentFirewall(ctx, types.AgentFirewallRequest{ID: "req_2", Zone: "public", RemainingMillis: 5000}, nil)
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

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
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

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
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

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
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
	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
		t.Fatalf("drain against old control center = %v, want nil", err)
	}
}

func TestDrainAgentFirewallWithoutRequests(t *testing.T) {
	stub := &stubAgentFirewall{}
	withStubFirewall(t, stub)
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, nil, &batches)
	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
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

	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(batches) != 0 {
		t.Fatalf("reported = %+v, want expired requests skipped without a report", batches)
	}
	if stub.statusZone != "" || len(stub.applied) != 0 {
		t.Fatal("firewalld was touched for expired requests")
	}
}

func TestExecuteAgentFirewallSetRunning(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	running := false
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := executeAgentFirewall(ctx, types.AgentFirewallRequest{ID: "req_state", Running: &running, RemainingMillis: 5000}, nil)
	if !result.OK || result.Status.State != types.FirewallStateStopped {
		t.Fatalf("result = %+v, want stopped status", result)
	}
	if len(stub.confirmed) != 1 || stub.confirmed[0] {
		t.Fatalf("confirmed = %v, want one explicit false through the confirm-only path", stub.confirmed)
	}
	if len(stub.running) != 0 {
		t.Fatalf("toggle used the legacy SetRunning path: %v", stub.running)
	}
	if stub.confirmDeadline.IsZero() {
		t.Fatal("SetRunningConfirm context carried no deadline")
	}
}

func TestExecuteAgentFirewallSetRunningPublishesObservation(t *testing.T) {
	// 确认后立即发布进程内观测：即使后台写入尚未落盘，查询也返回新状态。
	status := types.FirewallStatus{State: types.FirewallStateRunning, Zones: []string{}, Rules: []types.FirewallRule{}}
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	state := NewAgentFirewallState("node_1", store)
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	running := true
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_state", Running: &running, RemainingMillis: 5000}, state)
	if !result.OK || result.Status.State != types.FirewallStateRunning {
		t.Fatalf("result = %+v, want running status", result)
	}
	if len(stub.confirmed) != 1 || !stub.confirmed[0] {
		t.Fatalf("confirmed = %v, want one explicit true", stub.confirmed)
	}
	got, err := state.GetState(context.Background())
	if err != nil || got.State != types.FirewallStateRunning {
		t.Fatalf("GetState = %+v err = %v, want the confirmed state from memory", got, err)
	}
}

func TestExecuteAgentFirewallSetRunningFailureDoesNotPublish(t *testing.T) {
	// 确认失败时不发布观测：状态不确定，由周期采样对账。
	store, err := storage.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	state := NewAgentFirewallState("node_1", store)
	stub := &stubAgentFirewall{
		status:               types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}},
		setRunningConfirmErr: errors.New("systemctl 失败"),
	}
	withStubFirewall(t, stub)
	running := true
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_state", Running: &running, RemainingMillis: 5000}, state)
	if result.OK {
		t.Fatalf("result = %+v, want a failed confirm", result)
	}
	if _, err := state.GetState(context.Background()); err == nil {
		t.Fatal("a failed confirm must not publish an observation")
	}
}

func TestExecuteAgentFirewallRejectsChangeAndRunning(t *testing.T) {
	stub := &stubAgentFirewall{}
	withStubFirewall(t, stub)
	running := true
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd}
	result := executeAgentFirewall(context.Background(), types.AgentFirewallRequest{ID: "req_conflict", Change: &change, Running: &running, RemainingMillis: 5000}, nil)
	if result.OK || result.Code != http.StatusBadRequest || !strings.Contains(result.Error, "不能同时") {
		t.Fatalf("result = %+v, want 400 conflict", result)
	}
	if len(stub.running) != 0 || len(stub.confirmed) != 0 || len(stub.applied) != 0 || stub.statusZone != "" {
		t.Fatalf("conflicting request touched firewalld: running=%v confirmed=%v applied=%v zone=%q", stub.running, stub.confirmed, stub.applied, stub.statusZone)
	}
}

func TestDrainAgentFirewallRoundTripRunning(t *testing.T) {
	status := types.FirewallStatus{State: types.FirewallStateStopped, Zones: []string{}, Rules: []types.FirewallRule{}}
	stub := &stubAgentFirewall{status: status}
	withStubFirewall(t, stub)
	running := false
	requests := []types.AgentFirewallRequest{{ID: "req_state", Running: &running, RemainingMillis: 5000}}
	var batches [][]types.AgentFirewallResult
	server := newFirewallServer(t, requests, &batches)
	if err := drainAgentFirewall(context.Background(), server.Client(), server.URL, "test-token", nil); err != nil {
		t.Fatalf("drain: %v", err)
	}
	if len(batches) != 1 || len(batches[0]) != 1 || !batches[0][0].OK || batches[0][0].ID != "req_state" {
		t.Fatalf("reported = %+v, want one ok running result", batches)
	}
	if len(stub.confirmed) != 1 || stub.confirmed[0] || stub.confirmDeadline.IsZero() {
		t.Fatalf("confirmed = %v deadline = %v, want explicit false with deadline", stub.confirmed, stub.confirmDeadline)
	}
	if len(stub.running) != 0 {
		t.Fatalf("drain used the legacy SetRunning path: %v", stub.running)
	}
}
