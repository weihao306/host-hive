package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/titanous/json5"

	"host-hive/pkg/types"
)

func TestRunAgentEnrollsPersistsCredentialAndReports(t *testing.T) {
	var nodeID, credential string
	var cancel context.CancelFunc
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/agent/enroll":
			if r.Method != http.MethodPost {
				t.Errorf("enroll method = %s", r.Method)
			}
			var req struct {
				Token string     `json:"token"`
				Node  types.Node `json:"node"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			if req.Token != "one-use" || req.Node.Name != "named" {
				t.Errorf("enroll request = %#v", req)
			}
			nodeID, credential = "agent_test", "secret-credential"
			_ = json.NewEncoder(w).Encode(map[string]string{"node_id": nodeID, "credential": credential})
		case "/api/agent/files":
			http.Error(w, "file channel unavailable", http.StatusServiceUnavailable)
		case "/api/agent/heartbeat":
			if r.Method != http.MethodPut || r.Header.Get("Authorization") != "Bearer "+credential {
				t.Errorf("heartbeat request method/auth = %s/%q", r.Method, r.Header.Get("Authorization"))
			}
			var node types.Node
			if err := json.NewDecoder(r.Body).Decode(&node); err != nil {
				t.Error(err)
			}
			if node.ID != nodeID || node.Name != "named" {
				t.Errorf("reported node = %#v", node)
			}
			if cancel != nil {
				cancel()
			}
			w.WriteHeader(http.StatusOK)
		case "/api/agent/tasks/next":
			// 任务循环独立长轮询领取任务；本次测试不下发任务。
			_, _ = w.Write([]byte(`{"task":null}`))
		case "/api/agent/ssl/files":
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case "/api/agent/monitoring":
			_, _ = w.Write([]byte(`{"requests":[],"enabled":true}`))
		case "/api/agent/alert-emails":
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case "/api/agent/firewall":
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case "/api/agent/ssh":
			_, _ = w.Write([]byte(`{"requests":[]}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "agent.json")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	collectCount := 0
	collect := func() (types.Node, error) {
		collectCount++
		return types.Node{ID: "local", Name: "host", Hostname: "host", OS: "Linux", Arch: "amd64", Metrics: types.Metrics{CPUCount: 2, LoadAverage: []float64{0, 0, 0}}}, nil
	}
	err := Run(ctx, server.URL, "one-use", "named", configPath, "", nil, collect)
	if err != nil {
		t.Fatal(err)
	}
	if collectCount != 2 {
		t.Fatalf("collect called %d times, want enrollment and heartbeat", collectCount)
	}

	config, err := readAgentConfig(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.NodeID != nodeID || config.Credential != credential || config.Server != strings.TrimRight(server.URL, "/") {
		t.Fatalf("config = %#v", config)
	}
	info, err := os.Stat(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("config mode = %o, want 600", info.Mode().Perm())
	}
}

func TestAgentAllowsInsecureRemoteHTTP(t *testing.T) {
	if got, err := validateAgentServerURL("http://example.com"); err != nil || got != "http://example.com" {
		t.Fatalf("validated remote HTTP URL = %q, error = %v", got, err)
	}
	if got, err := validateAgentServerURL("http://127.0.0.1:8080/base/"); err != nil || got != "http://127.0.0.1:8080/base" {
		t.Fatalf("validated URL = %q, error = %v", got, err)
	}
}

func TestRunAgentRequiresEnrollmentTokenForMissingConfig(t *testing.T) {
	err := Run(context.Background(), "https://example.com", "", "", filepath.Join(t.TempDir(), "missing.json"), "", nil, nil)
	if err == nil || !strings.Contains(err.Error(), "--token") {
		t.Fatalf("error = %v, want missing enrollment token", err)
	}
}

// TestRunAgentProbesWebsitesEachCycle 确认 Agent 主循环在每轮上报后读取目标列表，
// 在本机探测代理目标连通性并回报结果，随后正常退出。
func TestRunAgentProbesWebsitesEachCycle(t *testing.T) {
	reachable, unreachable := startProbeListener(t), freeProbeAddress(t)
	var reported struct {
		Results []types.WebsiteReachabilityReport `json:"results"`
	}
	var cancel context.CancelFunc
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer secret-credential" {
			t.Errorf("%s authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch {
		case r.URL.Path == "/api/agent/heartbeat":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/agent/tasks/next":
			_, _ = w.Write([]byte(`{}`))
		case r.URL.Path == "/api/agent/websites" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"websites": []map[string]string{
				{"id": "site_up", "target_type": "url", "target": "http://" + reachable},
				{"id": "site_down", "target_type": "url", "target": "http://" + unreachable},
			}})
		case r.URL.Path == "/api/agent/ssl/certificates" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"certificates":[]}`))
		case r.URL.Path == "/api/agent/files":
			http.Error(w, "file channel unavailable", http.StatusServiceUnavailable)
		case r.URL.Path == "/api/agent/ssl/files" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/monitoring" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/alert-emails" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/firewall" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/ssh" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/websites/reachability" && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&reported); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
			// 延迟结束主循环，确保客户端已完整收到响应；
			// 立即取消会让 Agent 把成功上报误判为失败。
			if cancel != nil {
				time.AfterFunc(200*time.Millisecond, cancel)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "agent.json")
	if err := writeAgentConfig(configPath, Config{
		Server:     strings.TrimRight(server.URL, "/"),
		NodeID:     "agent_web",
		Credential: "secret-credential",
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	collect := func() (types.Node, error) {
		return types.Node{ID: "agent_web", Name: "edge", Hostname: "edge-1", OS: "Linux", Arch: "amd64",
			Metrics: types.Metrics{CPUCount: 2, LoadAverage: []float64{0, 0, 0}}}, nil
	}
	if err := Run(ctx, server.URL, "", "", configPath, "", nil, collect); err != nil {
		t.Fatal(err)
	}
	if len(reported.Results) != 2 {
		t.Fatalf("reported results = %#v", reported.Results)
	}
	if reported.Results[0].ID != "site_up" || reported.Results[0].Status != types.WebsiteReachOK {
		t.Fatalf("reachable result = %#v", reported.Results[0])
	}
	if reported.Results[1].ID != "site_down" ||
		reported.Results[1].Status != types.WebsiteReachUnreachable ||
		reported.Results[1].Error == "" {
		t.Fatalf("unreachable result = %#v", reported.Results[1])
	}
}

// TestRunAgentClaimsTaskByLongPoll 确认任务循环用长轮询即时领取任务：
// 控制中心在请求挂起期间才下发任务，Agent 不必等待 30 秒心跳周期就能执行并回报结果。
func TestRunAgentClaimsTaskByLongPoll(t *testing.T) {
	payload := `[{"id":"site_1","node_id":"agent_web","domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000"}]`
	var (
		mu        sync.Mutex
		served    bool
		result    map[string]string
		appliedAt time.Time
	)
	var cancel context.CancelFunc
	started := time.Now()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/agent/tasks/next":
			if r.URL.Query().Get("wait") == "" {
				t.Errorf("task claim did not request a long poll: %q", r.URL.RawQuery)
			}
			mu.Lock()
			first := !served
			served = true
			mu.Unlock()
			if !first {
				_, _ = w.Write([]byte(`{"task":null}`))
				return
			}
			// 模拟任务在长轮询挂起期间入队：控制中心唤醒请求并返回任务。
			time.Sleep(300 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{"task": map[string]string{
				"id": "task-1", "type": types.AgentTaskWebsiteApply, "method": "config:edge.test", "payload": payload,
			}})
		case r.URL.Path == "/api/agent/heartbeat":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/agent/websites":
			_, _ = w.Write([]byte(`{"websites":[]}`))
		case r.URL.Path == "/api/agent/ssl/certificates" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"certificates":[]}`))
		case r.URL.Path == "/api/agent/files":
			http.Error(w, "file channel unavailable", http.StatusServiceUnavailable)
		case r.URL.Path == "/api/agent/ssl/files" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/monitoring" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/alert-emails" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/firewall" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case r.URL.Path == "/api/agent/ssh" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"requests":[]}`))
		case strings.HasPrefix(r.URL.Path, "/api/agent/tasks/") && r.Method == http.MethodPut:
			mu.Lock()
			_ = json.NewDecoder(r.Body).Decode(&result)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
			if cancel != nil {
				time.AfterFunc(200*time.Millisecond, cancel)
			}
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "agent.json")
	if err := writeAgentConfig(configPath, Config{
		Server:     strings.TrimRight(server.URL, "/"),
		NodeID:     "agent_web",
		Credential: "secret-credential",
	}); err != nil {
		t.Fatal(err)
	}

	original := applyAgentWebsites
	t.Cleanup(func() { applyAgentWebsites = original })
	var gotPayload string
	applyAgentWebsites = func(_ context.Context, body string) error {
		mu.Lock()
		gotPayload, appliedAt = body, time.Now()
		mu.Unlock()
		return nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	collect := func() (types.Node, error) {
		return types.Node{ID: "agent_web", Name: "edge", Hostname: "edge-1", OS: "Linux", Arch: "amd64",
			Nginx: types.Nginx{Installed: true, Running: true}}, nil
	}
	if err := Run(ctx, server.URL, "", "", configPath, "", nil, collect); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotPayload != payload {
		t.Fatalf("applied payload = %q, want %q", gotPayload, payload)
	}
	if result["status"] != "succeeded" {
		t.Fatalf("reported result = %#v", result)
	}
	// 任务在长轮询挂起后立即执行，远快于 30 秒心跳周期。
	if elapsed := appliedAt.Sub(started); elapsed > 10*time.Second {
		t.Fatalf("task ran %v after agent start, want immediate pickup by long poll", elapsed)
	}
}

// TestRunAgentWokenClaimDrainsFilesWithoutFallbackPoll 验证被非任务唤醒的领取语义：
// 服务端因证书文件读取请求返回 task:null + wake:true 时，Agent 立即拉取并回报文件请求，
// 然后不经过 5 秒回退轮询间隔直接重新领取（wake 标记表明服务端支持长轮询）。
func TestRunAgentWokenClaimDrainsFilesWithoutFallbackPoll(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ca.cer"), []byte("ca-pem"), 0o644); err != nil {
		t.Fatal(err)
	}
	var (
		mu         sync.Mutex
		claims     []time.Time
		fileReport *types.AgentSSLFileResult
		filesDone  = make(chan struct{})
	)
	var (
		ctx    context.Context
		cancel context.CancelFunc
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/agent/tasks/next":
			if r.URL.Query().Get("wait") == "" {
				t.Errorf("task claim did not request a long poll: %q", r.URL.RawQuery)
			}
			mu.Lock()
			claims = append(claims, time.Now())
			count := len(claims)
			mu.Unlock()
			if count >= 2 {
				_, _ = w.Write([]byte(`{"task":null,"wake":true}`))
				if cancel != nil {
					time.AfterFunc(100*time.Millisecond, cancel)
				}
				return
			}
			// 模拟控制中心因证书文件读取请求唤醒长轮询：无任务，带 wake 标记返回。
			_, _ = w.Write([]byte(`{"task":null,"wake":true}`))
		case r.URL.Path == "/api/agent/files":
			http.Error(w, "file channel unavailable", http.StatusServiceUnavailable)
		case r.URL.Path == "/api/agent/ssl/files" && r.Method == http.MethodGet:
			mu.Lock()
			done := fileReport != nil
			mu.Unlock()
			if done {
				_, _ = w.Write([]byte(`{"requests":[]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": []types.AgentSSLFileRequest{
				{ID: "req_wake", Domain: "wake.test", ECC: true, CertDir: dir, File: "ca.cer"},
			}})
		case r.URL.Path == "/api/agent/ssl/files" && r.Method == http.MethodPut:
			var report struct {
				Results []types.AgentSSLFileResult `json:"results"`
			}
			if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
			mu.Lock()
			if len(report.Results) > 0 && fileReport == nil {
				result := report.Results[0]
				fileReport = &result
				close(filesDone)
			}
			mu.Unlock()
		case r.URL.Path == "/api/agent/heartbeat":
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/agent/websites":
			_, _ = w.Write([]byte(`{"websites":[]}`))
		case r.URL.Path == "/api/agent/ssl/certificates" && r.Method == http.MethodGet:
			_, _ = w.Write([]byte(`{"certificates":[]}`))
		default:
			// 心跳循环的探测/上报失败只记日志，这里放行避免干扰任务循环断言。
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer server.Close()

	configPath := filepath.Join(t.TempDir(), "agent.json")
	if err := writeAgentConfig(configPath, Config{
		Server:     strings.TrimRight(server.URL, "/"),
		NodeID:     "agent_wake",
		Credential: "secret-credential",
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	collect := func() (types.Node, error) {
		return types.Node{ID: "agent_wake", Name: "edge", Hostname: "edge-1", OS: "Linux", Arch: "amd64",
			Nginx: types.Nginx{Installed: true, Running: true}}, nil
	}
	if err := Run(ctx, server.URL, "", "", configPath, "", nil, collect); err != nil {
		t.Fatal(err)
	}

	select {
	case <-filesDone:
	case <-time.After(2 * time.Second):
		t.Fatal("agent did not drain ssl file requests after woken claim")
	}
	mu.Lock()
	defer mu.Unlock()
	if fileReport == nil || !fileReport.Found || fileReport.Content != "ca-pem" {
		t.Fatalf("file report = %#v", fileReport)
	}
	if len(claims) < 2 {
		t.Fatalf("claims = %d, want re-claim after woken null", len(claims))
	}
	// wake 标记跳过了 5 秒回退轮询：两次领取之间只有 drain 的耗时。
	if gap := claims[1].Sub(claims[0]); gap > 2*time.Second {
		t.Fatalf("re-claim happened %v after woken null, want no fallback poll sleep", gap)
	}
}

func TestRunAgentTaskAppliesWebsites(t *testing.T) {
	var result map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/agent/tasks/") && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/agent/heartbeat":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	original := applyAgentWebsites
	t.Cleanup(func() { applyAgentWebsites = original })
	var gotPayload string
	applyAgentWebsites = func(_ context.Context, payload string) error {
		gotPayload = payload
		return nil
	}

	payload := `[{"id":"site_1","node_id":"agent_web","domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000"}]`
	installed := func() (types.Node, error) {
		return types.Node{ID: "agent_web", Name: "edge", Hostname: "edge-1", Nginx: types.Nginx{Installed: true, Running: true}}, nil
	}
	task := agentTask{ID: "task-1", Type: types.AgentTaskWebsiteApply, Payload: payload}
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_web", task, installed); err != nil {
		t.Fatal(err)
	}
	if gotPayload != payload {
		t.Fatalf("apply payload = %q, want %q", gotPayload, payload)
	}
	if result["status"] != "succeeded" {
		t.Fatalf("reported result = %#v", result)
	}

	// 未安装 Nginx 时任务失败并上报错误。
	missing := func() (types.Node, error) {
		return types.Node{ID: "agent_web", Name: "edge", Hostname: "edge-1"}, nil
	}
	gotPayload = ""
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_web", agentTask{ID: "task-2", Type: types.AgentTaskWebsiteApply, Payload: payload}, missing); err != nil {
		t.Fatal(err)
	}
	if gotPayload != "" {
		t.Fatalf("apply called without nginx, payload = %q", gotPayload)
	}
	if result["status"] != "failed" || !strings.Contains(result["error"], "nginx") {
		t.Fatalf("reported failure = %#v", result)
	}

	// 未知任务类型被拒绝。
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_web", agentTask{ID: "task-3", Type: "shell.exec"}, installed); err != nil {
		t.Fatal(err)
	}
	if result["status"] != "failed" || result["error"] != "unsupported task" {
		t.Fatalf("unsupported task result = %#v", result)
	}
}

// TestRunAgentTaskPurgesWebsiteCache 验证 website.cache_purge 任务在 Agent 主机上执行：
// 成功时把删除的文件数写入任务日志，未安装 Nginx 或清除失败时上报 failed 并携带错误信息。
// 清除缓存不改变站点配置，因此整个流程不触发 nginx -t 与 reload。
func TestRunAgentTaskPurgesWebsiteCache(t *testing.T) {
	var (
		mu     sync.Mutex
		result map[string]string
		logs   []string
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasSuffix(r.URL.Path, "/log") && r.Method == http.MethodPut:
			var body struct {
				Chunk string `json:"chunk"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			mu.Lock()
			logs = append(logs, body.Chunk)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		case strings.HasPrefix(r.URL.Path, "/api/agent/tasks/") && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/agent/heartbeat":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	original := purgeAgentWebsiteCache
	t.Cleanup(func() { purgeAgentWebsiteCache = original })
	var gotPayload string
	purgeAgentWebsiteCache = func(_ context.Context, payload string) (int, error) {
		gotPayload = payload
		return 7, nil
	}

	payload := `{"domain":"edge.test","path":"/srv/cache/edge.test"}`
	installed := func() (types.Node, error) {
		return types.Node{ID: "agent_web", Name: "edge", Hostname: "edge-1", Nginx: types.Nginx{Installed: true, Running: true}}, nil
	}
	task := agentTask{ID: "task-purge", Type: types.AgentTaskWebsiteCachePurge,
		Method: types.WebsiteTaskMethod(types.WebsiteOpCachePurge, "edge.test"), Payload: payload}
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_web", task, installed); err != nil {
		t.Fatal(err)
	}
	if gotPayload != payload {
		t.Fatalf("purge payload = %q, want %q", gotPayload, payload)
	}
	mu.Lock()
	if result["status"] != "succeeded" || result["error"] != "" {
		t.Fatalf("reported result = %#v", result)
	}
	if len(logs) != 1 || strings.TrimSpace(logs[0]) != "已删除 7 个缓存文件" {
		t.Fatalf("task logs = %#v", logs)
	}
	mu.Unlock()

	// 未安装 Nginx 时任务失败，且不触碰文件系统。
	missing := func() (types.Node, error) {
		return types.Node{ID: "agent_web", Name: "edge", Hostname: "edge-1"}, nil
	}
	gotPayload = ""
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_web",
		agentTask{ID: "task-purge-2", Type: types.AgentTaskWebsiteCachePurge, Payload: payload}, missing); err != nil {
		t.Fatal(err)
	}
	if gotPayload != "" {
		t.Fatalf("purge called without nginx, payload = %q", gotPayload)
	}
	mu.Lock()
	if result["status"] != "failed" || !strings.Contains(result["error"], "nginx") {
		t.Fatalf("reported failure = %#v", result)
	}
	mu.Unlock()

	// 清除失败（如载荷非法、目录不可写）时上报 Agent 给出的错误，不写成功日志。
	decodeErr := errors.New("decode cache purge task payload: unexpected end of JSON input")
	purgeAgentWebsiteCache = func(_ context.Context, _ string) (int, error) { return 0, decodeErr }
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_web",
		agentTask{ID: "task-purge-3", Type: types.AgentTaskWebsiteCachePurge, Payload: ""}, installed); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if result["status"] != "failed" || result["error"] != decodeErr.Error() {
		t.Fatalf("reported failure = %#v", result)
	}
	if len(logs) != 1 {
		t.Fatalf("task logs after failure = %#v", logs)
	}
}

func TestRunAgentTaskNginxServiceOperations(t *testing.T) {
	var result map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/agent/tasks/") && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&result); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
		case r.URL.Path == "/api/agent/heartbeat":
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	original := nginxServiceTaskOps
	t.Cleanup(func() { nginxServiceTaskOps = original })
	var ran []string
	nginxServiceTaskOps = map[string]func(context.Context) error{}
	for _, taskType := range []string{"nginx.start", "nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall"} {
		nginxServiceTaskOps[taskType] = func(context.Context) error {
			ran = append(ran, taskType)
			return nil
		}
	}

	installed := func() (types.Node, error) {
		return types.Node{ID: "agent_svc", Name: "edge", Hostname: "edge-1", Nginx: types.Nginx{Installed: true, Running: true}}, nil
	}
	for _, taskType := range []string{"nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall"} {
		if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_svc", agentTask{ID: "task-" + taskType, Type: taskType}, installed); err != nil {
			t.Fatal(err)
		}
		if result["status"] != "succeeded" {
			t.Fatalf("%s reported result = %#v", taskType, result)
		}
	}
	if strings.Join(ran, ",") != "nginx.stop,nginx.restart,nginx.reload,nginx.uninstall" {
		t.Fatalf("ran operations = %v", ran)
	}

	// 未安装 Nginx 时服务操作任务失败。
	ran = nil
	missing := func() (types.Node, error) {
		return types.Node{ID: "agent_svc", Name: "edge", Hostname: "edge-1"}, nil
	}
	if err := runAgentTask(context.Background(), server.Client(), server.URL, "cred", "agent_svc", agentTask{ID: "task-missing", Type: "nginx.reload"}, missing); err != nil {
		t.Fatal(err)
	}
	if result["status"] != "failed" || !strings.Contains(result["error"], "nginx is not installed") {
		t.Fatalf("reported failure = %#v", result)
	}
	if len(ran) != 0 {
		t.Fatalf("service operation ran without nginx: %v", ran)
	}
}

func TestAgentConfigWriteIsPrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "agent.json")
	if err := writeAgentConfig(path, Config{Server: "https://example.com", NodeID: "agent_x", Credential: "secret"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %o", info.Mode().Perm())
	}
}

func TestAgentConfigCanIncludeEnrollmentSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.json")
	data := []byte(`{
		// first-run registration settings
		server: 'https://example.com',
		token: 'one-use',
		name: 'web-01',
	}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	var config Config
	if err := json5.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config.Server != "https://example.com" || config.Token != "one-use" || config.Name != "web-01" {
		t.Fatalf("config = %#v", config)
	}
	if err := writeAgentConfig(path, Config{Server: config.Server, NodeID: "agent_node", Credential: "secret"}); err != nil {
		t.Fatal(err)
	}
	stored, err := readAgentConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Token != "" || stored.Credential != "secret" {
		t.Fatalf("stored credentials = %#v", stored)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}
}

// startProbeListener 启动一个接受并立即关闭连接的 TCP 监听器，返回其地址。
func startProbeListener(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener.Addr().String()
}

// freeProbeAddress 返回一个当前没有监听的回环地址，探测必然被拒绝。
func freeProbeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	return address
}

// TestProbeAgentWebsitesReportsLocalResults 确认 Agent 在自己的主机上探测代理目标并上报结果：
// 可连接的目标报 ok，连接被拒绝的目标报 unreachable。
func TestProbeAgentWebsitesReportsLocalResults(t *testing.T) {
	reachable, unreachable := startProbeListener(t), freeProbeAddress(t)
	var reported struct {
		Results []types.WebsiteReachabilityReport `json:"results"`
	}
	reports := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer cred" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/api/agent/websites" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"websites": []map[string]string{
				{"id": "site_up", "target_type": "url", "target": "http://" + reachable},
				{"id": "site_down", "target_type": "url", "target": "http://" + unreachable},
			}})
		case r.URL.Path == "/api/agent/websites/reachability" && r.Method == http.MethodPut:
			reports++
			if err := json.NewDecoder(r.Body).Decode(&reported); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	if err := probeAgentWebsites(context.Background(), server.Client(), server.URL, "cred"); err != nil {
		t.Fatalf("probe agent websites: %v", err)
	}
	if reports != 1 {
		t.Fatalf("reports = %d, want one upload", reports)
	}
	if len(reported.Results) != 2 {
		t.Fatalf("results = %#v", reported.Results)
	}
	if reported.Results[0].ID != "site_up" || reported.Results[0].Status != types.WebsiteReachOK {
		t.Fatalf("reachable result = %#v", reported.Results[0])
	}
	if reported.Results[1].ID != "site_down" || reported.Results[1].Status != types.WebsiteReachUnreachable || reported.Results[1].Error == "" {
		t.Fatalf("unreachable result = %#v", reported.Results[1])
	}
}

// TestProbeAgentWebsitesSkipsEmptyNode 确认节点没有网站时不发起上报，凭据无效时返回错误。
func TestProbeAgentWebsitesSkipsEmptyNode(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		requests++
		if r.URL.Path == "/api/agent/websites/reachability" {
			t.Error("reachability uploaded without websites")
		}
		if r.Header.Get("Authorization") != "Bearer cred" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"websites":[]}`))
	}))
	defer server.Close()

	if err := probeAgentWebsites(context.Background(), server.Client(), server.URL, "cred"); err != nil {
		t.Fatalf("probe empty node: %v", err)
	}
	if requests != 1 {
		t.Fatalf("requests = %d, want only the target list", requests)
	}
	if err := probeAgentWebsites(context.Background(), server.Client(), server.URL, "bogus"); err == nil {
		t.Fatal("probe with invalid credential should fail")
	}
}
