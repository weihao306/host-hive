package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func TestAgentEnrollmentHeartbeatAndRevocation(t *testing.T) {
	s := newTestServer(t)
	if err := s.store.CreateEnrollment(t.Context(), "enroll-secret", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	engine, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(`{"token":"enroll-secret","node":{"name":"edge","hostname":"edge-1","os":"Linux","arch":"amd64","metrics":{"cpu_count":2,"load_average":[0,0,0]}}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("enroll status=%d body=%s", response.Code, response.Body)
	}
	var enrolled struct {
		NodeID     string `json:"node_id"`
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(enrolled.NodeID, "agent_") || enrolled.Credential == "" {
		t.Fatalf("invalid enrollment response: %#v", enrolled)
	}

	body := `{"id":"` + enrolled.NodeID + `","name":"edge","hostname":"edge-1","metrics":{"cpu_count":4,"load_average":[0,0,0]}}`
	request = httptest.NewRequest(http.MethodPut, "/api/agent/heartbeat", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d body=%s", response.Code, response.Body)
	}
	node, err := s.store.GetNode(t.Context(), enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.ConnectionType != "agent" || node.Status != "online" || node.Metrics.CPUCount != 4 {
		t.Fatalf("stored node=%#v", node)
	}

	// An administrator can create a fixed package-manager task; the Agent claims it separately.
	node.Nginx.InstallMethods = []string{"package_manager"}
	if err := s.store.SaveAgentNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.CreateNginxInstallTask(t.Context(), enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodGet, "/api/agent/tasks/next", nil)
	request.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	var heartbeat struct {
		Task *struct {
			ID     string `json:"id"`
			Type   string `json:"type"`
			Method string `json:"method"`
		} `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &heartbeat); err != nil || heartbeat.Task == nil || heartbeat.Task.ID != task.ID {
		t.Fatalf("claimed task=%#v err=%v body=%s", heartbeat, err, response.Body)
	}
	request = httptest.NewRequest(http.MethodPut, "/api/agent/tasks/"+task.ID, strings.NewReader(`{"status":"succeeded"}`))
	request.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("task result status=%d body=%s", response.Code, response.Body)
	}
	storedTask, err := s.store.LatestAgentTask(t.Context(), enrolled.NodeID)
	if err != nil || storedTask.Status != "succeeded" {
		t.Fatalf("stored task=%#v err=%v", storedTask, err)
	}

	node.Nginx.Installed = true
	if err := s.store.SaveAgentNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	startTask, err := s.store.CreateNginxStartTask(t.Context(), enrolled.NodeID)
	if err != nil || startTask.Type != "nginx.start" {
		t.Fatalf("start task=%#v err=%v", startTask, err)
	}
	latestTask, err := s.store.LatestAgentTask(t.Context(), enrolled.NodeID)
	if err != nil || latestTask.ID != startTask.ID {
		t.Fatalf("latest task=%#v err=%v", latestTask, err)
	}

	request = httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(`{"token":"enroll-secret","node":{"name":"edge-again","hostname":"edge-2"}}`))
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("single-use enrollment status=%d body=%s", response.Code, response.Body)
	}

	if err := s.store.RevokeAgent(t.Context(), enrolled.NodeID); err != nil {
		t.Fatal(err)
	}
	request = httptest.NewRequest(http.MethodPut, "/api/agent/heartbeat", strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	engine.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("revoked heartbeat status=%d", response.Code)
	}
}

// TestAgentTaskWaitParsing 验证长轮询等待参数：缺省、非法和负值按不等待处理，超过上限时收敛。
func TestAgentTaskWaitParsing(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"", 0}, {"abc", 0}, {"-5", 0}, {"0", 0}, {"25", 25 * time.Second}, {" 30 ", 30 * time.Second}, {"999", maxAgentTaskWait},
	} {
		if got := agentTaskWait(tc.raw); got != tc.want {
			t.Errorf("agentTaskWait(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// TestAgentTaskClaimLongPoll 验证长轮询领取任务：没有任务时挂起并按超时返回空结果，
// 管理员排队任务后挂起的请求被立即唤醒并领取到该任务；登记簿在请求结束后不残留等待者。
func TestAgentTaskClaimLongPoll(t *testing.T) {
	s, router := newWebsiteTestRouter(t)
	if err := s.store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := enrollWebsiteAgent(t, router, true)

	// 没有任务时长轮询挂起至超时，再返回与旧 Agent 兼容的空结果。
	started := time.Now()
	idle := agentRequest(t, router, http.MethodGet, "/api/agent/tasks/next?wait=1", credential, "")
	if idle.Code != http.StatusOK || !strings.Contains(idle.Body.String(), `"task":null`) {
		t.Fatalf("idle long poll status=%d body=%s", idle.Code, idle.Body)
	}
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond {
		t.Fatalf("idle long poll returned after %v, want it to hold until the timeout", elapsed)
	}
	if s.taskWake == nil || len(s.taskWake.waiters) != 0 {
		t.Fatalf("waiter registry leaked after idle poll: %#v", s.taskWake.waiters)
	}

	// 长轮询挂起期间排队 Nginx 重载任务：请求应被唤醒并领取到该任务，而不是等到 wait 超时。
	results := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		results <- agentRequest(t, router, http.MethodGet, "/api/agent/tasks/next?wait=10", credential, "")
	}()
	// 轮询等待者登记，确认请求已挂起后才排队任务，覆盖唤醒路径而不是入队前的首次查询。
	registered := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.taskWake.mu.Lock()
		registered = len(s.taskWake.waiters[nodeID]) == 1
		s.taskWake.mu.Unlock()
		if registered {
			break
		}
	}
	if !registered {
		t.Fatal("long poll did not register a waiter")
	}
	reload := consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/nginx/reload", `{"confirmed":true}`)
	if reload.Code != http.StatusAccepted {
		t.Fatalf("queue reload status=%d body=%s", reload.Code, reload.Body)
	}
	var response *httptest.ResponseRecorder
	select {
	case response = <-results:
	case <-time.After(8 * time.Second):
		t.Fatal("long poll was not woken by the queued task")
	}
	if response.Code != http.StatusOK {
		t.Fatalf("woken claim status=%d body=%s", response.Code, response.Body)
	}
	var claimed struct {
		Task *struct {
			ID   string `json:"id"`
			Type string `json:"type"`
		} `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &claimed); err != nil || claimed.Task == nil || claimed.Task.Type != "nginx.reload" {
		t.Fatalf("woken claim task=%#v err=%v body=%s", claimed, err, response.Body)
	}
	if len(s.taskWake.waiters) != 0 {
		t.Fatalf("waiter registry leaked after woken poll: %#v", s.taskWake.waiters)
	}
}

// TestAgentTaskClaimReturnsOnNonTaskWake 验证非任务唤醒的长轮询语义：
// 挂起的领取请求被唤醒（如证书文件读取请求下发）且重新查询后仍无任务时，
// 立即返回 task:null 且 wake:true，而不是继续挂起到超时；登记簿不残留等待者。
func TestAgentTaskClaimReturnsOnNonTaskWake(t *testing.T) {
	s, router := newWebsiteTestRouter(t)
	if err := s.store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := enrollWebsiteAgent(t, router, true)

	results := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		results <- agentRequest(t, router, http.MethodGet, "/api/agent/tasks/next?wait=10", credential, "")
	}()
	// 轮询等待者登记，确认请求已挂起后再发送非任务唤醒，覆盖唤醒路径。
	registered := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		s.taskWake.mu.Lock()
		registered = len(s.taskWake.waiters[nodeID]) == 1
		s.taskWake.mu.Unlock()
		if registered {
			break
		}
	}
	if !registered {
		t.Fatal("long poll did not register a waiter")
	}
	started := time.Now()
	s.wakeAgentTasks(nodeID)
	var response *httptest.ResponseRecorder
	select {
	case response = <-results:
	case <-time.After(3 * time.Second):
		t.Fatal("claim did not return after a non-task wake")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("claim returned %v after wake, want it to return immediately", elapsed)
	}
	if response.Code != http.StatusOK {
		t.Fatalf("woken claim status=%d body=%s", response.Code, response.Body)
	}
	var claimed struct {
		Task *struct {
			ID string `json:"id"`
		} `json:"task"`
		Wake bool `json:"wake"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &claimed); err != nil {
		t.Fatalf("decode woken claim body=%s: %v", response.Body, err)
	}
	if claimed.Task != nil || !claimed.Wake {
		t.Fatalf("woken claim task=%#v wake=%v body=%s", claimed.Task, claimed.Wake, response.Body)
	}
	if len(s.taskWake.waiters) != 0 {
		t.Fatalf("waiter registry leaked after woken poll: %#v", s.taskWake.waiters)
	}
}

// TestNotifyAgentTaskOnlyWakesImmediate 验证按任务下发方式决定是否唤醒长轮询：
// 即时任务入队后立即唤醒该节点的等待者；后台任务不唤醒，等 Agent 的轮询周期自然领取。
func TestNotifyAgentTaskOnlyWakesImmediate(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "agent_dispatch", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{Installed: true, InstallMethods: []string{"package_manager"}}}
	if err := s.store.SaveAgentNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	wakes := s.agentTaskWakes()
	wake := wakes.subscribe(node.ID)
	defer wakes.unsubscribe(node.ID, wake)

	background, err := s.store.CreateAgentTask(t.Context(), storage.AgentTaskParams{NodeID: node.ID, Type: "nginx.reload", Dispatch: types.AgentTaskDispatchBackground})
	if err != nil {
		t.Fatal(err)
	}
	s.notifyAgentTask(background)
	select {
	case <-wake:
		t.Fatal("background task woke the long poll")
	default:
	}

	immediate, err := s.store.CreateAgentTask(t.Context(), storage.AgentTaskParams{NodeID: node.ID, Type: "nginx.stop"})
	if err != nil {
		t.Fatal(err)
	}
	s.notifyAgentTask(immediate)
	select {
	case <-wake:
	case <-time.After(time.Second):
		t.Fatal("immediate task did not wake the long poll")
	}
}

func TestAdminCanFailStaleAgentTask(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "agent_stale", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{InstallMethods: []string{"package_manager"}}}
	if err := s.store.SaveAgentNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.CreateNginxInstallTask(t.Context(), node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.ClaimAgentTask(t.Context(), node.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/nodes/"+node.ID+"/tasks/"+task.ID+"/fail-stale", strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusConflict {
		t.Fatalf("recent task recovery status = %d body = %s, want conflict", res.Code, res.Body)
	}
}

func TestBatchEnrollmentCanRegisterMultipleNodesAndBeRevoked(t *testing.T) {
	s := newTestServer(t)
	if err := s.store.CreateEnrollment(t.Context(), "batch-secret", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"batch-a", "batch-b"} {
		body := `{"token":"batch-secret","node":{"name":"` + name + `","hostname":"` + name + `","os":"Linux","arch":"amd64"}}`
		req := httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusCreated {
			t.Fatalf("batch enrollment status=%d body=%s", res.Code, res.Body)
		}
	}
	var info []struct {
		ID     string     `json:"id"`
		Mode   string     `json:"mode"`
		UsedAt *time.Time `json:"used_at"`
	}
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/agents/enrollment", nil)
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("list enrollment status=%d", res.Code)
	}
	if err := json.Unmarshal(res.Body.Bytes(), &info); err != nil {
		t.Fatal(err)
	}
	if len(info) != 1 || info[0].Mode != "batch" || info[0].UsedAt != nil {
		t.Fatalf("enrollment info=%#v", info)
	}
	if err := s.store.RevokeEnrollment(t.Context(), info[0].ID); err != nil {
		t.Fatal(err)
	}
	body := `{"token":"batch-secret","node":{"name":"batch-c","hostname":"batch-c"}}`
	req = httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	res = httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("revoked batch enroll status=%d", res.Code)
	}
}

func TestPendingAgentRequiresApprovalBeforeHeartbeat(t *testing.T) {
	s := newTestServer(t)
	if err := s.store.CreateApprovalEnrollment(t.Context(), "approval-secret", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(`{"token":"approval-secret","node":{"name":"edge","hostname":"edge-1","os":"Linux","arch":"amd64","metrics":{"cpu_count":8}}}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusCreated {
		t.Fatalf("enroll status=%d body=%s", res.Code, res.Body)
	}
	var enrolled struct {
		NodeID     string `json:"node_id"`
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.GetNode(t.Context(), enrolled.NodeID); err == nil {
		t.Fatal("pending node should not be returned as an accepted node")
	}

	req = httptest.NewRequest(http.MethodPut, "/api/agent/heartbeat", strings.NewReader(`{"id":"`+enrolled.NodeID+`","name":"edge","hostname":"edge-1","metrics":{"cpu_count":16}}`))
	req.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	req.Header.Set("Content-Type", "application/json")
	res = httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("pending heartbeat status=%d", res.Code)
	}

	if err := s.store.ApprovePendingNode(t.Context(), enrolled.NodeID); err != nil {
		t.Fatal(err)
	}
	req = httptest.NewRequest(http.MethodPut, "/api/agent/heartbeat", strings.NewReader(`{"id":"`+enrolled.NodeID+`","name":"edge","hostname":"edge-1","metrics":{"cpu_count":16}}`))
	req.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	req.Header.Set("Content-Type", "application/json")
	res = httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("approved heartbeat status=%d body=%s", res.Code, res.Body)
	}
	node, err := s.store.GetNode(t.Context(), enrolled.NodeID)
	if err != nil || node.Metrics.CPUCount != 16 {
		t.Fatalf("approved node=%#v err=%v", node, err)
	}
}

func TestDisabledAgentRejectsHeartbeat(t *testing.T) {
	s := newTestServer(t)
	if err := s.store.CreateEnrollment(t.Context(), "disable-secret", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(`{"token":"disable-secret","node":{"name":"edge","hostname":"edge-1"}}`))
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	var enrolled struct {
		NodeID     string `json:"node_id"`
		Credential string `json:"credential"`
	}
	if res.Code != http.StatusCreated {
		t.Fatalf("enroll status=%d body=%s", res.Code, res.Body)
	}
	if err := json.Unmarshal(res.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SetNodeDisabled(t.Context(), enrolled.NodeID, true); err != nil {
		t.Fatal(err)
	}
	body := `{"id":"` + enrolled.NodeID + `","name":"edge","hostname":"edge-1","metrics":{"cpu_count":99}}`
	req = httptest.NewRequest(http.MethodPut, "/api/agent/heartbeat", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	req.Header.Set("Content-Type", "application/json")
	res = httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("disabled heartbeat status=%d body=%s", res.Code, res.Body)
	}
	node, err := s.store.GetNode(t.Context(), enrolled.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	if node.Status != "disabled" || node.Metrics.CPUCount != 0 {
		t.Fatalf("disabled node was modified: %#v", node)
	}
}
