package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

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
