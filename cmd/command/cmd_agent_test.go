package command

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	err := runAgent(ctx, server.URL, "one-use", "named", configPath, nil, collect)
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
	err := runAgent(context.Background(), "https://example.com", "", "", filepath.Join(t.TempDir(), "missing.json"), nil, nil)
	if err == nil || !strings.Contains(err.Error(), "--token") {
		t.Fatalf("error = %v, want missing enrollment token", err)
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
	if err := writeAgentConfig(path, agentConfig{Server: "https://example.com", NodeID: "agent_x", Credential: "secret"}); err != nil {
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
	var config agentConfig
	if err := json5.Unmarshal(data, &config); err != nil {
		t.Fatal(err)
	}
	if config.Server != "https://example.com" || config.Token != "one-use" || config.Name != "web-01" {
		t.Fatalf("config = %#v", config)
	}
	if err := writeAgentConfig(path, agentConfig{Server: config.Server, NodeID: "agent_node", Credential: "secret"}); err != nil {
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
