package files

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

// newFileTestRouter 返回绑定了本机节点和文件白名单的路由。
// 白名单指向临时目录，避免测试读写宿主真实文件。
func newFileTestRouter(t *testing.T) (*Handler, *gin.Engine, string) {
	t.Helper()
	s := newTestServer(t)
	if err := s.store.(*storage.Store).CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := s.store.(*storage.Store).SaveNode(t.Context(), types.Node{
		ID: localNodeID, Name: "local", Hostname: "file-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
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

func TestListFilesMarksNestedReadOnlyEntries(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	locked := filepath.Join(root, "locked")
	writeTestFile(t, filepath.Join(locked, "inside.txt"), "read only")
	writeTestFile(t, filepath.Join(root, "writable.txt"), "writable")
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}, {Path: locked, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(root), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var list types.FileList
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	for _, entry := range list.Entries {
		wantReadOnly := entry.Name == "locked"
		if entry.ReadOnly != wantReadOnly {
			t.Fatalf("entry %q read_only=%v want %v", entry.Name, entry.ReadOnly, wantReadOnly)
		}
	}

	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(locked), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("locked status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if !list.ReadOnly || len(list.Entries) != 1 || !list.Entries[0].ReadOnly {
		t.Fatalf("locked listing=%+v", list)
	}
}

func TestListFilesMarksDirectorySymlinkAndCountsItAsDirectory(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "inside.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "directory-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	fileLink := filepath.Join(root, "file-link")
	if err := os.Symlink(filepath.Join(target, "inside.txt"), fileLink); err != nil {
		t.Fatal(err)
	}

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(root), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var list types.FileList
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	var directoryLink *types.FileEntry
	for i := range list.Entries {
		if list.Entries[i].Name == "directory-link" {
			directoryLink = &list.Entries[i]
			break
		}
	}
	if directoryLink == nil {
		t.Fatal("directory symlink missing from listing")
	}
	if directoryLink.Type != "symlink" || !directoryLink.Directory || directoryLink.LinkTargetType != "dir" {
		t.Fatalf("directory symlink metadata = %+v", *directoryLink)
	}
	fileEntryLink := (*types.FileEntry)(nil)
	for i := range list.Entries {
		if list.Entries[i].Name == "file-link" {
			fileEntryLink = &list.Entries[i]
			break
		}
	}
	if fileEntryLink == nil {
		t.Fatal("file symlink missing from listing")
	}
	if fileEntryLink.Type != "symlink" || fileEntryLink.Directory || fileEntryLink.LinkTargetType != "file" {
		t.Fatalf("file symlink metadata = %+v", *fileEntryLink)
	}
	if list.DirCount != 1 || list.FileCount != 2 {
		t.Fatalf("directory/file counts = %d/%d, want 1/2 (physical directory plus symlinks)", list.DirCount, list.FileCount)
	}

	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files?path="+url.QueryEscape(link), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("list through directory symlink status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if list.Path != link || len(list.Entries) != 1 || list.Entries[0].Path != filepath.Join(link, "inside.txt") {
		t.Fatalf("listing through link = %+v", list)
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

func TestGetFileContentEditable(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "nginx.conf")
	writeTestFile(t, path, "user www www;\nworker_processes auto;\n")

	target := "/api/nodes/local/files/content?path=" + url.QueryEscape(path)
	response := fileConsoleRequest(t, router, http.MethodGet, target, nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var content types.FileContent
	if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
		t.Fatal(err)
	}
	if content.Content != "user www www;\nworker_processes auto;\n" {
		t.Fatalf("content=%q", content.Content)
	}
	if !content.Editable || content.Reason != "" {
		t.Fatalf("editable=%v reason=%q", content.Editable, content.Reason)
	}
	if content.LineCount != 2 || content.ModifiedNs == "" {
		t.Fatalf("line_count=%d modified_ns=%s", content.LineCount, content.ModifiedNs)
	}
	if content.Mode == "" || content.Owner == "" || content.Type != "file" {
		t.Fatalf("entry meta missing: %+v", content.FileEntry)
	}

	// 目录与不存在路径分别返回 400 / 404。
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(root), nil)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("directory status=%d want 400", response.Code)
	}
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(filepath.Join(root, "missing.txt")), nil)
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing status=%d want 404", response.Code)
	}
}

func TestGetFileContentBinaryAndTooLarge(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	binaryPath := filepath.Join(root, "blob.bin")
	writeTestFile(t, binaryPath, "ok\x00binary")
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(binaryPath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("binary status=%d body=%s", response.Code, response.Body)
	}
	var content types.FileContent
	if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
		t.Fatal(err)
	}
	if content.Editable || content.Reason != "binary" || content.Content != "" {
		t.Fatalf("binary result=%+v", content)
	}

	largePath := filepath.Join(root, "large.txt")
	if err := os.WriteFile(largePath, []byte(strings.Repeat("a", fileops.MaxFileContentSize+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("large status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
		t.Fatal(err)
	}
	if content.Editable || content.Reason != "too_large" || content.Size <= fileops.MaxFileContentSize {
		t.Fatalf("large result=%+v", content)
	}
	if len(content.Content) != fileops.MaxFilePreviewSize {
		t.Fatalf("large preview=%d want %d", len(content.Content), fileops.MaxFilePreviewSize)
	}

	// 大于上限的二进制内容仍按二进制处理，不返回被截断的内容。
	largeBinaryPath := filepath.Join(root, "large.bin")
	if err := os.WriteFile(largeBinaryPath, make([]byte, fileops.MaxFileContentSize+1), 0o600); err != nil {
		t.Fatal(err)
	}
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(largeBinaryPath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("large binary status=%d body=%s", response.Code, response.Body)
	}
	if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
		t.Fatal(err)
	}
	if content.Editable || content.Reason != "binary" || content.Content != "" || content.Size <= fileops.MaxFileContentSize {
		t.Fatalf("large binary result=%+v", content)
	}
}

func TestGetFileContentCountsLineEndings(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	cases := []struct {
		name    string
		content string
		lines   int
	}{
		{"empty", "", 0},
		{"lf without trailing newline", "a\nb", 2},
		{"lf with trailing newline", "a\nb\n", 2},
		{"crlf", "a\r\nb\r\n", 2},
		{"cr only", "a\rb\rc\r", 3},
		{"cr without trailing newline", "a\rb\rc", 3},
		{"blank cr lines", "\r\r", 2},
		{"blank crlf line", "\r\n", 1},
		{"mixed endings", "a\r\nb\rc\nd", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, "lines.txt")
			writeTestFile(t, path, tc.content)
			response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(path), nil)
			if response.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", response.Code, response.Body)
			}
			var content types.FileContent
			if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
				t.Fatal(err)
			}
			if content.LineCount != tc.lines {
				t.Fatalf("line_count=%d want %d", content.LineCount, tc.lines)
			}
		})
	}
}

func TestSaveFileContentUpdatesFile(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "edit.txt")
	writeTestFile(t, path, "old content")

	target := "/api/nodes/local/files/content"
	load := fileConsoleRequest(t, router, http.MethodGet, target+"?path="+url.QueryEscape(path), nil)
	if load.Code != http.StatusOK {
		t.Fatalf("load status=%d body=%s", load.Code, load.Body)
	}
	var loaded types.FileContent
	if err := json.Unmarshal(load.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"path":%s,"content":"new content\n","modified_ns":%q}`, strconvQuote(path), loaded.ModifiedNs)
	response := fileConsoleRequest(t, router, http.MethodPut, target, []byte(body))
	if response.Code != http.StatusOK {
		t.Fatalf("save status=%d body=%s", response.Code, response.Body)
	}
	var saved types.FileContent
	if err := json.Unmarshal(response.Body.Bytes(), &saved); err != nil {
		t.Fatal(err)
	}
	if saved.Content != "new content\n" || !saved.Editable || saved.LineCount != 1 {
		t.Fatalf("saved=%+v", saved)
	}
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != "new content\n" {
		t.Fatalf("disk=%q", onDisk)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("perm=%v want 600", info.Mode().Perm())
	}
}

func TestSaveFileContentConflictDetection(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "conflict.txt")
	writeTestFile(t, path, "base")

	// 修改时间基准不一致时返回 409 与磁盘现状。
	body := fmt.Sprintf(`{"path":%s,"content":"mine","modified_ns":%q}`, strconvQuote(path), strconv.FormatInt(time.Now().UnixNano(), 10))
	response := fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/content", []byte(body))
	if response.Code != http.StatusConflict {
		t.Fatalf("conflict status=%d body=%s", response.Code, response.Body)
	}
	var conflict types.FileConflict
	if err := json.Unmarshal(response.Body.Bytes(), &conflict); err != nil {
		t.Fatal(err)
	}
	if conflict.ModifiedNs == "" || conflict.Error == "" {
		t.Fatalf("conflict=%+v", conflict)
	}
	onDisk, _ := os.ReadFile(path)
	if string(onDisk) != "base" {
		t.Fatalf("conflict must not write, disk=%q", onDisk)
	}

	// 缺少基准时拒绝，不能盲目覆盖。
	body = fmt.Sprintf(`{"path":%s,"content":"mine","modified_ns":"0"}`, strconvQuote(path))
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/content", []byte(body))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("missing base status=%d want 400", response.Code)
	}
}

func TestSaveFileContentValidation(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "rules.txt")
	writeTestFile(t, path, "x")
	load := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(path), nil)
	var loaded types.FileContent
	if err := json.Unmarshal(load.Body.Bytes(), &loaded); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name string
		body string
		code int
	}{
		{"outside whitelist", fmt.Sprintf(`{"path":%s,"content":"x","modified_ns":%q}`, strconvQuote(t.TempDir()), loaded.ModifiedNs), http.StatusForbidden},
		{"relative path", fmt.Sprintf(`{"path":"relative","content":"x","modified_ns":%q}`, loaded.ModifiedNs), http.StatusBadRequest},
		{"nul byte", fmt.Sprintf(`{"path":%s,"content":"a\u0000b","modified_ns":%q}`, strconvQuote(path), loaded.ModifiedNs), http.StatusBadRequest},
		{"missing file", fmt.Sprintf(`{"path":%s,"content":"x","modified_ns":%q}`, strconvQuote(filepath.Join(root, "no.txt")), loaded.ModifiedNs), http.StatusNotFound},
		{"directory", fmt.Sprintf(`{"path":%s,"content":"x","modified_ns":%q}`, strconvQuote(root), loaded.ModifiedNs), http.StatusBadRequest},
	}
	for _, tc := range cases {
		response := fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/content", []byte(tc.body))
		if response.Code != tc.code {
			t.Fatalf("%s status=%d want %d body=%s", tc.name, response.Code, tc.code, response.Body)
		}
	}

	// 写请求缺少 Origin 时拒绝。
	request := httptest.NewRequest(http.MethodPut, "/api/nodes/local/files/content", strings.NewReader(
		fmt.Sprintf(`{"path":%s,"content":"x","modified_ns":%q}`, strconvQuote(path), loaded.ModifiedNs)))
	request.Header.Set("Content-Type", "application/json")
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("missing origin status=%d want 403", recorder.Code)
	}
}

func TestFileContentReadOnlyWhitelist(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	readOnlyRoot := t.TempDir()
	writeTestFile(t, filepath.Join(readOnlyRoot, "ro.txt"), "read me")
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}, {Path: readOnlyRoot, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(readOnlyRoot, "ro.txt")
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files/content?path="+url.QueryEscape(path), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var content types.FileContent
	if err := json.Unmarshal(response.Body.Bytes(), &content); err != nil {
		t.Fatal(err)
	}
	if content.Editable || content.Reason != "read_only" || content.Content != "read me" {
		t.Fatalf("read-only result=%+v", content)
	}

	body := fmt.Sprintf(`{"path":%s,"content":"write","modified_ns":%q}`, strconvQuote(path), content.ModifiedNs)
	response = fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/content", []byte(body))
	if response.Code != http.StatusForbidden {
		t.Fatalf("save on read-only status=%d want 403 body=%s", response.Code, response.Body)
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
	if err := s.store.(*storage.Store).CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).SaveNode(t.Context(), types.Node{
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
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: false, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}},
	}); err != nil {
		t.Fatal(err)
	}
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/files", nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("disabled status=%d want 403 body=%s", response.Code, response.Body)
	}

	if err := s.store.(*storage.Store).SaveNode(t.Context(), types.Node{
		ID: "agent-1", Name: "agent", Hostname: "agent-host",
		ConnectionType: "agent", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/agent-1/files", nil)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("agent status=%d want 503 body=%s", response.Code, response.Body)
	}
}

// strconvQuote 生成 JSON 字符串字面量，避免测试中手写转义。
func strconvQuote(value string) string {
	data, _ := json.Marshal(value)
	return string(data)
}
