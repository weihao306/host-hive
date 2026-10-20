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
	"time"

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

	s := &Server{
		store:  store,
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	username, _, initialized, err := store.InitializeAuth(t.Context())
	if err != nil || !initialized {
		t.Fatalf("initialize test auth: initialized=%v err=%v", initialized, err)
	}
	if err := store.ChangeAuth(t.Context(), "testuser", "testpassword0001"); err != nil {
		t.Fatal(err)
	}
	_ = username
	return s
}

func newTestRouter(t *testing.T) *gin.Engine {
	t.Helper()

	s := newTestServer(t)
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	return router
}

func serveGet(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()

	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	handler.ServeHTTP(response, request)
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

func TestUnauthenticatedRequestsAreRejected(t *testing.T) {
	router, err := newRouter(newTestServer(t))
	if err != nil {
		t.Fatal(err)
	}
	api := serveGet(t, router, "/api/nodes")
	if api.Code != http.StatusUnauthorized {
		t.Fatalf("API status = %d, want 401", api.Code)
	}
	page := httptest.NewRecorder()
	router.ServeHTTP(page, httptest.NewRequest(http.MethodGet, "/", nil))
	if page.Code != http.StatusSeeOther || page.Header().Get("Location") != "/login" {
		t.Fatalf("page response = %d location %q", page.Code, page.Header().Get("Location"))
	}
	login := httptest.NewRecorder()
	router.ServeHTTP(login, httptest.NewRequest(http.MethodGet, "/login", nil))
	if login.Code != http.StatusOK {
		t.Fatalf("login page status = %d", login.Code)
	}
	for _, expected := range []string{"登录控制台", "用户名", "请输入登录密码", "password-toggle", "role=\"alert\"", "SERVER MANAGEMENT"} {
		if !strings.Contains(login.Body.String(), expected) {
			t.Errorf("login page missing %q", expected)
		}
	}
}

func TestAuthenticatedBusinessAssetsOnly(t *testing.T) {
	router, err := newRouter(newTestServer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/static/nodes.js", "/static/theme.css"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		want := http.StatusUnauthorized
		if path == "/static/theme.css" {
			want = http.StatusOK
		}
		if response.Code != want {
			t.Errorf("GET %s = %d, want %d", path, response.Code, want)
		}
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
	for _, path := range []string{"/settings", "/nodes"} {
		body := serveGet(t, router, path).Body.String()
		if !strings.Contains(body, `href="/settings"`) {
			t.Errorf("%s page should include the settings navigation entry", path)
		}
		if !strings.Contains(body, `id="logout-button"`) {
			t.Errorf("%s page should include the account menu trigger", path)
		}
	}

	for _, path := range []string{"/", "/nodes", "/nodes/local", "/nodes/local/websites", "/settings"} {
		body := serveGet(t, router, path).Body.String()
		if count := strings.Count(body, `src="/static/account.js"`); count != 1 {
			t.Errorf("%s includes account.js %d times, want 1", path, count)
		}
	}
}
