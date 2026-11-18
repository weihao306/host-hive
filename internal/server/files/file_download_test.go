package files

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// newDownloadTestRouter 构建与 newRouter 相同的路由，但会话门引用底层存储，
// 允许测试替换 Handler.store 以注入按调用次数变化的文件设置。
func newDownloadTestRouter(s *Handler, store *storage.Store) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	api := r.Group("/api", func(c *gin.Context) {
		cookie, err := c.Cookie(authCookieName)
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if _, ok := store.SessionUsername(c.Request.Context(), cookie); !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	api.Use(s.ForwardAgentFiles)
	s.Register(api)
	r.GET("/api/agent/files", s.AgentFiles)
	return r
}

func TestAgentFileDownloadThroughChannel(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "download-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "download-token", types.Node{Name: "dl-agent", Hostname: "dl-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	smallPath := filepath.Join(root, "report.txt")
	small := []byte("download payload\n")
	if err := os.WriteFile(smallPath, small, 0o600); err != nil {
		t.Fatal(err)
	}
	largeSize := 2_500_000 // crosses three 1 MiB chunks
	largePath := filepath.Join(root, "big.bin")
	large := make([]byte, largeSize)
	for i := range large {
		large[i] = byte(i % 251)
	}
	if err := os.WriteFile(largePath, large, 0o600); err != nil {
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
	chunkOffsets := make(chan int64, 16)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if agent.ReadJSON(&request) != nil {
				return
			}
			if request.Download != nil {
				select {
				case chunkOffsets <- request.Download.Offset:
				default:
				}
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()
	base := "/api/nodes/" + node + "/files"
	download := func(path string) *httptest.ResponseRecorder {
		t.Helper()
		return fileConsoleRequest(t, router, http.MethodGet, base+"/download?path="+url.QueryEscape(path), nil)
	}
	collectOffsets := func() []int64 {
		var offsets []int64
		for {
			select {
			case offset := <-chunkOffsets:
				offsets = append(offsets, offset)
			default:
				return offsets
			}
		}
	}

	response := download(smallPath)
	if response.Code != http.StatusOK {
		t.Fatalf("small status=%d body=%s", response.Code, response.Body)
	}
	if !bytes.Equal(response.Body.Bytes(), small) {
		t.Fatalf("small body=%q want %q", response.Body.String(), small)
	}
	headers := response.Header()
	if ct := headers.Get("Content-Type"); ct != "application/octet-stream" {
		t.Fatalf("content-type=%q", ct)
	}
	if cl := headers.Get("Content-Length"); cl != strconv.Itoa(len(small)) {
		t.Fatalf("content-length=%q want %d", cl, len(small))
	}
	if disp := headers.Get("Content-Disposition"); !strings.Contains(disp, "attachment") || !strings.Contains(disp, "report.txt") {
		t.Fatalf("disposition=%q", disp)
	}
	if nosniff := headers.Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("nosniff=%q", nosniff)
	}
	if offsets := collectOffsets(); len(offsets) != 1 || offsets[0] != 0 {
		t.Fatalf("small chunk offsets=%v want [0]", offsets)
	}

	response = download(largePath)
	if response.Code != http.StatusOK {
		t.Fatalf("large status=%d body=%s", response.Code, response.Body)
	}
	if !bytes.Equal(response.Body.Bytes(), large) {
		t.Fatalf("large body mismatch: %d bytes", response.Body.Len())
	}
	if cl := response.Header().Get("Content-Length"); cl != strconv.Itoa(largeSize) {
		t.Fatalf("content-length=%q want %d", cl, largeSize)
	}
	if disp := response.Header().Get("Content-Disposition"); !strings.Contains(disp, "big.bin") {
		t.Fatalf("disposition=%q", disp)
	}
	wantOffsets := []int64{0, agentDownloadChunkSize, 2 * agentDownloadChunkSize}
	offsets := collectOffsets()
	if len(offsets) != len(wantOffsets) {
		t.Fatalf("large chunk offsets=%v want %v", offsets, wantOffsets)
	}
	for i := range wantOffsets {
		if offsets[i] != wantOffsets[i] {
			t.Fatalf("large chunk offsets=%v want %v", offsets, wantOffsets)
		}
	}

	// 附件名来自浏览器请求路径而非 Agent 响应，按 RFC 5987 / 引号转义写入
	// Content-Disposition，覆盖中文与带引号的原文件名。
	// 报表.txt（字节转义保持源码 ASCII）。
	cnName := string([]byte{0xe6, 0x8a, 0xa5, 0xe8, 0xa1, 0xa8}) + ".txt"
	cnPath := filepath.Join(root, cnName)
	if err := os.WriteFile(cnPath, []byte("chinese name"), 0o600); err != nil {
		t.Fatal(err)
	}
	response = download(cnPath)
	if response.Code != http.StatusOK {
		t.Fatalf("chinese status=%d want 200 body=%s", response.Code, response.Body)
	}
	if disp := response.Header().Get("Content-Disposition"); !strings.Contains(disp, "attachment") || !strings.Contains(disp, "utf-8''") {
		t.Fatalf("chinese disposition=%q", disp)
	}
	quotedName := `we"ird.txt`
	quotedPath := filepath.Join(root, quotedName)
	if err := os.WriteFile(quotedPath, []byte("quoted name"), 0o600); err != nil {
		t.Fatal(err)
	}
	response = download(quotedPath)
	if response.Code != http.StatusOK {
		t.Fatalf("quoted status=%d want 200 body=%s", response.Code, response.Body)
	}
	if disp := response.Header().Get("Content-Disposition"); !strings.Contains(disp, `we\"ird.txt`) {
		t.Fatalf("quoted disposition=%q", disp)
	}

	// 空文件按单个空分块完成下载。
	emptyPath := filepath.Join(root, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	response = download(emptyPath)
	if response.Code != http.StatusOK {
		t.Fatalf("empty status=%d body=%s", response.Code, response.Body)
	}
	if response.Body.Len() != 0 {
		t.Fatalf("empty body=%d want 0", response.Body.Len())
	}
	if cl := response.Header().Get("Content-Length"); cl != "0" {
		t.Fatalf("empty content-length=%q want 0", cl)
	}
	if disp := response.Header().Get("Content-Disposition"); !strings.Contains(disp, "empty.txt") {
		t.Fatalf("disposition=%q", disp)
	}

	// 只读白名单允许下载。
	settings.Whitelist[0].ReadOnly = true
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	response = download(smallPath)
	if response.Code != http.StatusOK {
		t.Fatalf("read-only download status=%d want 200 body=%s", response.Code, response.Body)
	}
	settings.Whitelist[0].ReadOnly = false
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}

	// 目录、越界路径和缺失路径仍按现有语义拒绝。
	response = download(root)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("directory status=%d want 400 body=%s", response.Code, response.Body)
	}
	outside := t.TempDir()
	response = download(outside)
	if response.Code != http.StatusForbidden {
		t.Fatalf("outside status=%d want 403 body=%s", response.Code, response.Body)
	}
	response = download(filepath.Join(root, "missing.bin"))
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing status=%d want 404 body=%s", response.Code, response.Body)
	}
}

// disabledAfterStore 在 GetFileSetting 被调用 cutoff 次之后返回停用的设置，
// 用于模拟大文件传输中途白名单策略变化。
type disabledAfterStore struct {
	Store
	mu     sync.Mutex
	calls  int
	cutoff int
}

func (s *disabledAfterStore) GetFileSetting(ctx context.Context, nodeID string) (types.FileSettings, error) {
	settings, err := s.Store.GetFileSetting(ctx, nodeID)
	s.mu.Lock()
	s.calls++
	disabled := s.calls >= s.cutoff
	s.mu.Unlock()
	if disabled && err == nil {
		settings.Enabled = false
	}
	return settings, err
}

func TestAgentFileDownloadChannelFailures(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "download-fail-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "download-fail-token", types.Node{Name: "dl-fail-agent", Hostname: "dl-fail-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := s.store.(*storage.Store).SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	largeSize := 2 * agentDownloadChunkSize
	largePath := filepath.Join(root, "big.bin")
	large := make([]byte, largeSize)
	for i := range large {
		large[i] = byte(i % 251)
	}
	if err := os.WriteFile(largePath, large, 0o600); err != nil {
		t.Fatal(err)
	}
	base := "/api/nodes/" + node + "/files"

	// 未建立文件通道的 Agent 节点返回 503。
	if err := s.store.(*storage.Store).SaveNode(t.Context(), types.Node{
		ID: "agent-offline", Name: "offline", Hostname: "offline-host",
		ConnectionType: "agent", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/agent-offline/files/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline status=%d want 503 body=%s", response.Code, response.Body)
	}

	// 卡住的分块在单块超时后返回 504。
	previousTimeout := agentDownloadChunkTimeout
	agentDownloadChunkTimeout = 2 * time.Second
	defer func() { agentDownloadChunkTimeout = previousTimeout }()
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()
	stuckAgent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	stuckRelease := make(chan struct{})
	stuckFinished := make(chan struct{})
	go func() {
		defer close(stuckFinished)
		for {
			select {
			case <-stuckRelease:
				return
			default:
			}
			var request types.FileChannelRequest
			if stuckAgent.ReadJSON(&request) != nil {
				return
			}
			if request.Download != nil {
				// Simulate a stuck Agent: hold the chunk until the test ends.
				<-stuckRelease
				return
			}
		}
	}()
	defer func() { close(stuckRelease); stuckAgent.Close(); <-stuckFinished }()
	response = fileConsoleRequest(t, router, http.MethodGet, base+"/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusGatewayTimeout {
		t.Fatalf("timeout status=%d want 504 body=%s", response.Code, response.Body)
	}

	// 首块之后通道断开：响应已写入部分字节，只能截断，不能补 JSON 错误。
	dropAgent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewAgentFileHandler()
	dropFinished := make(chan struct{})
	go func() {
		defer close(dropFinished)
		defer handler.Close()
		for {
			var request types.FileChannelRequest
			if dropAgent.ReadJSON(&request) != nil {
				return
			}
			response := handler.Execute(t.Context(), request)
			if dropAgent.WriteJSON(response) != nil {
				return
			}
			if request.Download != nil && request.Download.Offset == 0 {
				// Answer the first chunk, then drop the channel mid-transfer.
				dropAgent.Close()
				return
			}
		}
	}()
	defer dropAgent.Close()
	response = fileConsoleRequest(t, router, http.MethodGet, base+"/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mid-transfer status=%d want already-started 200 body=%s", response.Code, response.Body)
	}
	if response.Body.Len() != agentDownloadChunkSize {
		t.Fatalf("truncated body=%d want first chunk %d", response.Body.Len(), agentDownloadChunkSize)
	}
	if !bytes.Equal(response.Body.Bytes(), large[:agentDownloadChunkSize]) {
		t.Fatal("truncated body differs from the first chunk")
	}
	<-dropFinished
}

func TestAgentFileDownloadRevalidatesSettingsPerChunk(t *testing.T) {
	s, _, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	real := s.store.(*storage.Store)
	if err := real.CreateEnrollment(t.Context(), "download-settings-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := real.EnrollAgent(t.Context(), "download-settings-token", types.Node{Name: "dl-settings-agent", Hostname: "dl-settings-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := real.SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	largeSize := 2 * agentDownloadChunkSize
	largePath := filepath.Join(root, "big.bin")
	large := make([]byte, largeSize)
	for i := range large {
		large[i] = byte(i % 251)
	}
	if err := os.WriteFile(largePath, large, 0o600); err != nil {
		t.Fatal(err)
	}
	// Calls: 1 middleware read, 2 first chunk, 3 second chunk -> disabled.
	// The file feature is switched off between the first and second chunk, so
	// the transfer must stop after the first chunk with the latest settings.
	s.store = &disabledAfterStore{Store: s.store, cutoff: 3}
	router := newDownloadTestRouter(s, real)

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

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("mid-flight status=%d want already-started 200 body=%s", response.Code, response.Body)
	}
	if response.Body.Len() != agentDownloadChunkSize {
		t.Fatalf("truncated body=%d want first chunk %d", response.Body.Len(), agentDownloadChunkSize)
	}
	if !bytes.Equal(response.Body.Bytes(), large[:agentDownloadChunkSize]) {
		t.Fatal("truncated body differs from the first chunk")
	}

	// 设置停用后的新下载在流开始前被拒绝，返回 JSON 而不是文件内容。
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusForbidden {
		t.Fatalf("disabled status=%d want 403 body=%s", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), "error") {
		t.Fatalf("disabled body is not JSON error: %q", response.Body.String())
	}
}

// TestAgentFileDownloadChunkIdentityConflict 验证分块身份复核：文件在两次分块
// 之间被替换时返回 409，非法范围返回 400。
func TestAgentFileDownloadChunkIdentityConflict(t *testing.T) {
	handler := NewAgentFileHandler()
	defer handler.Close()
	root := t.TempDir()
	path := filepath.Join(root, "changing.bin")
	original := bytes.Repeat([]byte("a"), agentDownloadChunkSize+10)
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}
	settings := types.FileSettings{NodeID: "local", Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	request := func(download *types.FileChannelDownload) types.FileChannelResponse {
		return handler.Execute(t.Context(), types.FileChannelRequest{
			Method:   http.MethodGet,
			Path:     "/api/nodes/local/files/download?path=" + url.QueryEscape(path),
			Settings: settings,
			Download: download,
		})
	}
	first := request(&types.FileChannelDownload{Offset: 0, Limit: agentDownloadChunkSize})
	if first.Status != http.StatusOK {
		t.Fatalf("first chunk status=%d body=%s", first.Status, first.Data)
	}
	var chunk fileDownloadChunk
	if err := json.Unmarshal(first.Data, &chunk); err != nil {
		t.Fatal(err)
	}
	if int64(len(chunk.Data)) != agentDownloadChunkSize || chunk.Size != int64(len(original)) || chunk.Name != "changing.bin" {
		t.Fatalf("first chunk=%+v", chunk)
	}
	// 文件在分块之间被替换为同长度新内容：长度校验无法发现，
	// 必须由修改时间身份复核拒绝，不能发送错位的字节。
	replaced := bytes.Repeat([]byte("b"), len(original))
	if err := os.WriteFile(path, replaced, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Now().Add(time.Second), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	second := request(&types.FileChannelDownload{
		Offset: agentDownloadChunkSize, Limit: agentDownloadChunkSize,
		ExpectSize: chunk.Size, ExpectModifiedNs: chunk.ModifiedNs,
	})
	if second.Status != http.StatusConflict {
		t.Fatalf("second chunk status=%d want 409 body=%s", second.Status, second.Data)
	}
	var conflictError map[string]string
	if err := json.Unmarshal(second.Data, &conflictError); err != nil || conflictError["error"] == "" {
		t.Fatalf("conflict must be a JSON error without file data: %s", second.Data)
	}
	if bad := request(&types.FileChannelDownload{Offset: -1, Limit: agentDownloadChunkSize}); bad.Status != http.StatusBadRequest {
		t.Fatalf("bad range status=%d want 400 body=%s", bad.Status, bad.Data)
	}
	if missing := request(&types.FileChannelDownload{Offset: 0, Limit: agentDownloadChunkSize}); missing.Status != http.StatusOK {
		t.Fatalf("replaced file download status=%d want 200 body=%s", missing.Status, missing.Data)
	}
}

// TestLocalDownloadIgnoresInternalChunkHeaders 确认浏览器无法用内部头驱动本机
// 节点下载：缺少 Agent 通道上下文时忽略分块元数据，返回完整附件。
func TestLocalDownloadIgnoresInternalChunkHeaders(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "local.txt")
	writeTestFile(t, path, "local payload")
	request := httptest.NewRequest(http.MethodGet, "/api/nodes/local/files/download?path="+url.QueryEscape(path), nil)
	request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
	request.Header.Set("X-Host-Hive-Download-Offset", "0")
	request.Header.Set("X-Host-Hive-Download-Limit", "1")
	request.Header.Set("X-Host-Hive-Download-Expect-Size", "0")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body)
	}
	if recorder.Body.String() != "local payload" {
		t.Fatalf("body=%q want full file, chunk headers must be ignored", recorder.Body.String())
	}
}

// TestLocalFileDownloadCheck 验证本机节点检查模式：check=1 返回文件名与大小、
// 不返回内容，目录、越界、缺失路径语义与下载一致；无 check 时仍返回完整附件。
func TestLocalFileDownloadCheck(t *testing.T) {
	_, router, root := newFileTestRouter(t)
	path := filepath.Join(root, "report.txt")
	writeTestFile(t, path, "hello world")
	check := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, target, nil)
		request.AddCookie(&http.Cookie{Name: authCookieName, Value: "test-session"})
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		return recorder
	}
	response := check("/api/nodes/local/files/download?path=" + url.QueryEscape(path) + "&check=1")
	if response.Code != http.StatusOK {
		t.Fatalf("check status=%d body=%s", response.Code, response.Body)
	}
	if ct := response.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("check content-type=%q", ct)
	}
	var checked fileDownloadCheck
	if err := json.Unmarshal(response.Body.Bytes(), &checked); err != nil {
		t.Fatalf("check body is not JSON: %s", response.Body)
	}
	if checked.Name != "report.txt" || checked.Size != int64(len("hello world")) {
		t.Fatalf("check=%+v", checked)
	}
	if strings.Contains(response.Body.String(), "hello world") {
		t.Fatalf("check must not return file content: %s", response.Body)
	}

	// 空文件检查通过且大小为 0。
	emptyPath := filepath.Join(root, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	response = check("/api/nodes/local/files/download?path=" + url.QueryEscape(emptyPath) + "&check=1")
	if response.Code != http.StatusOK {
		t.Fatalf("empty check status=%d body=%s", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), `"name":"empty.txt","size":0`) {
		t.Fatalf("empty check body=%s", response.Body)
	}

	// 目录、越界路径、缺失路径和相对路径沿用现有拒绝语义。
	if response = check("/api/nodes/local/files/download?path=" + url.QueryEscape(root) + "&check=1"); response.Code != http.StatusBadRequest {
		t.Fatalf("dir check status=%d want 400 body=%s", response.Code, response.Body)
	}
	outside := t.TempDir()
	if response = check("/api/nodes/local/files/download?path=" + url.QueryEscape(outside) + "&check=1"); response.Code != http.StatusForbidden {
		t.Fatalf("outside check status=%d want 403 body=%s", response.Code, response.Body)
	}
	if response = check("/api/nodes/local/files/download?path=" + url.QueryEscape(filepath.Join(root, "missing.bin")) + "&check=1"); response.Code != http.StatusNotFound {
		t.Fatalf("missing check status=%d want 404 body=%s", response.Code, response.Body)
	}
	if response = check("/api/nodes/local/files/download?path=relative.txt&check=1"); response.Code != http.StatusBadRequest {
		t.Fatalf("relative check status=%d want 400 body=%s", response.Code, response.Body)
	}

	// 省略 check 或 check 不为 1 时仍返回完整附件。
	response = check("/api/nodes/local/files/download?path=" + url.QueryEscape(path))
	if response.Code != http.StatusOK || response.Body.String() != "hello world" {
		t.Fatalf("download status=%d body=%s", response.Code, response.Body)
	}
	if disp := response.Header().Get("Content-Disposition"); !strings.Contains(disp, "attachment") {
		t.Fatalf("disposition=%q", disp)
	}
	response = check("/api/nodes/local/files/download?path=" + url.QueryEscape(path) + "&check=0")
	if response.Code != http.StatusOK || response.Body.String() != "hello world" {
		t.Fatalf("check=0 status=%d body=%s", response.Code, response.Body)
	}
}

// TestAgentFileDownloadCheckThroughChannel 验证 Agent 节点检查模式：经 WSS
// 通道首块（Limit=1）校验后返回文件名与大小，不传输完整文件，内部分块 URL
// 不携带 check；目录、越界、未连接等错误沿用现有语义，无 check 时附件一致。
func TestAgentFileDownloadCheckThroughChannel(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	real := s.store.(*storage.Store)
	if err := real.CreateEnrollment(t.Context(), "download-check-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := real.EnrollAgent(t.Context(), "download-check-token", types.Node{Name: "dl-check-agent", Hostname: "dl-check-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := real.SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	largeSize := 2*agentDownloadChunkSize + 123
	largePath := filepath.Join(root, "big.bin")
	large := make([]byte, largeSize)
	for i := range large {
		large[i] = byte(i % 251)
	}
	if err := os.WriteFile(largePath, large, 0o600); err != nil {
		t.Fatal(err)
	}
	emptyPath := filepath.Join(root, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()

	type chunkRequest struct {
		offset, limit int64
		path          string
	}
	seen := make(chan chunkRequest, 8)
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
			if request.Download != nil {
				select {
				case seen <- chunkRequest{offset: request.Download.Offset, limit: request.Download.Limit, path: request.Path}:
				default:
				}
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()
	base := "/api/nodes/" + node + "/files"
	check := func(target string) *httptest.ResponseRecorder {
		t.Helper()
		return fileConsoleRequest(t, router, http.MethodGet, target, nil)
	}
	drain := func() []chunkRequest {
		var out []chunkRequest
		for {
			select {
			case r := <-seen:
				out = append(out, r)
			default:
				return out
			}
		}
	}

	// check=1 只发送单个 Limit=1 分块，返回文件名与大小，不返回内容。
	response := check(base + "/download?path=" + url.QueryEscape(largePath) + "&check=1")
	if response.Code != http.StatusOK {
		t.Fatalf("check status=%d body=%s", response.Code, response.Body)
	}
	var checked fileDownloadCheck
	if err := json.Unmarshal(response.Body.Bytes(), &checked); err != nil {
		t.Fatalf("check body is not JSON: %s", response.Body)
	}
	if checked.Name != "big.bin" || checked.Size != int64(largeSize) {
		t.Fatalf("check=%+v", checked)
	}
	if response.Body.Len() > 128 {
		t.Fatalf("check must not return the file body: %d bytes", response.Body.Len())
	}
	requests := drain()
	if len(requests) != 1 {
		t.Fatalf("check chunk requests=%d want 1: %+v", len(requests), requests)
	}
	if requests[0].offset != 0 || requests[0].limit != 1 {
		t.Fatalf("check chunk request=%+v want offset 0 limit 1", requests[0])
	}
	if strings.Contains(requests[0].path, "check") {
		t.Fatalf("internal chunk request must not carry check: %s", requests[0].path)
	}

	// 空文件检查返回大小 0。
	response = check(base + "/download?path=" + url.QueryEscape(emptyPath) + "&check=1")
	if response.Code != http.StatusOK {
		t.Fatalf("empty check status=%d body=%s", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), `"name":"empty.txt","size":0`) {
		t.Fatalf("empty check body=%s", response.Body)
	}
	if requests = drain(); len(requests) != 1 || requests[0].limit != 1 {
		t.Fatalf("empty check chunk requests=%+v", requests)
	}

	// 目录与越界路径在检查模式下同样拒绝。
	response = check(base + "/download?path=" + url.QueryEscape(root) + "&check=1")
	if response.Code != http.StatusBadRequest {
		t.Fatalf("dir check status=%d want 400 body=%s", response.Code, response.Body)
	}
	outside := t.TempDir()
	response = check(base + "/download?path=" + url.QueryEscape(outside) + "&check=1")
	if response.Code != http.StatusForbidden {
		t.Fatalf("outside check status=%d want 403 body=%s", response.Code, response.Body)
	}
	// 被拒绝的检查同样只发一个 Limit=1 分块。
	if requests = drain(); len(requests) != 2 {
		t.Fatalf("rejected check chunk requests=%d want 2: %+v", len(requests), requests)
	}
	for _, r := range requests {
		if r.offset != 0 || r.limit != 1 {
			t.Fatalf("rejected check chunk request=%+v want offset 0 limit 1", r)
		}
	}

	// 通道未连接的 Agent 节点检查返回 503。
	if err := real.SaveNode(t.Context(), types.Node{
		ID: "check-offline", Name: "offline-check", Hostname: "offline-check-host",
		ConnectionType: "agent", Status: "online", OS: "Linux", Arch: "amd64",
	}); err != nil {
		t.Fatal(err)
	}
	response = check("/api/nodes/check-offline/files/download?path=" + url.QueryEscape(largePath) + "&check=1")
	if response.Code != http.StatusServiceUnavailable {
		t.Fatalf("offline check status=%d want 503 body=%s", response.Code, response.Body)
	}

	// 省略 check 时完整附件行为不变。
	response = check(base + "/download?path=" + url.QueryEscape(largePath))
	if response.Code != http.StatusOK {
		t.Fatalf("download status=%d", response.Code)
	}
	if !bytes.Equal(response.Body.Bytes(), large) {
		t.Fatalf("download body mismatch: %d bytes", response.Body.Len())
	}
	if requests = drain(); len(requests) != 3 {
		t.Fatalf("download chunk requests=%d want 3: %+v", len(requests), requests)
	}
}

// TestAgentFileDownloadStrictChunkValidation 验证分块响应的严格校验：
// 首块元数据非法（负 size、非法名称、不可解析的修改时间、数据超块上限或
// 声明大小）在响应开始前返回 502；已开始的传输遇到身份不符的后续块只中止
// 连接，不追加错误体。
func TestAgentFileDownloadStrictChunkValidation(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	real := s.store.(*storage.Store)
	if err := real.CreateEnrollment(t.Context(), "download-strict-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := real.EnrollAgent(t.Context(), "download-strict-token", types.Node{Name: "dl-strict-agent", Hostname: "dl-strict-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := real.SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	largeSize := 2 * agentDownloadChunkSize
	largePath := filepath.Join(root, "big.bin")
	large := make([]byte, largeSize)
	for i := range large {
		large[i] = byte(i % 251)
	}
	if err := os.WriteFile(largePath, large, 0o600); err != nil {
		t.Fatal(err)
	}
	httpServer := httptest.NewServer(router)
	defer httpServer.Close()
	base := "/api/nodes/" + node + "/files"

	// serveCrafted answers every chunk with the genuine handler, except the
	// offsets whose crafted JSON is non-empty.
	serveCrafted := func(craft func(offset int64) string) *httptest.ResponseRecorder {
		t.Helper()
		agent, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(httpServer.URL, "http")+"/api/agent/files", http.Header{"Authorization": {"Bearer " + credential}})
		if err != nil {
			t.Fatal(err)
		}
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
				response := handler.Execute(t.Context(), request)
				if request.Download != nil {
					if crafted := craft(request.Download.Offset); crafted != "" {
						response = types.FileChannelResponse{Status: http.StatusOK, Data: []byte(crafted)}
					}
				}
				if agent.WriteJSON(response) != nil {
					return
				}
			}
		}()
		defer func() { agent.Close(); <-finished }()
		return fileConsoleRequest(t, router, http.MethodGet, base+"/download?path="+url.QueryEscape(largePath), nil)
	}

	overLimit := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x61}, 2*agentDownloadChunkSize))
	invalidFirst := []string{
		`{"name":"big.bin","size":-1,"modified_ns":"123"}`,
		`{"name":"","size":10,"modified_ns":"123"}`,
		`{"name":"../big.bin","size":10,"modified_ns":"123"}`,
		`{"name":"big.bin","size":10,"modified_ns":"soon"}`,
		`{"name":"big.bin","size":2,"modified_ns":"123","data":"QUFBQQ=="}`,
		`{"name":"big.bin","size":` + strconv.FormatInt(int64(largeSize), 10) + `,"modified_ns":"123","data":"` + overLimit + `"}`,
	}
	for i, crafted := range invalidFirst {
		response := serveCrafted(func(offset int64) string {
			if offset == 0 {
				return crafted
			}
			return ""
		})
		if response.Code != http.StatusBadGateway {
			t.Fatalf("case %d status=%d want 502 body=%s", i, response.Code, response.Body)
		}
		if !strings.Contains(response.Body.String(), "error") {
			t.Fatalf("case %d: 502 must carry a JSON error, body=%q", i, response.Body.String())
		}
	}

	// 已开始的传输遇到身份不符的后续块：只中止，不追加错误体。
	response := serveCrafted(func(offset int64) string {
		if offset == agentDownloadChunkSize {
			return `{"name":"big.bin","size":-5,"modified_ns":"123"}`
		}
		return ""
	})
	if response.Code != http.StatusOK {
		t.Fatalf("second-chunk status=%d want already-started 200 body=%s", response.Code, response.Body)
	}
	if response.Body.Len() != agentDownloadChunkSize {
		t.Fatalf("truncated body=%d want first chunk %d", response.Body.Len(), agentDownloadChunkSize)
	}
	if !bytes.Equal(response.Body.Bytes(), large[:agentDownloadChunkSize]) {
		t.Fatal("truncated body differs from the first chunk")
	}
}

// TestAgentFileDownloadRevokedCredentialStops 验证每块复核凭据：首块送达前
// 撤销 Agent 凭据，下一块复核失败，已开始的传输停在第一块且通道被关闭；
// 此后的新下载在传输开始前直接返回 403。
func TestAgentFileDownloadRevokedCredentialStops(t *testing.T) {
	s, router, _ := newFileTestRouter(t)
	s.allowInsecure = func() bool { return true }
	real := s.store.(*storage.Store)
	if err := real.CreateEnrollment(t.Context(), "download-revoke-token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := real.EnrollAgent(t.Context(), "download-revoke-token", types.Node{Name: "dl-revoke-agent", Hostname: "dl-revoke-agent"})
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	settings := types.FileSettings{NodeID: node, Enabled: true, DefaultRoot: root, Whitelist: []types.FilePath{{Path: root}}}
	if err := real.SaveFileSetting(t.Context(), settings); err != nil {
		t.Fatal(err)
	}
	largeSize := 2 * agentDownloadChunkSize
	largePath := filepath.Join(root, "big.bin")
	large := make([]byte, largeSize)
	for i := range large {
		large[i] = byte(i % 251)
	}
	if err := os.WriteFile(largePath, large, 0o600); err != nil {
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
			// Revoke before answering the first chunk so the control
			// center's second-chunk recheck deterministically sees the
			// revoked credential.
			if request.Download != nil && request.Download.Offset == 0 {
				if err := real.RevokeAgent(t.Context(), node); err != nil {
					t.Error(err)
				}
			}
			if agent.WriteJSON(handler.Execute(t.Context(), request)) != nil {
				return
			}
		}
	}()
	defer func() { agent.Close(); <-finished }()

	response := fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusOK {
		t.Fatalf("revoked status=%d want already-started 200 body=%s", response.Code, response.Body)
	}
	if response.Body.Len() != agentDownloadChunkSize {
		t.Fatalf("truncated body=%d want first chunk %d", response.Body.Len(), agentDownloadChunkSize)
	}
	if !bytes.Equal(response.Body.Bytes(), large[:agentDownloadChunkSize]) {
		t.Fatal("truncated body differs from the first chunk")
	}

	// 凭据撤销后的新下载在传输开始前被拒绝；通道清理与凭据复核存在时序
	// 竞争，403（凭据无效）与 503（通道已断开）都算拒绝，不能开始流。
	response = fileConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+node+"/files/download?path="+url.QueryEscape(largePath), nil)
	if response.Code != http.StatusForbidden && response.Code != http.StatusServiceUnavailable {
		t.Fatalf("post-revoke status=%d want 403 or 503 body=%s", response.Code, response.Body)
	}
}

// TestServeDownloadChunkOpenAndIdentity 直接验证分块服务端的打开与身份复核：
// 空文件也必须真正打开目标，目标缺失返回 404；请求校验后文件被替换时，
// 打开后的 SameFile/mtime 复核返回 409。
func TestServeDownloadChunkOpenAndIdentity(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "empty.txt")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	h := New(nil, nil, nil)
	download := &types.FileChannelDownload{Offset: 0, Limit: agentDownloadChunkSize}

	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	h.serveDownloadChunk(ctx, filepath.Join(root, "missing-empty.txt"), "empty.txt", info, download)
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("missing empty file status=%d want 404 body=%s", recorder.Code, recorder.Body)
	}

	recorder = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(recorder)
	h.serveDownloadChunk(ctx, path, "empty.txt", info, download)
	if recorder.Code != http.StatusOK {
		t.Fatalf("empty file status=%d want 200 body=%s", recorder.Code, recorder.Body)
	}
	var chunk fileDownloadChunk
	if err := json.Unmarshal(recorder.Body.Bytes(), &chunk); err != nil {
		t.Fatalf("empty chunk is not JSON: %s", recorder.Body)
	}
	if chunk.Name != "empty.txt" || chunk.Size != 0 || len(chunk.Data) != 0 {
		t.Fatalf("empty chunk=%+v", chunk)
	}

	replaced := filepath.Join(root, "replaced.txt")
	if err := os.WriteFile(replaced, []byte("v1"), 0o600); err != nil {
		t.Fatal(err)
	}
	replacedInfo, err := os.Stat(replaced)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(replaced); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(replaced, []byte("v2"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replaced, time.Now().Add(time.Second), time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	recorder = httptest.NewRecorder()
	ctx, _ = gin.CreateTestContext(recorder)
	h.serveDownloadChunk(ctx, replaced, "replaced.txt", replacedInfo, &types.FileChannelDownload{Offset: 0, Limit: agentDownloadChunkSize})
	if recorder.Code != http.StatusConflict {
		t.Fatalf("replaced file status=%d want 409 body=%s", recorder.Code, recorder.Body)
	}
}
