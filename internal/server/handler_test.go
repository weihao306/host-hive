package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"host-hive/internal/storage"

	"github.com/gin-gonic/gin"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// newTestServer 创建使用临时 SQLite 数据库的 Server，测试结束后自动关闭。
func newTestServer(t *testing.T) *Server {
	t.Helper()

	store, err := storage.Open(filepath.Join(t.TempDir(), "host-hive.db"))
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})

	return &Server{
		store:  store,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func newTestRouter(t *testing.T) *gin.Engine {
	t.Helper()

	router, err := newRouter(newTestServer(t))
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	return router
}

func serveGet(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
	return response
}

func TestHealthzReturnsDashboardShape(t *testing.T) {
	response := serveGet(t, newTestRouter(t), "/healthz")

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

func TestFaviconReturnsNoContent(t *testing.T) {
	response := serveGet(t, newTestRouter(t), "/favicon.ico")

	if response.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusNoContent)
	}
}

func TestWebPagesAreServed(t *testing.T) {
	router := newTestRouter(t)

	tests := []struct {
		name string
		path string
	}{
		{name: "overview", path: "/"},
		{name: "nodes", path: "/nodes"},
		{name: "node detail", path: "/nodes/local"},
		{name: "node websites", path: "/nodes/local/websites"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := serveGet(t, router, tt.path)
			if response.Code != http.StatusOK {
				t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
			}
			if contentType := response.Header().Get("Content-Type"); !strings.HasPrefix(contentType, "text/html") {
				t.Fatalf("content type = %q, want text/html", contentType)
			}
		})
	}

	response := serveGet(t, router, "/nodes/local")
	if !strings.Contains(response.Body.String(), `id="websites-nav"`) {
		t.Fatal("node detail should contain website navigation")
	}

	websites := serveGet(t, router, "/nodes/local/websites").Body.String()
	for _, item := range []string{"概览", "网站", "数据库", "文件", "监控", "计划任务", "安全", "管理员", "包管理器安装", "添加网站", "域名", "URL 地址", "发送主机", "URL Rewrite"} {
		if !strings.Contains(websites, item) {
			t.Errorf("website page sidebar should contain %q", item)
		}
	}
}
