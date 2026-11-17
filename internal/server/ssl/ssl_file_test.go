package ssl_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/internal/server/internal/testkit"
	acmeops "host-hive/internal/system/acme"
	"host-hive/pkg/types"
)

// TestGetSSLCertificateFileLocal 覆盖本机节点：查看（text/plain）、下载（附件，
// 含私钥）、证书或文件不存在、缺少参数与未登录。
func TestGetSSLCertificateFileLocal(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	home := t.TempDir()
	seedSSLNode(t, s, sslTestNode(home, true, true))
	dir := filepath.Join(home, "local.test_ecc")
	writeSSLCertFiles(t, dir, "local.test", 60)
	status, err := acmeops.ParseCertificateFiles(dir)
	if err != nil {
		t.Fatal(err)
	}
	cert := seedSSLCert(t, s, types.SSLCertificate{Domain: "local.test", Status: types.SSLCertActive,
		CertDir: dir, Files: status.Files})
	base := "/api/nodes/local/ssl/certificates/" + cert.ID + "/file"

	fullchain, err := os.ReadFile(filepath.Join(dir, "fullchain.cer"))
	if err != nil {
		t.Fatal(err)
	}
	response := testkit.ConsoleRequest(t, router, http.MethodGet, base+"?name=fullchain.cer", "")
	if response.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", response.Code, response.Body)
	}
	if got := response.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/plain") {
		t.Fatalf("view content type = %q", got)
	}
	if response.Body.String() != string(fullchain) {
		t.Fatalf("view body = %q, want fullchain PEM", response.Body)
	}

	keyName := types.AcmeKeyFileName("local.test")
	keyPEM, err := os.ReadFile(filepath.Join(dir, keyName))
	if err != nil {
		t.Fatal(err)
	}
	response = testkit.ConsoleRequest(t, router, http.MethodGet, base+"?name="+keyName+"&download=1", "")
	if response.Code != http.StatusOK {
		t.Fatalf("download status=%d body=%s", response.Code, response.Body)
	}
	if disposition := response.Header().Get("Content-Disposition"); disposition != `attachment; filename="`+keyName+`"` {
		t.Fatalf("disposition = %q", disposition)
	}
	if response.Body.String() != string(keyPEM) {
		t.Fatalf("download body = %q, want private key PEM", response.Body)
	}

	// 证书或文件不存在、参数缺失。
	if missing := testkit.ConsoleRequest(t, router, http.MethodGet,
		"/api/nodes/local/ssl/certificates/cert_missing/file?name=fullchain.cer", ""); missing.Code != http.StatusNotFound {
		t.Fatalf("missing cert status=%d body=%s", missing.Code, missing.Body)
	}
	if unknown := testkit.ConsoleRequest(t, router, http.MethodGet, base+"?name=other.cer", ""); unknown.Code != http.StatusNotFound {
		t.Fatalf("unknown file status=%d body=%s", unknown.Code, unknown.Body)
	}
	if bad := testkit.ConsoleRequest(t, router, http.MethodGet, base, ""); bad.Code != http.StatusBadRequest {
		t.Fatalf("missing name status=%d body=%s", bad.Code, bad.Body)
	}
	if removed := filepath.Join(dir, keyName); os.Remove(removed) == nil {
		if gone := testkit.ConsoleRequest(t, router, http.MethodGet, base+"?name="+keyName, ""); gone.Code != http.StatusNotFound {
			t.Fatalf("gone file status=%d body=%s", gone.Code, gone.Body)
		}
	}

	// 未登录访问返回 401。
	unauthed := httptest.NewRequest(http.MethodGet, base+"?name=fullchain.cer", nil)
	unauthedResponse := httptest.NewRecorder()
	router.ServeHTTP(unauthedResponse, unauthed)
	if unauthedResponse.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status=%d", unauthedResponse.Code)
	}
}

// TestGetSSLCertificateFileAgent 覆盖 Agent 节点：控制中心下发读取请求、Agent 拉取并回报
// 成功与失败（found=false）两种结果，以及完成后登记簿被清理。
func TestGetSSLCertificateFileAgent(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	nodeID, credential := enrollSSLAgent(t, s, router)
	s.SSL.FileWait = 5 * time.Second
	certDir := "/home/agent/.acme.sh/agent.test_ecc"
	cert := seedSSLCert(t, s, types.SSLCertificate{
		NodeID: nodeID, Domain: "agent.test", Status: types.SSLCertActive,
		CertDir: certDir, Files: []types.SSLCertFile{
			{Name: "fullchain.cer", Path: certDir + "/fullchain.cer", Size: 2048},
			{Name: types.AcmeKeyFileName("agent.test"), Path: certDir + "/agent.test.key", Size: 227},
		}})
	base := "/api/nodes/" + nodeID + "/ssl/certificates/" + cert.ID + "/file"

	// 成功路径：查看请求在 Agent 回报后返回内容。
	var view *httptest.ResponseRecorder
	viewDone := make(chan struct{})
	go func() {
		defer close(viewDone)
		view = testkit.ConsoleRequest(t, router, http.MethodGet, base+"?name=fullchain.cer", "")
	}()
	request := awaitAgentSSLFileRequest(t, router, credential)
	if request.CertID != cert.ID || request.Domain != "agent.test" || !request.ECC ||
		request.CertDir != certDir || request.File != "fullchain.cer" || request.Path != certDir+"/fullchain.cer" {
		t.Fatalf("request = %#v", request)
	}
	report := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/files", credential,
		`{"results":[{"id":"`+request.ID+`","found":true,"content":"-----BEGIN CERTIFICATE-----"}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("report status=%d body=%s", report.Code, report.Body)
	}
	<-viewDone
	if view.Code != http.StatusOK {
		t.Fatalf("view status=%d body=%s", view.Code, view.Body)
	}
	if view.Body.String() != "-----BEGIN CERTIFICATE-----" {
		t.Fatalf("view body = %q", view.Body)
	}
	if pending := countAgentSSLFileRequests(t, router, credential); pending != 0 {
		t.Fatalf("registry not cleared, pending = %d", pending)
	}

	// 失败路径：Agent 回报文件不存在，查看请求得到 404。
	var failed *httptest.ResponseRecorder
	failedDone := make(chan struct{})
	go func() {
		defer close(failedDone)
		failed = testkit.ConsoleRequest(t, router, http.MethodGet, base+"?name=agent.test.key", "")
	}()
	request = awaitAgentSSLFileRequest(t, router, credential)
	report = testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/files", credential,
		`{"results":[{"id":"`+request.ID+`","found":false,"error":"文件不存在或不可读"}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("failed report status=%d body=%s", report.Code, report.Body)
	}
	<-failedDone
	if failed.Code != http.StatusNotFound {
		t.Fatalf("failed view status=%d body=%s", failed.Code, failed.Body)
	}
	if !strings.Contains(failed.Body.String(), "文件不存在或不可读") {
		t.Fatalf("failed view body = %q", failed.Body)
	}

	// 无效的回报被忽略：未知 ID 不报错。
	ignored := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/files", credential,
		`{"results":[{"id":"req_unknown","found":true,"content":"x"}]}`)
	if ignored.Code != http.StatusOK {
		t.Fatalf("ignored report status=%d body=%s", ignored.Code, ignored.Body)
	}
	if tooMany := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/files", credential,
		`{"results":[`+strings.Repeat(`{"id":"x"},`, 51)+`]}`); tooMany.Code != http.StatusBadRequest {
		t.Fatalf("too many status=%d body=%s", tooMany.Code, tooMany.Body)
	}
	if bad := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/files", credential, `{"results":"bad"}`); bad.Code != http.StatusBadRequest {
		t.Fatalf("bad body status=%d body=%s", bad.Code, bad.Body)
	}

	// 未认证的 Agent 拉取/回报被拒绝。
	unauthed := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/ssl/files", "bad-credential", "")
	if unauthed.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated agent status=%d", unauthed.Code)
	}
}

// TestGetSSLCertificateFileAgentTimeout Agent 不在线时查看请求超时返回 504，
// 超时的请求会从登记簿清除。
func TestGetSSLCertificateFileAgentTimeout(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	nodeID, credential := enrollSSLAgent(t, s, router)
	s.SSL.FileWait = 50 * time.Millisecond
	cert := seedSSLCert(t, s, types.SSLCertificate{
		NodeID: nodeID, Domain: "timeout.test", Status: types.SSLCertActive,
		CertDir: "/home/agent/.acme.sh/timeout.test_ecc",
		Files:   []types.SSLCertFile{{Name: "fullchain.cer", Path: "/home/agent/.acme.sh/timeout.test_ecc/fullchain.cer", Size: 1}},
	})
	response := testkit.ConsoleRequest(t, router, http.MethodGet,
		"/api/nodes/"+nodeID+"/ssl/certificates/"+cert.ID+"/file?name=fullchain.cer", "")
	if response.Code != http.StatusGatewayTimeout {
		t.Fatalf("timeout status=%d body=%s", response.Code, response.Body)
	}
	if !strings.Contains(response.Body.String(), "节点未响应") {
		t.Fatalf("timeout body = %q", response.Body)
	}
	if pending := countAgentSSLFileRequests(t, router, credential); pending != 0 {
		t.Fatalf("expired request not cleaned, pending = %d", pending)
	}
}

// awaitAgentSSLFileRequest 轮询 Agent 拉取接口，直到出现一条请求并返回。
func awaitAgentSSLFileRequest(t *testing.T, router http.Handler, credential string) types.AgentSSLFileRequest {
	t.Helper()
	var request types.AgentSSLFileRequest
	eventually(t, "ssl file request", func() bool {
		response := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/ssl/files", credential, "")
		if response.Code != http.StatusOK {
			t.Fatalf("list status=%d body=%s", response.Code, response.Body)
		}
		var body struct {
			Requests []types.AgentSSLFileRequest `json:"requests"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode list %s: %v", response.Body, err)
		}
		if len(body.Requests) == 0 {
			return false
		}
		request = body.Requests[0]
		return true
	})
	return request
}

func countAgentSSLFileRequests(t *testing.T, router http.Handler, credential string) int {
	t.Helper()
	response := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/ssl/files", credential, "")
	if response.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", response.Code, response.Body)
	}
	var body struct {
		Requests []types.AgentSSLFileRequest `json:"requests"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode list %s: %v", response.Body, err)
	}
	return len(body.Requests)
}

// TestSSLCertFileRequestWakesPendingClaim 回归：证书文件读取请求在领取长轮询挂起期间下发时，
// 长轮询应立即返回 task:null 且 wake:true（Agent 据此拉取文件请求并回报），
// 而不是挂起到超时，导致控制中心等待 20 秒后返回 504。
func TestSSLCertFileRequestWakesPendingClaim(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	nodeID, credential := enrollSSLAgent(t, s, router)
	certDir := "/home/agent/.acme.sh/wake.test_ecc"
	cert := seedSSLCert(t, s, types.SSLCertificate{
		NodeID: nodeID, Domain: "wake.test", Status: types.SSLCertActive, CertDir: certDir,
		Files: []types.SSLCertFile{{Name: "fullchain.cer", Path: certDir + "/fullchain.cer", Size: 10}},
	})

	claimDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		claimDone <- testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/tasks/next?wait=10", credential, "")
	}()
	registered := false
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		registered = s.Agents.PendingPolls(nodeID) == 1
		if registered {
			break
		}
	}
	if !registered {
		t.Fatal("claim long poll did not register a waiter")
	}

	viewDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		viewDone <- testkit.ConsoleRequest(t, router, http.MethodGet,
			"/api/nodes/"+nodeID+"/ssl/certificates/"+cert.ID+"/file?name=fullchain.cer", "")
	}()

	var claim *httptest.ResponseRecorder
	select {
	case claim = <-claimDone:
	case <-time.After(3 * time.Second):
		t.Fatal("file request did not wake the pending claim")
	}
	if claim.Code != http.StatusOK || !strings.Contains(claim.Body.String(), `"wake":true`) {
		t.Fatalf("woken claim status=%d body=%s", claim.Code, claim.Body)
	}

	request := awaitAgentSSLFileRequest(t, router, credential)
	report := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/files", credential,
		`{"results":[{"id":"`+request.ID+`","found":true,"content":"-----BEGIN CERTIFICATE-----"}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("report status=%d body=%s", report.Code, report.Body)
	}
	select {
	case view := <-viewDone:
		if view.Code != http.StatusOK || view.Body.String() != "-----BEGIN CERTIFICATE-----" {
			t.Fatalf("view status=%d body=%s", view.Code, view.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("view request did not return after agent report")
	}
}
