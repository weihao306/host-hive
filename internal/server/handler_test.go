package server

import (
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	fileapi "host-hive/internal/server/files"
	"host-hive/internal/server/websites"
	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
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
	s.auth = auth.New(store)
	s.initAgents()
	s.website = websites.New(store, s.logger, websiteops.WebsiteManager{}, s.agents.NotifyTask)
	s.files = fileapi.New(store, s.logger, func() bool { return s.allowInsecureAgentConnections })
	s.initFeatures()
	t.Cleanup(s.files.Close)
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
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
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
	// 页面入口统一是 Svelte 应用的 shell，具体页面由浏览器端按路径渲染。
	if body := login.Body.String(); !strings.Contains(body, `id="app"`) {
		t.Error("login page should contain the Svelte app mount point")
	}
}

// TestBundledAssetsAreServed 确认嵌入的 Vite 构建产物可访问，且不需要会话（登录页同样依赖这些资源）。
func TestBundledAssetsAreServed(t *testing.T) {
	router, err := newRouter(newTestServer(t))
	if err != nil {
		t.Fatal(err)
	}
	entries, err := fs.ReadDir(webFiles, "web/assets")
	if err != nil {
		t.Fatalf("read embedded assets: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("embedded assets are empty; run the frontend build first")
	}
	for _, entry := range entries {
		path := "/assets/" + entry.Name()
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want %d", path, response.Code, http.StatusOK)
		}
		// 文件名含内容哈希，可按不可变资源长期缓存，重复访问无需重新下载。
		if cache := response.Header().Get("Cache-Control"); cache != "public, max-age=31536000, immutable" {
			t.Errorf("GET %s Cache-Control = %q, want immutable long cache", path, cache)
		}
	}
	missing := httptest.NewRecorder()
	router.ServeHTTP(missing, httptest.NewRequest(http.MethodGet, "/assets/not-present.js", nil))
	if missing.Code != http.StatusNotFound {
		t.Errorf("GET /assets/not-present.js = %d, want 404", missing.Code)
	}
	// 缺失资源不应设置长缓存，避免浏览器负缓存阻碍后续重试。
	if cache := missing.Header().Get("Cache-Control"); cache != "" {
		t.Errorf("GET /assets/not-present.js Cache-Control = %q, want empty", cache)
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
		{name: "website edit", path: "/nodes/local/websites/site_1/edit"},
		{name: "node tasks", path: "/nodes/local/tasks"},
		{name: "settings", path: "/settings"},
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
			// 页面 shell 引用带哈希的资源名，必须每次重新获取，避免部署后引用旧资源。
			if cache := response.Header().Get("Cache-Control"); cache != "no-cache" {
				t.Fatalf("cache control = %q, want no-cache", cache)
			}
			// 所有页面路径统一返回 Svelte 应用 shell，浏览器端按路径渲染对应页面。
			if body := response.Body.String(); !strings.Contains(body, `id="app"`) {
				t.Errorf("%s should contain the Svelte app mount point", tt.path)
			}
		})
	}

	// 未登录访问受保护页面时仍重定向到登录页。
	for _, tt := range tests {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, tt.path, nil))
		if response.Code != http.StatusSeeOther || response.Header().Get("Location") != "/login" {
			t.Errorf("%s without session = %d location %q, want 303 /login",
				tt.path, response.Code, response.Header().Get("Location"))
		}
	}
}
