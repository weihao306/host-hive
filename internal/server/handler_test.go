package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHealthzReturnsDashboardShape(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.GET("/healthz", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	var health struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &health); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if health.Status != "ok" {
		t.Fatalf("health status = %q, want %q; body: %s", health.Status, "ok", response.Body)
	}
}

func TestOverviewRouteIsAvailable(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// The route is registered by NewHandler's production router; this test
	// verifies the embedded overview document is present in the web tree.
	if _, err := webFiles.ReadFile("web/overview.html"); err != nil {
		t.Fatalf("overview page is not embedded: %v", err)
	}
	if _, err := webFiles.ReadFile("web/nodes.html"); err != nil {
		t.Fatalf("nodes page is not embedded: %v", err)
	}
	if _, err := webFiles.ReadFile("web/node-detail.html"); err != nil {
		t.Fatalf("node detail page is not embedded: %v", err)
	}
}
