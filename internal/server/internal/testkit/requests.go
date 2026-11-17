package testkit

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"host-hive/internal/server/auth"
)

// EnrollAgent 注册一个 Agent 节点并上报心跳，返回节点 ID 和凭据。
func EnrollAgent(t *testing.T, router http.Handler, nginxInstalled bool) (string, string) {
	t.Helper()
	request := httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(`{"token":"website-enroll","node":{"name":"edge","hostname":"edge-1","os":"Linux","arch":"amd64","metrics":{"cpu_count":2,"load_average":[0,0,0]}}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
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
	heartbeat := `{"id":"` + enrolled.NodeID + `","name":"edge","hostname":"edge-1","metrics":{"cpu_count":2,"load_average":[0,0,0]}`
	if nginxInstalled {
		heartbeat += `,"nginx":{"installed":true,"running":true,"enabled":true,"version":"1.26.2","install_methods":["package_manager"]}`
	}
	heartbeat += `}`
	request = httptest.NewRequest(http.MethodPut, "/api/agent/heartbeat", strings.NewReader(heartbeat))
	request.Header.Set("Authorization", "Bearer "+enrolled.Credential)
	request.Header.Set("Content-Type", "application/json")
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d body=%s", response.Code, response.Body)
	}
	return enrolled.NodeID, enrolled.Credential
}

func ConsoleRequest(t *testing.T, router http.Handler, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func AgentRequest(t *testing.T, router http.Handler, method, path, credential, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+credential)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}
