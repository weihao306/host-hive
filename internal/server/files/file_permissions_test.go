package files

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func filePermissionsRequest(t *testing.T, router http.Handler, input types.FilePermissionsInput) *httptest.ResponseRecorder {
	t.Helper()
	return fileConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/files/permissions", fileMutationBody(t, input))
}

func filePermissionsResult(t *testing.T, response *httptest.ResponseRecorder) types.FilePermissionsResult {
	t.Helper()
	var result types.FilePermissionsResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func fileModeOnDisk(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode()
}

// TestUpdateFilePermissionsChangesFileModeAndOwner 覆盖普通文件的权限与属主
// 修改：mode 和 owner/group 同时生效、entry 返回新值、非递归省略 applied_dirs。
func TestUpdateFilePermissionsChangesFileModeAndOwner(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	target := filepath.Join(root, "data.txt")
	writeTestFile(t, target, "hello")

	response := filePermissionsRequest(t, router, types.FilePermissionsInput{
		Path: target, Mode: "0644",
		Owner: strconv.Itoa(os.Getuid()), Group: strconv.Itoa(os.Getgid()),
	})
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	result := filePermissionsResult(t, response)
	if result.Entry.Path != target || result.Entry.Type != "file" || result.Entry.Mode != "644" || result.AppliedDirs != 0 {
		t.Fatalf("result=%+v", result)
	}
	if bytes.Contains(response.Body.Bytes(), []byte("applied_dirs")) {
		t.Fatalf("non-recursive response must omit applied_dirs: %s", response.Body)
	}
	info, err := os.Stat(target)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("on disk=%v err=%v", info.Mode(), err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() || int(stat.Gid) != os.Getgid() {
		t.Fatalf("owner on disk=%+v", stat)
	}
	wantOwner := strconv.Itoa(os.Getuid())
	if account, lookupErr := user.LookupId(wantOwner); lookupErr == nil && account.Username != "" {
		wantOwner = account.Username
	}
	if result.Entry.Owner != wantOwner {
		t.Fatalf("entry owner=%q want %q", result.Entry.Owner, wantOwner)
	}

	// 只改 mode 时属主保持不变。
	response = filePermissionsRequest(t, router, types.FilePermissionsInput{Path: target, Mode: "0640"})
	if response.Code != http.StatusOK {
		t.Fatalf("mode-only status=%d body=%s", response.Code, response.Body)
	}
	result = filePermissionsResult(t, response)
	if result.Entry.Mode != "640" || result.Entry.Owner != wantOwner {
		t.Fatalf("mode-only result=%+v", result)
	}
	if info, err = os.Stat(target); err != nil || info.Mode().Perm() != 0o640 {
		t.Fatalf("on disk=%v err=%v", info.Mode(), err)
	}
	stat, ok = info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		t.Fatalf("owner changed unexpectedly: %+v", stat)
	}
}

// TestUpdateFilePermissionsRecursiveDirectories 覆盖目录递归：目标与多级子目录
// 的 mode 都修改，目录中的文件不变，applied_dirs 等于目录数。
func TestUpdateFilePermissionsRecursiveDirectories(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	tree := filepath.Join(root, "tree")
	writeTestFile(t, filepath.Join(tree, "f.txt"), "f")
	writeTestFile(t, filepath.Join(tree, "a", "g.txt"), "g")
	if err := os.MkdirAll(filepath.Join(tree, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}

	response := filePermissionsRequest(t, router, types.FilePermissionsInput{
		Path: tree, Mode: "0700", Recursive: true,
	})
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	result := filePermissionsResult(t, response)
	if result.Entry.Path != tree || result.Entry.Type != "dir" || result.Entry.Mode != "700" || result.AppliedDirs != 3 {
		t.Fatalf("result=%+v", result)
	}
	for _, path := range []string{tree, filepath.Join(tree, "a"), filepath.Join(tree, "a", "b")} {
		if mode := fileModeOnDisk(t, path); mode.Perm() != 0o700 {
			t.Fatalf("%s mode=%v want 0700", path, mode)
		}
	}
	for _, path := range []string{filepath.Join(tree, "f.txt"), filepath.Join(tree, "a", "g.txt")} {
		if mode := fileModeOnDisk(t, path); mode.Perm() != 0o600 {
			t.Fatalf("%s mode=%v want unchanged 0600", path, mode)
		}
	}
}

// TestUpdateFilePermissionsRecursiveIgnoresSymlinkDirectories 覆盖递归不跟随
// 软链接：链接目录自身及其指向的内容都不修改。
func TestUpdateFilePermissionsRecursiveIgnoresSymlinkDirectories(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "f.txt")
	writeTestFile(t, outsideFile, "x")
	outsideMode := fileModeOnDisk(t, outside)
	tree := filepath.Join(root, "tree")
	if err := os.Mkdir(tree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(tree, "link")); err != nil {
		t.Fatal(err)
	}
	linkMode := fileModeOnDisk(t, filepath.Join(tree, "link"))

	response := filePermissionsRequest(t, router, types.FilePermissionsInput{
		Path: tree, Mode: "0700", Recursive: true,
	})
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	result := filePermissionsResult(t, response)
	if result.AppliedDirs != 1 {
		t.Fatalf("applied_dirs=%d want 1", result.AppliedDirs)
	}
	if mode := fileModeOnDisk(t, tree); mode.Perm() != 0o700 {
		t.Fatalf("target mode=%v want 0700", mode)
	}
	if mode := fileModeOnDisk(t, filepath.Join(tree, "link")); mode != linkMode {
		t.Fatalf("symlink mode=%v changed", mode)
	}
	if mode := fileModeOnDisk(t, outside); mode != outsideMode {
		t.Fatalf("outside directory mode=%v changed", mode)
	}
	if mode := fileModeOnDisk(t, outsideFile); mode.Perm() != 0o600 {
		t.Fatalf("outside file mode=%v want unchanged 0600", mode)
	}
}

// TestUpdateFilePermissionsRejectsReadOnlyTarget 覆盖只读白名单目标：拒绝且
// 磁盘上不做任何修改。
func TestUpdateFilePermissionsRejectsReadOnlyTarget(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	readOnly := t.TempDir()
	readOnlyFile := filepath.Join(readOnly, "f.txt")
	writeTestFile(t, readOnlyFile, "x")
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}, {Path: readOnly, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}
	response := filePermissionsRequest(t, router, types.FilePermissionsInput{Path: readOnlyFile, Mode: "0644"})
	if response.Code != http.StatusForbidden {
		t.Fatalf("read-only file status=%d want 403 body=%s", response.Code, response.Body)
	}
	if mode := fileModeOnDisk(t, readOnlyFile); mode.Perm() != 0o600 {
		t.Fatalf("read-only file mode=%v changed", mode)
	}
}

// TestUpdateFilePermissionsRecursiveValidatesWholeTree 覆盖递归先校验后执行：
// 子树中存在只读子目录时整体拒绝，目标与其他子目录都不修改（零部分应用）。
func TestUpdateFilePermissionsRecursiveValidatesWholeTree(t *testing.T) {
	s, router, root := newFileTestRouter(t)
	tree := filepath.Join(root, "tree")
	blocked := filepath.Join(tree, "a")
	writeTestFile(t, filepath.Join(blocked, "f.txt"), "x")
	if err := os.Mkdir(filepath.Join(tree, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), types.FileSettings{
		NodeID: localNodeID, Enabled: true, DefaultRoot: root,
		Whitelist: []types.FilePath{{Path: root}, {Path: blocked, ReadOnly: true}},
	}); err != nil {
		t.Fatal(err)
	}
	response := filePermissionsRequest(t, router, types.FilePermissionsInput{
		Path: tree, Mode: "0700", Recursive: true,
	})
	if response.Code != http.StatusForbidden {
		t.Fatalf("status=%d want 403 body=%s", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), filepath.Base(blocked)) {
		t.Fatalf("denial must name the offending path: %s", response.Body)
	}
	for _, path := range []string{tree, blocked, filepath.Join(tree, "b")} {
		if mode := fileModeOnDisk(t, path); mode.Perm() != 0o755 {
			t.Fatalf("%s mode=%v want unchanged 0755 (no partial apply)", path, mode)
		}
	}
}

// TestUpdateFilePermissionsRejectsInvalidInput 覆盖路径、类型、权限、属主等
// 输入校验，以及不存在路径与白名单外路径的状态码。
func TestUpdateFilePermissionsRejectsInvalidInput(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	writeTestFile(t, filepath.Join(root, "f.txt"), "x")
	if err := os.Symlink(filepath.Join(root, "f.txt"), filepath.Join(root, "link")); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(root, "sock")
	listener, err := net.Listen("unix", socketPath)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	outside := t.TempDir()

	for _, test := range []struct {
		name  string
		input types.FilePermissionsInput
		want  int
		error string
	}{
		{"symlink", types.FilePermissionsInput{Path: filepath.Join(root, "link"), Mode: "0644"}, http.StatusBadRequest, "软链接不支持修改权限与属主"},
		{"root", types.FilePermissionsInput{Path: "/", Mode: "0644"}, http.StatusBadRequest, "不能修改根目录的权限"},
		{"recursive file", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "0644", Recursive: true}, http.StatusBadRequest, "仅目录支持递归应用到子目录"},
		{"empty input", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt")}, http.StatusBadRequest, "没有需要修改的项"},
		{"mode 999", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "999"}, http.StatusBadRequest, "权限必须为 0000–0777 的三或四位八进制数"},
		{"mode 1777", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "1777"}, http.StatusBadRequest, "权限必须为 0000–0777 的三或四位八进制数"},
		{"mode 77", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "77"}, http.StatusBadRequest, "权限必须为 0000–0777 的三或四位八进制数"},
		{"mode 8a8", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "8a8"}, http.StatusBadRequest, "权限必须为 0000–0777 的三或四位八进制数"},
		{"missing user", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Owner: "host-hive-no-such-user-000"}, http.StatusBadRequest, "节点上不存在用户"},
		{"missing group", types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Group: "host-hive-no-such-group-000"}, http.StatusBadRequest, "节点上不存在用户组"},
		{"socket", types.FilePermissionsInput{Path: socketPath, Mode: "0644"}, http.StatusBadRequest, "仅支持普通文件和目录"},
		{"relative path", types.FilePermissionsInput{Path: "f.txt", Mode: "0644"}, http.StatusBadRequest, "路径必须是合法的绝对路径"},
		{"nul path", types.FilePermissionsInput{Path: root + "/bad\x00f.txt", Mode: "0644"}, http.StatusBadRequest, "路径必须是合法的绝对路径"},
		{"missing path", types.FilePermissionsInput{Path: filepath.Join(root, "missing"), Mode: "0644"}, http.StatusNotFound, "路径不存在"},
		{"outside whitelist", types.FilePermissionsInput{Path: filepath.Join(outside, "f.txt"), Mode: "0644"}, http.StatusForbidden, "路径不在该节点的文件白名单内"},
	} {
		response := filePermissionsRequest(t, router, test.input)
		if response.Code != test.want {
			t.Errorf("%s: status=%d want %d body=%s", test.name, response.Code, test.want, response.Body)
			continue
		}
		if !strings.Contains(response.Body.String(), test.error) {
			t.Errorf("%s: body=%q does not contain %q", test.name, response.Body.String(), test.error)
		}
	}
}

// TestUpdateFilePermissionsRequiresSessionAndOrigin 覆盖未登录 401 与
// 非同源 PUT 403。
func TestUpdateFilePermissionsRequiresSessionAndOrigin(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	writeTestFile(t, filepath.Join(root, "f.txt"), "x")
	body := strings.NewReader(string(fileMutationBody(t, types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "0644"})))

	request := httptest.NewRequest(http.MethodPut, "/api/nodes/local/files/permissions", body)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d want 401 body=%s", response.Code, response.Body)
	}

	request = httptest.NewRequest(http.MethodPut, "/api/nodes/local/files/permissions", strings.NewReader(string(fileMutationBody(t, types.FilePermissionsInput{Path: filepath.Join(root, "f.txt"), Mode: "0644"}))))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://evil.example")
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	response = httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status=%d want 403 body=%s", response.Code, response.Body)
	}
	if mode := fileModeOnDisk(t, filepath.Join(root, "f.txt")); mode.Perm() != 0o600 {
		t.Fatalf("rejected request modified the file: %v", mode)
	}
}

// TestRemoteFilePermissionsForwarding 覆盖 Agent 节点经 WSS 文件通道转发：
// 成功修改（含递归）、错误状态透传、只读拒绝与同源校验。
func TestRemoteFilePermissionsForwarding(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "perm-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "perm-token", types.Node{Name: "perm-agent", Hostname: "perm-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	tree := filepath.Join(root, "tree")
	writeTestFile(t, filepath.Join(tree, "a", "f.txt"), "x")
	if err := os.Mkdir(filepath.Join(tree, "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()
	agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	handler := NewAgentFileHandler()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if agent.ReadJSON(&request) != nil {
				return
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()
	base := "/api/nodes/" + node + "/files"

	response := fileConsoleRequest(t, router, http.MethodPut, base+"/permissions", fileMutationBody(t, types.FilePermissionsInput{
		Path: tree, Mode: "0700",
		Owner: strconv.Itoa(os.Getuid()), Group: strconv.Itoa(os.Getgid()), Recursive: true,
	}))
	if response.Code != http.StatusOK {
		t.Fatalf("remote recursive status=%d body=%s", response.Code, response.Body)
	}
	var result types.FilePermissionsResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Entry.Path != tree || result.Entry.Mode != "700" || result.AppliedDirs != 3 {
		t.Fatalf("remote result=%+v", result)
	}
	for _, path := range []string{tree, filepath.Join(tree, "a"), filepath.Join(tree, "b")} {
		if mode := fileModeOnDisk(t, path); mode.Perm() != 0o700 {
			t.Fatalf("%s mode=%v want 0700", path, mode)
		}
	}
	info, err := os.Stat(filepath.Join(tree, "a", "f.txt"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("nested file=%v err=%v want unchanged 0600", info, err)
	}

	response = fileConsoleRequest(t, router, http.MethodPut, base+"/permissions", fileMutationBody(t, types.FilePermissionsInput{
		Path: tree, Mode: "999",
	}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("remote invalid mode status=%d want 400 body=%s", response.Code, response.Body)
	}
	response = fileConsoleRequest(t, router, http.MethodPut, base+"/permissions", fileMutationBody(t, types.FilePermissionsInput{
		Path: filepath.Join(root, "missing"), Mode: "0644",
	}))
	if response.Code != http.StatusNotFound {
		t.Fatalf("remote missing path status=%d want 404 body=%s", response.Code, response.Body)
	}

	settings.Whitelist[0].ReadOnly = true
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	response = fileConsoleRequest(t, router, http.MethodPut, base+"/permissions", fileMutationBody(t, types.FilePermissionsInput{
		Path: tree, Mode: "0600",
	}))
	if response.Code != http.StatusForbidden {
		t.Fatalf("remote read-only status=%d want 403 body=%s", response.Code, response.Body)
	}

	untrusted := httptest.NewRequest(http.MethodPut, base+"/permissions", strings.NewReader(string(fileMutationBody(t, types.FilePermissionsInput{Path: tree, Mode: "0600"}))))
	untrusted.Header.Set("Content-Type", "application/json")
	untrusted.Header.Set("Origin", "http://evil.example")
	untrusted.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, untrusted)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("remote cross-origin status=%d want 403 body=%s", recorder.Code, recorder.Body)
	}
}

// TestUpdateFilePermissionsPartialFailure 覆盖应用阶段的部分失败契约：
// chmod 已成功而 chown 失败（非 root 用户 chown 其他用户必然 EPERM）时
// 返回 403、failed_path 与 applied 计数，已应用的 mode 变更不回滚。
// root 身份下 chown 不会失败，无法构造该场景，跳过。
func TestUpdateFilePermissionsPartialFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chown to another user succeeds as root; partial failure cannot be triggered")
	}
	account, err := user.Lookup("root")
	if err != nil {
		t.Skipf("cannot resolve a different user: %v", err)
	}
	_, router, root := newFileTestRouter(t)
	target := filepath.Join(root, "partial.txt")
	writeTestFile(t, target, "hello")

	response := filePermissionsRequest(t, router, types.FilePermissionsInput{
		Path: target, Mode: "0600", Owner: account.Username,
	})
	if response.Code != http.StatusForbidden {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	var body struct {
		Error      string `json:"error"`
		FailedPath string `json:"failed_path"`
		Applied    int    `json:"applied"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.FailedPath != target {
		t.Fatalf("failed_path=%q want %q", body.FailedPath, target)
	}
	if body.Applied != 1 {
		t.Fatalf("applied=%d want 1", body.Applied)
	}
	if !strings.Contains(body.Error, target) || !strings.Contains(body.Error, "不会回滚") {
		t.Fatalf("error=%q", body.Error)
	}
	// chmod 已生效且不回滚，属主保持原值。
	if mode := fileModeOnDisk(t, target); mode.Perm() != 0o600 {
		t.Fatalf("mode on disk=%v want 0600", mode)
	}
	info, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(stat.Uid) != os.Getuid() {
		t.Fatalf("owner on disk=%+v want uid=%d", stat, os.Getuid())
	}
}
