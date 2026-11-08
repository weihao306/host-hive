package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

// newFileTestRouter 返回绑定了本机节点和文件白名单的路由。
// 白名单指向临时目录，避免测试读写宿主真实文件。
func newFileTestRouter(t *testing.T) (*Server, *gin.Engine, string) {
	t.Helper()
	s := newTestServer(t)
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := s.store.SaveNode(t.Context(), types.Node{
		ID: localNodeID, Name: "local", Hostname: "file-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}},
	}); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatalf("build router: %v", err)
	}
	return s, router, root
}

func fileConsoleRequest(t *testing.T, router http.Handler, method, target string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, target, strings.NewReader(string(body)))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://example.com")
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	return response
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestListFilesSortsAndFiltersHidden(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	writeTestFile(t, filepath.Join(root, "b.txt"), "hello")
	writeTestFile(t, filepath.Join(root, ".hidden"), "secret")
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, "Zdir"), 0o755); err != nil {
		t.Fatal(err)
	}

	target := "/api/nodes/local/files?path=" + url.QueryEscape(root)
	response := fileConsoleRequest(t, router, http.MethodGet, target, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var list types.FileList
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Path != root {
		t.Fatalf("path=%q want %q", list.Path, root)
	}
	if list.HiddenCount != 1 {
		t.Fatalf("hidden_count=%d want 1", list.HiddenCount)
	}
	names := make([]string, 0, len(list.Entries))
	for _, entry := range list.Entries {
		names = append(names, entry.Name)
	}
	want := []string{"adir", "Zdir", "b.txt"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("names=%v want %v", names, want)
	}
	if list.DirCount != 2 || list.FileCount != 1 || list.FileSize != 5 {
		t.Fatalf("counts dir=%d file=%d size=%d", list.DirCount, list.FileCount, list.FileSize)
	}
	if list.Mount.Path == "" {
		t.Fatal("mount info missing")
	}

	response = fileConsoleRequest(t, router, http.MethodGet, target+"&show_hidden=1", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Entries) != 4 || list.HiddenCount != 0 {
		t.Fatalf("entries=%d hidden=%d want 4/0", len(list.Entries), list.HiddenCount)
	}
}

func TestListFilesDefaultRootAndRejectsOutsideWhitelist(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	writeTestFile(t, filepath.Join(root, "a.txt"), "a")

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("default root status=%d body=%s", response.Code, response.Body)
	}

	outside := t.TempDir()
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(outside), nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("outside status=%d want 403 body=%s", response.Code, response.Body)
	}

	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path=relative", nil)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("relative status=%d want 400 body=%s", response.Code, response.Body)
	}

	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(filepath.Join(root, "missing")), nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing status=%d want 404 body=%s", response.Code, response.Body)
	}

	filePath := filepath.Join(root, "a.txt")
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(filePath), nil)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("file as directory status=%d want 400 body=%s", response.Code, response.Body)
	}
}

func TestListFilesRejectsSymlinkEscape(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	outside := t.TempDir()
	writeTestFile(t, filepath.Join(outside, "secret.txt"), "secret")
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(filepath.Join(root, "escape")), nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("symlink escape status=%d want 403 body=%s", response.Code, response.Body)
	}
}

func TestDownloadFile(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "download.txt")
	writeTestFile(t, path, "payload")

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/download?path="+url.QueryEscape(path), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	if response.Body.String() != "payload" {
		t.Fatalf("body=%q", response.Body.String())
	}
	if disposition := response.Header().Get("Content-Disposition"); !strings.Contains(disposition, "download.txt") {
		t.Fatalf("disposition=%q", disposition)
	}

	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/download?path="+url.QueryEscape(root), nil)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("directory status=%d want 400 body=%s", response.Code, response.Body)
	}
}

func TestGetFileStatSummarizesDirectory(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	writeTestFile(t, filepath.Join(root, "one.txt"), "12345")
	writeTestFile(t, filepath.Join(root, "sub", "two.txt"), "123")

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/stat?path="+url.QueryEscape(root), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var stat types.FileStat
	if err := json.Unmarshal(response.Body.Bytes(), &stat); err != nil {
		t.Fatal(err)
	}
	if stat.Type != "dir" || stat.FileCount != 2 || stat.DirCount != 1 || stat.TotalSize != 8 || stat.Truncated {
		t.Fatalf("stat=%+v", stat)
	}
	if stat.Mode == "" || stat.Owner == "" {
		t.Fatalf("mode/owner missing: %+v", stat)
	}

	filePath := filepath.Join(root, "one.txt")
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/stat?path="+url.QueryEscape(filePath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("file status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &stat); err != nil {
		t.Fatal(err)
	}
	if stat.Type != "file" || stat.Size != 5 {
		t.Fatalf("file stat=%+v", stat)
	}
}

func TestFileSettingsDefaultsAndValidation(t *testing.T) {
	s := newTestServer(t)
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.store.SaveNode(t.Context(), types.Node{
		ID: localNodeID, Name: "local", Hostname: "file-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/settings", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var settings types.FileSettings
	if err := json.Unmarshal(response.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.Enabled || settings.DefaultRoot != "/" || len(settings.Whitelist) != 1 || settings.Whitelist[0].Path != "/" {
		t.Fatalf("defaults=%+v", settings)
	}

	root := t.TempDir()
	body := `{"enabled":true,"default_root":` + strconvQuote(root) + `,"whitelist":[{"path":` + strconvQuote(root) + `,"read_only":true}]}`
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/settings", []byte(body))
	if response.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if settings.DefaultRoot != root || len(settings.Whitelist) != 1 || !settings.Whitelist[0].ReadOnly {
		t.Fatalf("saved=%+v", settings)
	}

	cases := []struct {
		name string
		body string
	}{
		{"empty enabled", `{"enabled":true,"default_root":"/","whitelist":[]}`},
		{"default outside", `{"enabled":true,"default_root":"/etc","whitelist":[{"path":"/tmp"}]}`},
		{"relative", `{"enabled":true,"default_root":"/","whitelist":[{"path":"tmp"}]}`},
		{"duplicate", `{"enabled":true,"default_root":"/","whitelist":[{"path":"/tmp"},{"path":"/tmp/"}]}`},
	}
	for _, tc := range cases {
		response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/settings", []byte(tc.body))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("%s status=%d want 400 body=%s", tc.name, response.Code, response.Body)
		}
	}

	// 写请求缺少 Origin 时拒绝。
	request := httptest.NewRequest(http.MethodPut, "/api/nodes/local/files/settings", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("missing origin status=%d want 403", recorder.Code)
	}
}

func TestFileFeatureRequiresLocalNodeAndEnabledSetting(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	if err := s.store.SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: false, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}},
	}); err != nil {
		t.Fatal(err)
	}
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files", nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("disabled status=%d want 403 body=%s", response.Code, response.Body)
	}

	if err := s.store.SaveNode(t.Context(), types.Node{
		ID: "agent-1", Name: "agent", Hostname: "agent-host",
		ConnectionType: "agent", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/agent-1/files", nil)
	if response.Code != http.StatusNotImplemented {
		t.Fatalf("agent status=%d want 501 body=%s", response.Code, response.Body)
	}
}

// strconvQuote 生成 JSON 字符串字面量，避免测试中手写转义。
func strconvQuote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
