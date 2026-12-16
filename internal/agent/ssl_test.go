package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

// TestReadAgentSSLFile 覆盖 Agent 读取证书文件的路径解析与安全约束：
// 优先使用控制中心下发的绝对路径，其次证书目录，最后按 acme home 推导；
// 非法文件名、缺失文件与超大文件都被拒绝。
func TestReadAgentSSLFile(t *testing.T) {
	dir := t.TempDir()
	content := "-----BEGIN PRIVATE KEY-----\nsecret\n-----END PRIVATE KEY-----\n"
	if err := os.WriteFile(filepath.Join(dir, "fullchain.cer"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	// 显式路径优先。
	if result := readAgentSSLFile(types.AgentSSLFileRequest{
		ID: "req_1", File: "fullchain.cer", Path: filepath.Join(dir, "fullchain.cer"),
	}, ""); !result.Found || result.Content != content || result.ID != "req_1" {
		t.Fatalf("explicit path result = %#v", result)
	}

	// 无路径时按证书目录 + 文件名解析。
	if result := readAgentSSLFile(types.AgentSSLFileRequest{
		ID: "req_2", File: "fullchain.cer", CertDir: dir,
	}, ""); !result.Found || result.Content != content {
		t.Fatalf("cert dir result = %#v", result)
	}

	// 都没有时按 acme home + 目录规则推导。
	home := t.TempDir()
	certDir := filepath.Join(home, types.AcmeCertDirName("agent.test", true))
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certDir, "ca.cer"), []byte("ca"), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := readAgentSSLFile(types.AgentSSLFileRequest{
		ID: "req_3", Domain: "agent.test", ECC: true, File: "ca.cer",
	}, home); !result.Found || result.Content != "ca" {
		t.Fatalf("home fallback result = %#v", result)
	}

	// 文件名带路径分隔符或上跳时拒绝，防止越权读取任意文件。
	for _, name := range []string{"", "../etc/passwd", `..\secret`, "a/b.cer"} {
		if result := readAgentSSLFile(types.AgentSSLFileRequest{ID: "req_x", File: name, CertDir: dir}, home); result.Found || result.Error == "" {
			t.Fatalf("name %q result = %#v, want rejected", name, result)
		}
	}

	// 文件不存在。
	if result := readAgentSSLFile(types.AgentSSLFileRequest{
		ID: "req_4", File: "missing.cer", CertDir: dir,
	}, home); result.Found || !strings.Contains(result.Error, "不存在") {
		t.Fatalf("missing result = %#v", result)
	}

	// 超出大小上限。
	big := filepath.Join(dir, "big.cer")
	if err := os.WriteFile(big, make([]byte, types.SSLCertFileMaxBytes+1), 0o644); err != nil {
		t.Fatal(err)
	}
	if result := readAgentSSLFile(types.AgentSSLFileRequest{
		ID: "req_5", File: "big.cer", Path: big,
	}, home); result.Found || !strings.Contains(result.Error, "大小限制") {
		t.Fatalf("oversize result = %#v", result)
	}
}

// TestDrainAgentSSLFiles 覆盖拉取-读取-回报的完整链路：控制中心下发两条读取请求，
// Agent 读取成功的一条回报内容，失败的一条回报 found=false 与错误说明。
func TestDrainAgentSSLFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "ca.cer"), []byte("ca-pem"), 0o644); err != nil {
		t.Fatal(err)
	}
	var reported struct {
		Results []types.AgentSSLFileResult `json:"results"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer secret-credential" {
			t.Errorf("%s authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		switch {
		case r.URL.Path == "/api/agent/ssl/files" && r.Method == http.MethodGet:
			_ = json.NewEncoder(w).Encode(map[string]any{"requests": []types.AgentSSLFileRequest{
				{ID: "req_ok", Domain: "agent.test", ECC: true, CertDir: dir, File: "ca.cer"},
				{ID: "req_gone", Domain: "agent.test", ECC: true, CertDir: dir, File: "missing.cer"},
			}})
		case r.URL.Path == "/api/agent/ssl/files" && r.Method == http.MethodPut:
			if err := json.NewDecoder(r.Body).Decode(&reported); err != nil {
				t.Error(err)
			}
			w.WriteHeader(http.StatusOK)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	if err := drainAgentSSLFiles(t.Context(), server.Client(), server.URL, "secret-credential"); err != nil {
		t.Fatal(err)
	}
	if len(reported.Results) != 2 {
		t.Fatalf("results = %#v", reported.Results)
	}
	byID := map[string]types.AgentSSLFileResult{}
	for _, result := range reported.Results {
		byID[result.ID] = result
	}
	if ok := byID["req_ok"]; !ok.Found || ok.Content != "ca-pem" {
		t.Fatalf("req_ok result = %#v", ok)
	}
	if gone := byID["req_gone"]; gone.Found || gone.Error == "" {
		t.Fatalf("req_gone result = %#v", gone)
	}
}
