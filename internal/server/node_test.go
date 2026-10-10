package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestMetricsReturnsNodeArray(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/api/node/metrics", (&Server{}).Metrics)

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/node/metrics", nil)
	router.ServeHTTP(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
	}
	var nodes []struct {
		ID      string `json:"id"`
		Metrics struct {
			CPUCount int `json:"cpu_count"`
		} `json:"metrics"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("response is not a JSON node array: %v; body: %s", err, response.Body)
	}
	if len(nodes) == 0 {
		t.Fatal("response contains no nodes")
	}
	if nodes[0].ID != "local" {
		t.Errorf("node id = %q, want %q", nodes[0].ID, "local")
	}
	if nodes[0].Metrics.CPUCount <= 0 {
		t.Errorf("cpu_count = %d, want a positive value", nodes[0].Metrics.CPUCount)
	}
}
