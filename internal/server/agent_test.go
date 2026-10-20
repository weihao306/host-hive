package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAgentEnrollmentHeartbeatAndRevocation(t *testing.T) {
	s := newTestServer(t)
	if err := s.store.CreateEnrollment(t.Context(), "enroll-secret", time.Now().Add(time.Hour)); err != nil {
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
