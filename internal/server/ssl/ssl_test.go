package ssl_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"host-hive/internal/server/internal/testkit"
	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	acmeops "host-hive/internal/system/acme"
	hostinfo "host-hive/internal/system/host"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// sslTestNode 返回 SSL 测试使用的本机节点记录。
func sslTestNode(acmeHome string, acmeInstalled, nginxRunning bool) types.Node {
	acme := types.AcmeStatus{}
	if acmeInstalled {
		acme = types.AcmeStatus{Installed: true, Version: "v3.1.1", Home: acmeHome,
			Email: "ops@example.test", CA: types.AcmeCALetsEncrypt, CAName: "Let's Encrypt", Cron: true}
	}
	return types.Node{
		ID: "local", Name: "local", Hostname: "ssl-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
		Capabilities: []string{"metrics"},
		Nginx: types.Nginx{Installed: true, Running: nginxRunning, Enabled: true,
			Version: "1.26.2", InstallMethods: []string{"package_manager"}},
		Acme: acme,
	}
}

func seedSSLNode(t *testing.T, s *testkit.Server, node types.Node) {
	t.Helper()
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
}

// saveTestSSLSetting 保存一份带账户邮箱的 ACME 设置。
func saveTestSSLSetting(t *testing.T, s *testkit.Server, nodeID string, mutate func(*types.SSLSetting)) {
	t.Helper()
	setting := types.SSLSetting{
		NodeID: nodeID, Email: "ops@example.test",
		DefaultCA: types.AcmeCALetsEncrypt, DefaultKeyType: types.SSLKeyTypeECC,
		DefaultValidation: types.SSLValidationHTTPAuto,
		AutoRenew:         true, RenewDays: 30,
	}
	if mutate != nil {
		mutate(&setting)
	}
	if err := s.Store.SaveSSLSetting(t.Context(), setting); err != nil {
		t.Fatal(err)
	}
}

// seedSSLCert 直接在存储层写入一条证书记录，字段留空时补默认值。
func seedSSLCert(t *testing.T, s *testkit.Server, cert types.SSLCertificate) types.SSLCertificate {
	t.Helper()
	if cert.ID == "" {
		cert.ID = rand.Text()
	}
	if cert.NodeID == "" {
		cert.NodeID = "local"
	}
	if cert.KeyType == "" {
		cert.KeyType = types.SSLKeyTypeECC
	}
	if cert.CA == "" {
		cert.CA = types.AcmeCALetsEncrypt
	}
	if cert.ValidationMode == "" {
		cert.ValidationMode = types.SSLValidationDNS
	}
	if cert.Status == "" {
		cert.Status = types.SSLCertActive
	}
	if cert.AltDomains == nil {
		cert.AltDomains = []string{}
	}
	if cert.Deployments == nil {
		cert.Deployments = []types.SSLDeployment{}
	}
	cert.CreatedAt = time.Now().UTC()
	cert.UpdatedAt = time.Now().UTC()
	if err := s.Store.CreateSSLCertificate(t.Context(), cert); err != nil {
		t.Fatalf("seed ssl certificate %s: %v", cert.Domain, err)
	}
	return cert
}

// seedSSLWebsite 直接在存储层写入一条网站记录（不触发配置应用）。
func seedSSLWebsite(t *testing.T, s *testkit.Server, nodeID, id, domain string, custom bool) types.Website {
	t.Helper()
	site := types.Website{
		ID: id, NodeID: nodeID, Domain: domain,
		TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:3000",
		Enabled: true, State: types.WebsiteStateApplied,
	}
	if custom {
		site.CustomConfig = "server { listen 80; server_name " + domain + "; }"
	}
	if err := s.Store.CreateWebsite(t.Context(), site); err != nil {
		t.Fatalf("seed website %s: %v", domain, err)
	}
	return site
}

// fakeSSLRunner 记录本机 SSL 任务的执行，可配置失败与阻塞（阻塞时响应 ctx 取消）。
type fakeSSLRunner struct {
	mu    sync.Mutex
	tasks []storage.AgentTask
	err   error
	block chan struct{}
}

func (f *fakeSSLRunner) run(ctx context.Context, task storage.AgentTask, _ func(string)) error {
	f.mu.Lock()
	f.tasks = append(f.tasks, task)
	block, runErr := f.block, f.err
	f.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return runErr
}

func (f *fakeSSLRunner) recorded() []storage.AgentTask {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.tasks)
}

// eventually 轮询断言异步写库的结果，超时后失败。
func eventually(t *testing.T, what string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s not satisfied in time", what)
}

// waitForSSLTask 等待任务到达终态并返回最终记录。
func waitForSSLTask(t *testing.T, s *testkit.Server, nodeID, taskID string) storage.AgentTask {
	t.Helper()
	var task storage.AgentTask
	eventually(t, "task "+taskID+" terminal", func() bool {
		got, err := s.Store.GetAgentTask(t.Context(), nodeID, taskID)
		if err != nil {
			t.Fatalf("get task %s: %v", taskID, err)
		}
		task = got
		return got.Status != "queued" && got.Status != "running"
	})
	return task
}

// waitTaskRunning 等待本机任务进入 running 状态（用于取消执行中任务的测试）。
func waitTaskRunning(t *testing.T, s *testkit.Server, nodeID, taskID string) {
	t.Helper()
	eventually(t, "task "+taskID+" running", func() bool {
		task, err := s.Store.GetAgentTask(t.Context(), nodeID, taskID)
		return err == nil && task.Status == "running"
	})
}

// findSSLTask 在任务列表中按类型与 Method 查找任务。
func findSSLTask(t *testing.T, s *testkit.Server, nodeID, taskType, method string) storage.AgentTask {
	t.Helper()
	tasks, err := s.Store.ListAgentTasks(t.Context(), nodeID)
	if err != nil {
		t.Fatal(err)
	}
	for _, task := range tasks {
		if task.Type == taskType && task.Method == method {
			return task
		}
	}
	t.Fatalf("task %s %s not found in %d tasks", taskType, method, len(tasks))
	return storage.AgentTask{}
}

// enrollSSLAgent 注册一个带 acme.sh 环境的 Agent 节点并上报心跳。
func enrollSSLAgent(t *testing.T, s *testkit.Server, router http.Handler) (string, string) {
	t.Helper()
	if err := s.Store.CreateEnrollment(t.Context(), "ssl-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/agent/enroll", strings.NewReader(
		`{"token":"ssl-enroll","node":{"name":"edge-ssl","hostname":"edge-ssl-1","os":"Linux","arch":"amd64","metrics":{"cpu_count":2,"load_average":[0,0,0]}}}`))
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, request)
	if response.Code != http.StatusCreated {
		t.Fatalf("enroll status=%d body=%s", response.Code, response.Body)
	}
	var enrolled struct {
		NodeID     string `json:"node_id"`
		Credential string `json:"credential"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &enrolled); err != nil {
		t.Fatal(err)
	}
	heartbeat := `{"id":"` + enrolled.NodeID + `","name":"edge-ssl","hostname":"edge-ssl-1","metrics":{"cpu_count":2,"load_average":[0,0,0]},` +
		`"nginx":{"installed":true,"running":true,"enabled":true,"version":"1.26.2","install_methods":["package_manager"]},` +
		`"acme":{"installed":true,"version":"v3.1.1","home":"/home/agent/.acme.sh","email":"ops@example.test","ca":"letsencrypt","cron":true}}`
	response = testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/heartbeat", enrolled.Credential, heartbeat)
	if response.Code != http.StatusOK {
		t.Fatalf("heartbeat status=%d body=%s", response.Code, response.Body)
	}
	return enrolled.NodeID, enrolled.Credential
}

// claimNextAgentTask 领取 Agent 的下一个任务。
func claimNextAgentTask(t *testing.T, router http.Handler, credential string) storage.AgentTask {
	t.Helper()
	response := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	if response.Code != http.StatusOK {
		t.Fatalf("claim status=%d body=%s", response.Code, response.Body)
	}
	var claimed struct {
		Task *storage.AgentTask `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("claim = %s err=%v", response.Body, err)
	}
	return *claimed.Task
}

func reportAgentTask(t *testing.T, router http.Handler, credential, taskID, status string) {
	t.Helper()
	response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/tasks/"+taskID, credential,
		`{"status":"`+status+`"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("report status=%d body=%s", response.Code, response.Body)
	}
}

func decodeSSLJSON(t *testing.T, response *httptest.ResponseRecorder, target any) {
	t.Helper()
	if err := json.Unmarshal(response.Body.Bytes(), target); err != nil {
		t.Fatalf("decode response %s: %v", response.Body, err)
	}
}

// writeSSLCertFiles 在证书目录写入自签证书文件，模拟 acme.sh 签发成功后的产物。
func writeSSLCertFiles(t *testing.T, dir, domain string, days int) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		Subject:      pkix.Name{CommonName: domain, Organization: []string{"Host Hive Test"}},
		DNSNames:     []string{domain},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Duration(days) * 24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(filepath.Join(dir, "fullchain.cer"), certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.cer"), certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, types.AcmeKeyFileName(domain)), keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
}

// sslArgValue 返回 acme.sh 参数列表中某个选项的值。
func sslArgValue(args []string, flag string) string {
	for index, arg := range args {
		if arg == flag && index+1 < len(args) {
			return args[index+1]
		}
	}
	return ""
}

func TestSSLOverviewAndDetail(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	home := t.TempDir()
	seedSSLNode(t, s, sslTestNode(home, true, true))

	now := time.Now().UTC()
	future := now.Add(40 * 24 * time.Hour)
	soon := now.Add(10 * 24 * time.Hour)
	past := now.Add(-24 * time.Hour)
	seedSSLCert(t, s, types.SSLCertificate{Domain: "valid.test", Status: types.SSLCertActive, NotAfter: &future})
	seedSSLCert(t, s, types.SSLCertificate{Domain: "expiring.test", Status: types.SSLCertActive, NotAfter: &soon})
	seedSSLCert(t, s, types.SSLCertificate{Domain: "expired.test", Status: types.SSLCertActive, NotAfter: &past})
	issuing := seedSSLCert(t, s, types.SSLCertificate{Domain: "issuing.test", Status: types.SSLCertIssuing})

	response := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl", "")
	if response.Code != http.StatusOK {
		t.Fatalf("overview status=%d body=%s", response.Code, response.Body)
	}
	var overview types.SSLOverview
	decodeSSLJSON(t, response, &overview)
	if !overview.Acme.Installed || overview.Acme.Home != home || overview.Acme.CA != types.AcmeCALetsEncrypt {
		t.Fatalf("overview acme = %#v", overview.Acme)
	}
	if len(overview.Certificates) != 4 {
		t.Fatalf("certificates = %#v", overview.Certificates)
	}
	stats := overview.Stats
	if stats.Total != 4 || stats.Valid != 1 || stats.Expiring != 1 || stats.Expired != 1 || stats.Issuing != 1 {
		t.Fatalf("stats = %#v", stats)
	}
	for _, cert := range overview.Certificates {
		if cert.Domain == "valid.test" && (cert.ExpiresInDays < 39 || cert.ExpiresInDays > 40) {
			t.Fatalf("valid cert expires_in_days = %d", cert.ExpiresInDays)
		}
	}

	detail := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl/certificates/"+issuing.ID, "")
	if detail.Code != http.StatusOK {
		t.Fatalf("detail status=%d body=%s", detail.Code, detail.Body)
	}
	var cert types.SSLCertificate
	decodeSSLJSON(t, detail, &cert)
	if cert.ID != issuing.ID || cert.Domain != "issuing.test" || cert.Status != types.SSLCertIssuing {
		t.Fatalf("detail cert = %#v", cert)
	}
	if missing := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl/certificates/cert_missing", ""); missing.Code != http.StatusNotFound {
		t.Fatalf("missing cert status=%d body=%s", missing.Code, missing.Body)
	}
	if missing := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/node_missing/ssl", ""); missing.Code != http.StatusNotFound {
		t.Fatalf("missing node status=%d body=%s", missing.Code, missing.Body)
	}
}

func TestIssueSSLCertificateValidationMatrix(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	runner := &fakeSSLRunner{}
	s.SSL.TaskRunner = runner.run
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", false, true))

	issue := func(body string) *httptest.ResponseRecorder {
		return testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/certificates", body)
	}
	expect := func(name, body string, want int, contains string) {
		t.Helper()
		response := issue(body)
		if response.Code != want || (contains != "" && !strings.Contains(response.Body.String(), contains)) {
			t.Fatalf("%s: status=%d body=%s, want %d containing %q", name, response.Code, response.Body, want, contains)
		}
	}

	// acme.sh 未安装时拒绝签发。
	expect("acme missing", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual"}`,
		http.StatusConflict, "acme.sh")

	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", true, false))
	// 未配置账户邮箱时提示先填写 ACME 设置。
	expect("no email", `{"domain":"example.test"}`, http.StatusBadRequest, "ACME ")
	saveTestSSLSetting(t, s, "local", nil)

	expect("empty domain", `{"domain":"","validation_mode":"dns"}`, http.StatusBadRequest, "域名无效")
	expect("bad domain", `{"domain":"localhost","validation_mode":"dns"}`, http.StatusBadRequest, "域名无效")
	expect("wildcard http", `{"domain":"*.example.test","validation_mode":"http-auto"}`, http.StatusBadRequest, "泛域名")
	expect("bad alt", `{"domain":"example.test","alt_domains":["bad domain!"],"validation_mode":"dns"}`, http.StatusBadRequest, "附加域名")
	expect("bad keytype", `{"domain":"example.test","key_type":"dsa","validation_mode":"dns"}`, http.StatusBadRequest, "密钥类型")
	expect("bad ca", `{"domain":"example.test","ca":"digicert","validation_mode":"dns"}`, http.StatusBadRequest, "证书机构")
	expect("zerossl no eab", `{"domain":"example.test","ca":"zerossl","validation_mode":"dns"}`, http.StatusBadRequest, "ZeroSSL")
	expect("bad mode", `{"domain":"example.test","validation_mode":"magic"}`, http.StatusBadRequest, "验证方式")
	expect("dns no provider", `{"domain":"example.test","validation_mode":"dns"}`, http.StatusBadRequest, "DNS 服务商")
	expect("dns unknown provider", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_x"}`, http.StatusBadRequest, "DNS 服务商")
	expect("dns bad mode", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"semi"}`, http.StatusBadRequest, "TXT")
	expect("dns auto no credential", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali"}`, http.StatusBadRequest, "API ")
	expect("dns auto missing credential", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali","credential_id":"cred_missing"}`, http.StatusNotFound, "凭据")
	expect("dns values incomplete", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali","credential_values":{"Ali_Key":"AK"}}`, http.StatusBadRequest, "缺少凭据字段")
	expect("webroot relative", `{"domain":"example.test","validation_mode":"webroot","webroot":"www"}`, http.StatusBadRequest, "Webroot")

	seedSSLWebsite(t, s, "local", "site_example", "example.test", false)
	seedSSLWebsite(t, s, "local", "site_other", "other.test", false)
	seedSSLWebsite(t, s, "local", "site_custom", "custom.test", true)

	expect("http-auto no website", `{"domain":"example.test","validation_mode":"http-auto"}`, http.StatusNotFound, "HTTP 自动验证")
	expect("http-auto mismatch", `{"domain":"example.test","validation_mode":"http-auto","website_id":"site_other"}`, http.StatusBadRequest, "域名与证书主域名不一致")
	expect("http-auto custom", `{"domain":"custom.test","validation_mode":"http-auto","website_id":"site_custom"}`, http.StatusBadRequest, "自定义配置")
	expect("http-auto nginx down", `{"domain":"example.test","validation_mode":"http-auto","website_id":"site_example"}`, http.StatusUnprocessableEntity, "Nginx")
	expect("webroot nginx down", `{"domain":"example.test","validation_mode":"webroot","webroot":"/var/www/html"}`, http.StatusUnprocessableEntity, "Nginx")
	expect("deploy mismatch", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual","deploy_website_ids":["site_other"]}`, http.StatusBadRequest, "覆盖范围")
	expect("deploy custom", `{"domain":"custom.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual","deploy_website_ids":["site_custom"]}`, http.StatusBadRequest, "自定义配置")
	expect("deploy missing", `{"domain":"example.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual","deploy_website_ids":["site_missing"]}`, http.StatusNotFound, "不存在")

	// Nginx 运行后 http-auto 签发受理。
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", true, true))
	response := issue(`{"domain":"example.test","validation_mode":"http-auto","website_id":"site_example","deploy_website_ids":["site_example"],"renew_days":21}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("valid issue status=%d body=%s", response.Code, response.Body)
	}
	var issued sslIssueResponse
	decodeSSLJSON(t, response, &issued)
	if issued.Certificate.Status != types.SSLCertIssuing || issued.Certificate.Domain != "example.test" ||
		issued.Certificate.RenewDays != 21 || issued.TaskID == "" ||
		!slices.Equal(issued.Certificate.DeployWebsiteIDs, []string{"site_example"}) {
		t.Fatalf("issued certificate = %#v", issued.Certificate)
	}
	task := waitForSSLTask(t, s, "local", issued.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskSSLIssue ||
		task.Method != types.SSLTaskMethod(types.SSLOpIssue, "example.test") {
		t.Fatalf("issue task = %#v", task)
	}
	var payload types.SSLIssuePayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		t.Fatalf("decode payload %q: %v", task.Payload, err)
	}
	if payload.CertificateID != issued.Certificate.ID || payload.WebsiteID != "site_example" ||
		payload.Webroot != acmeops.ResolveChallengeWebroot("") || payload.Email != "ops@example.test" ||
		len(payload.Websites) != 3 {
		t.Fatalf("payload = %#v", payload)
	}
	if recorded := runner.recorded(); len(recorded) != 1 || recorded[0].ID != issued.TaskID {
		t.Fatalf("runner tasks = %#v", recorded)
	}

	// 同域名重复签发返回 409。
	expect("duplicate", `{"domain":"example.test","validation_mode":"http-auto","website_id":"site_example"}`,
		http.StatusConflict, "同名证书记录")
}

func TestIssueDNSFlowWithAgent(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	nodeID, credential := enrollSSLAgent(t, s, router)
	saveTestSSLSetting(t, s, nodeID, nil)

	// 心跳上报的 acme.sh 环境已持久化。
	overview := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/ssl", "")
	var overviewBody types.SSLOverview
	decodeSSLJSON(t, overview, &overviewBody)
	if !overviewBody.Acme.Installed || overviewBody.Acme.Home != "/home/agent/.acme.sh" {
		t.Fatalf("agent acme = %#v", overviewBody.Acme)
	}

	// DNS 自动验证：签发时直接提供凭据值，转换为加密保存的凭据记录。
	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/ssl/certificates",
		`{"domain":"dns.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"auto","credential_values":{"Ali_Key":"AK123456789","Ali_Secret":"SEC987654321"}}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("agent issue status=%d body=%s", response.Code, response.Body)
	}
	var issued sslIssueResponse
	decodeSSLJSON(t, response, &issued)
	certID := issued.Certificate.ID
	credentialID := issued.Certificate.DNSCredentialID
	if credentialID == "" {
		t.Fatalf("issued certificate = %#v, want ephemeral credential", issued.Certificate)
	}
	if strings.Contains(response.Body.String(), "SEC987654321") {
		t.Fatalf("issue response leaks credential plaintext: %s", response.Body)
	}

	credentials, err := s.Store.ListSSLDNSCredentials(t.Context(), nodeID)
	if err != nil || len(credentials) != 1 {
		t.Fatalf("credentials = %#v err=%v", credentials, err)
	}
	if credentials[0].ID != credentialID || credentials[0].Name != "签发 dns.test" || credentials[0].ProviderID != "dns_ali" {
		t.Fatalf("credential = %#v", credentials[0])
	}
	encoded, _ := json.Marshal(credentials)
	if strings.Contains(string(encoded), "AK123456789") || strings.Contains(string(encoded), "SEC987654321") {
		t.Fatalf("credential list leaks plaintext: %s", encoded)
	}

	// 数据库任务载荷只保存凭据 ID，不含明文。
	task, err := s.Store.GetAgentTask(t.Context(), nodeID, issued.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Type != types.AgentTaskSSLIssue || task.Method != "issue:dns.test" {
		t.Fatalf("task = %#v", task)
	}
	var dbPayload types.SSLIssuePayload
	if err := json.Unmarshal([]byte(task.Payload), &dbPayload); err != nil {
		t.Fatal(err)
	}
	if dbPayload.CredentialID != credentialID || len(dbPayload.DNSEnv) != 0 {
		t.Fatalf("db payload = %#v", dbPayload)
	}
	if strings.Contains(task.Payload, "AK123456789") {
		t.Fatalf("db payload leaks plaintext: %s", task.Payload)
	}

	// 领取时注入明文凭据，数据库不受影响。
	claimed := claimNextAgentTask(t, router, credential)
	if claimed.ID != issued.TaskID || claimed.Type != types.AgentTaskSSLIssue {
		t.Fatalf("claimed task = %#v", claimed)
	}
	var claimedPayload types.SSLIssuePayload
	if err := json.Unmarshal([]byte(claimed.Payload), &claimedPayload); err != nil {
		t.Fatal(err)
	}
	if claimedPayload.DNSEnv["Ali_Key"] != "AK123456789" || claimedPayload.DNSEnv["Ali_Secret"] != "SEC987654321" ||
		claimedPayload.CredentialID != credentialID {
		t.Fatalf("claimed payload = %#v", claimedPayload)
	}
	if task, err = s.Store.GetAgentTask(t.Context(), nodeID, issued.TaskID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(task.Payload, "AK123456789") || strings.Contains(task.Payload, "dns_env") {
		t.Fatalf("db payload modified by claim: %s", task.Payload)
	}

	// Agent 已领取执行的任务不能取消。
	cancel := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/ssl/certificates/"+certID+"/cancel", "")
	if cancel.Code != http.StatusConflict {
		t.Fatalf("cancel running status=%d body=%s", cancel.Code, cancel.Body)
	}
	reportAgentTask(t, router, credential, claimed.ID, "succeeded")

	// Agent 拉取待解析证书并上报结果：issuing → active。
	list := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/ssl/certificates", credential, "")
	if list.Code != http.StatusOK {
		t.Fatalf("agent cert list status=%d body=%s", list.Code, list.Body)
	}
	var refs struct {
		Certificates []types.AgentSSLCertRef `json:"certificates"`
	}
	decodeSSLJSON(t, list, &refs)
	if len(refs.Certificates) != 1 || refs.Certificates[0].ID != certID ||
		refs.Certificates[0].Domain != "dns.test" || !refs.Certificates[0].ECC {
		t.Fatalf("cert refs = %#v", refs.Certificates)
	}
	notAfter := time.Now().Add(90 * 24 * time.Hour).UTC().Format(time.RFC3339)
	report := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/certificates", credential,
		`{"results":[{"id":"`+certID+`","found":true,"not_after":"`+notAfter+`","serial":"0A1B2C","issuer":"Let's Encrypt","key_type":"ecc","cert_dir":"/home/agent/.acme.sh/dns.test_ecc"}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("agent cert report status=%d body=%s", report.Code, report.Body)
	}
	detail := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/ssl/certificates/"+certID, "")
	var active types.SSLCertificate
	decodeSSLJSON(t, detail, &active)
	if active.Status != types.SSLCertActive || active.NotAfter == nil || active.Serial != "0A1B2C" ||
		active.ExpiresInDays < 88 || active.ExpiresInDays > 90 {
		t.Fatalf("cert after report = %#v", active)
	}

	// 上报数量超限与非法请求体 → 400。
	tooMany := `{"results":[` + strings.Repeat(`{"id":"cert_x","found":false},`, 500) + `{"id":"cert_y","found":false}]}`
	if response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/certificates", credential, tooMany); response.Code != http.StatusBadRequest {
		t.Fatalf("too many results status=%d body=%s", response.Code, response.Body)
	}
	if response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/certificates", credential, `{"results":"bad"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("bad report status=%d body=%s", response.Code, response.Body)
	}

	// DNS 手动验证两阶段：第一阶段领取执行后上报 TXT 记录。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/ssl/certificates",
		`{"domain":"dns2.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("manual issue status=%d body=%s", response.Code, response.Body)
	}
	var manual sslIssueResponse
	decodeSSLJSON(t, response, &manual)
	claimed = claimNextAgentTask(t, router, credential)
	if err := json.Unmarshal([]byte(claimed.Payload), &claimedPayload); err != nil {
		t.Fatal(err)
	}
	if claimedPayload.DNSMode != types.SSLDNSModeManual || claimedPayload.ManualContinue {
		t.Fatalf("manual payload = %#v", claimedPayload)
	}
	reportAgentTask(t, router, credential, claimed.ID, "succeeded")
	report = testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/certificates", credential,
		`{"results":[{"id":"`+manual.Certificate.ID+`","challenge_records":[{"domain":"_acme-challenge.dns2.test","value":"txt-value-1"}]}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("challenge report status=%d body=%s", report.Code, report.Body)
	}
	detail = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/ssl/certificates/"+manual.Certificate.ID, "")
	var phase1 types.SSLCertificate
	decodeSSLJSON(t, detail, &phase1)
	if phase1.Status != types.SSLCertIssuing || len(phase1.ChallengeRecords) != 1 ||
		phase1.ChallengeRecords[0].Domain != "_acme-challenge.dns2.test" || phase1.ChallengeRecords[0].Value != "txt-value-1" {
		t.Fatalf("phase1 cert = %#v", phase1)
	}

	// 第二阶段：继续签发，任务载荷带 manual_continue。
	cont := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/ssl/certificates/"+manual.Certificate.ID+"/continue", "")
	if cont.Code != http.StatusAccepted {
		t.Fatalf("continue status=%d body=%s", cont.Code, cont.Body)
	}
	var continued sslTaskResponse
	decodeSSLJSON(t, cont, &continued)
	task, err = s.Store.GetAgentTask(t.Context(), nodeID, continued.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Method != types.SSLTaskMethod(types.SSLOpIssue, "dns2.test") || !strings.Contains(task.Payload, `"manual_continue":true`) {
		t.Fatalf("continue task = %#v payload=%s", task, task.Payload)
	}
	claimed = claimNextAgentTask(t, router, credential)
	if err := json.Unmarshal([]byte(claimed.Payload), &claimedPayload); err != nil {
		t.Fatal(err)
	}
	if !claimedPayload.ManualContinue {
		t.Fatalf("claimed continue payload = %#v", claimedPayload)
	}
	reportAgentTask(t, router, credential, claimed.ID, "succeeded")
	report = testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/ssl/certificates", credential,
		`{"results":[{"id":"`+manual.Certificate.ID+`","found":true,"not_after":"`+notAfter+`","serial":"0D4E5F"}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("phase2 report status=%d body=%s", report.Code, report.Body)
	}
	detail = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/ssl/certificates/"+manual.Certificate.ID, "")
	var phase2 types.SSLCertificate
	decodeSSLJSON(t, detail, &phase2)
	if phase2.Status != types.SSLCertActive || len(phase2.ChallengeRecords) != 0 {
		t.Fatalf("phase2 cert = %#v", phase2)
	}

	// 排队中的任务可以取消：任务与证书都转为失败（已取消）。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/ssl/certificates",
		`{"domain":"dns3.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("queued issue status=%d body=%s", response.Code, response.Body)
	}
	var queued sslIssueResponse
	decodeSSLJSON(t, response, &queued)
	cancel = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/ssl/certificates/"+queued.Certificate.ID+"/cancel", "")
	if cancel.Code != http.StatusOK {
		t.Fatalf("cancel queued status=%d body=%s", cancel.Code, cancel.Body)
	}
	task, err = s.Store.GetAgentTask(t.Context(), nodeID, queued.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != "failed" || task.Error != "已取消" {
		t.Fatalf("cancelled task = %#v", task)
	}
	detail = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/ssl/certificates/"+queued.Certificate.ID, "")
	var cancelled types.SSLCertificate
	decodeSSLJSON(t, detail, &cancelled)
	if cancelled.Status != types.SSLCertFailed || cancelled.Error != "已取消" {
		t.Fatalf("cancelled cert = %#v", cancelled)
	}
}

func TestSSLSettingsAPI(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	runner := &fakeSSLRunner{}
	s.SSL.TaskRunner = runner.run
	node := sslTestNode("/root/.acme.sh", true, true)
	seedSSLNode(t, s, node)
	s.Nodes.Collect = func() (hostinfo.Node, error) { return node, nil }

	settings := func(method, body string) *httptest.ResponseRecorder {
		return testkit.ConsoleRequest(t, router, method, "/api/nodes/local/ssl/settings", body)
	}

	// 未保存过时返回默认值。
	response := settings(http.MethodGet, "")
	if response.Code != http.StatusOK {
		t.Fatalf("get settings status=%d body=%s", response.Code, response.Body)
	}
	var setting types.SSLSetting
	decodeSSLJSON(t, response, &setting)
	if setting.DefaultCA != types.AcmeCALetsEncrypt || setting.DefaultKeyType != types.SSLKeyTypeECC ||
		setting.DefaultValidation != types.SSLValidationHTTPAuto || setting.RenewDays != 30 ||
		!setting.AutoRenew || setting.HasEAB {
		t.Fatalf("default setting = %#v", setting)
	}

	cases := []struct {
		name, body string
		want       int
		contains   string
	}{
		{"bad email", `{"email":"not-an-email"}`, http.StatusBadRequest, "账户邮箱无效"},
		{"bad ca", `{"email":"ops@example.test","default_ca":"digicert"}`, http.StatusBadRequest, "证书机构"},
		{"bad keytype", `{"email":"ops@example.test","default_key_type":"dsa"}`, http.StatusBadRequest, "密钥类型"},
		{"bad validation", `{"email":"ops@example.test","default_validation":"magic"}`, http.StatusBadRequest, "默认验证方式"},
		{"renew days too big", `{"email":"ops@example.test","renew_days":90}`, http.StatusBadRequest, "续期阈值"},
		{"missing credential", `{"email":"ops@example.test","dns_credential_id":"cred_missing"}`, http.StatusNotFound, "凭据"},
		{"zerossl no eab", `{"email":"ops@example.test","default_ca":"zerossl"}`, http.StatusBadRequest, "ZeroSSL"},
	}
	for _, testCase := range cases {
		response := settings(http.MethodPut, testCase.body)
		if response.Code != testCase.want || !strings.Contains(response.Body.String(), testCase.contains) {
			t.Fatalf("%s: status=%d body=%s, want %d containing %q", testCase.name, response.Code, response.Body, testCase.want, testCase.contains)
		}
	}

	// ZeroSSL + EAB 保存成功：acme.sh 已安装时下发 acme.settings 任务。
	response = settings(http.MethodPut, `{"email":"ops@example.test","default_ca":"zerossl","default_key_type":"rsa","eab_kid":"kid-1","eab_hmac":"hmac-secret-value","renew_days":20}`)
	if response.Code != http.StatusOK {
		t.Fatalf("put settings status=%d body=%s", response.Code, response.Body)
	}
	var saved sslSettingsResponse
	decodeSSLJSON(t, response, &saved)
	if !saved.Setting.HasEAB || saved.Setting.EABHmac != "" || saved.Setting.DefaultCA != types.AcmeCAZeroSSL ||
		saved.Setting.DefaultKeyType != types.SSLKeyTypeRSA || saved.Setting.RenewDays != 20 || saved.TaskID == "" {
		t.Fatalf("saved setting = %#v task=%q", saved.Setting, saved.TaskID)
	}
	if strings.Contains(response.Body.String(), "hmac-secret-value") {
		t.Fatalf("settings response leaks EAB HMAC: %s", response.Body)
	}
	task := waitForSSLTask(t, s, "local", saved.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskAcmeSettings ||
		task.Method != types.SSLTaskMethod(types.SSLOpSettings, "") {
		t.Fatalf("settings task = %#v", task)
	}
	var payload types.AcmeSettingsPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Email != "ops@example.test" || payload.CA != types.AcmeCAZeroSSL || payload.EABHmac != "" {
		t.Fatalf("settings payload = %#v", payload)
	}

	// 再次读取：has_eab 为 true，明文不回传。
	response = settings(http.MethodGet, "")
	if !strings.Contains(response.Body.String(), `"has_eab":true`) || strings.Contains(response.Body.String(), "hmac-secret-value") {
		t.Fatalf("get after save body=%s", response.Body)
	}
}

func TestAcmeTaskEndpoints(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	runner := &fakeSSLRunner{}
	s.SSL.TaskRunner = runner.run
	node := sslTestNode("/root/.acme.sh", false, true)
	seedSSLNode(t, s, node)
	s.Nodes.Collect = func() (hostinfo.Node, error) { return node, nil }

	acme := func(path, body string) *httptest.ResponseRecorder {
		return testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/acme/"+path, body)
	}
	expect := func(name, path, body string, want int, contains string) {
		t.Helper()
		response := acme(path, body)
		if response.Code != want || (contains != "" && !strings.Contains(response.Body.String(), contains)) {
			t.Fatalf("%s: status=%d body=%s, want %d containing %q", name, response.Code, response.Body, want, contains)
		}
	}

	expect("offline install", "install", `{"install_path":"offline","email":"ops@example.test"}`, http.StatusBadRequest, "离线")
	expect("bad email", "install", `{"email":"bad"}`, http.StatusBadRequest, "账户邮箱无效")
	expect("bad ca", "install", `{"email":"ops@example.test","ca":"digicert"}`, http.StatusBadRequest, "证书机构")
	expect("zerossl no eab", "install", `{"email":"ops@example.test","ca":"zerossl"}`, http.StatusBadRequest, "ZeroSSL")
	expect("upgrade not installed", "upgrade", "", http.StatusConflict, "acme.sh")
	expect("renew-check not installed", "renew-check", "", http.StatusConflict, "acme.sh")

	response := acme("install", `{"email":"ops@example.test","ca":"letsencrypt"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("install status=%d body=%s", response.Code, response.Body)
	}
	var accepted sslTaskResponse
	decodeSSLJSON(t, response, &accepted)
	task := waitForSSLTask(t, s, "local", accepted.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskAcmeInstall ||
		task.Method != types.SSLTaskMethod(types.SSLOpInstall, "") {
		t.Fatalf("install task = %#v", task)
	}
	var install types.AcmeInstallPayload
	if err := json.Unmarshal([]byte(task.Payload), &install); err != nil {
		t.Fatal(err)
	}
	if install.InstallPath != types.AcmeInstallOnline || install.Email != "ops@example.test" || install.CA != types.AcmeCALetsEncrypt {
		t.Fatalf("install payload = %#v", install)
	}

	// 安装请求直接携带 EAB：立即保存到设置，任务载荷不含明文。
	response = acme("install", `{"email":"ops@example.test","ca":"zerossl","eab_kid":"kid-9","eab_hmac":"hmac-secret-9"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("zerossl install status=%d body=%s", response.Code, response.Body)
	}
	var zerossl sslTaskResponse
	decodeSSLJSON(t, response, &zerossl)
	setting, err := s.Store.GetSSLSetting(t.Context(), "local")
	if err != nil {
		t.Fatal(err)
	}
	if setting.EABKid != "kid-9" || setting.EABHmac != "hmac-secret-9" || setting.DefaultCA != types.AcmeCAZeroSSL {
		t.Fatalf("setting after install = %#v", setting)
	}
	task = waitForSSLTask(t, s, "local", zerossl.TaskID)
	if strings.Contains(task.Payload, "hmac-secret-9") {
		t.Fatalf("install payload leaks EAB: %s", task.Payload)
	}

	// 节点已安装 acme.sh 后：重复安装 409，升级与续期检查受理。
	installed := sslTestNode("/root/.acme.sh", true, true)
	seedSSLNode(t, s, installed)
	s.Nodes.Collect = func() (hostinfo.Node, error) { return installed, nil }
	expect("install twice", "install", `{"email":"ops@example.test"}`, http.StatusConflict, "已安装")

	response = acme("upgrade", "")
	if response.Code != http.StatusAccepted {
		t.Fatalf("upgrade status=%d body=%s", response.Code, response.Body)
	}
	var upgraded sslTaskResponse
	decodeSSLJSON(t, response, &upgraded)
	task = waitForSSLTask(t, s, "local", upgraded.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskAcmeUpgrade ||
		task.Method != types.SSLTaskMethod(types.SSLOpUpgrade, "") {
		t.Fatalf("upgrade task = %#v", task)
	}

	response = acme("renew-check", "")
	if response.Code != http.StatusAccepted {
		t.Fatalf("renew-check status=%d body=%s", response.Code, response.Body)
	}
	var renewCheck sslTaskResponse
	decodeSSLJSON(t, response, &renewCheck)
	task = waitForSSLTask(t, s, "local", renewCheck.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskAcmeRenewCheck ||
		task.Method != types.SSLTaskMethod(types.SSLOpRenewChk, "") {
		t.Fatalf("renew-check task = %#v", task)
	}
}

func TestSSLCertActionsLocal(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	runner := &fakeSSLRunner{}
	s.SSL.TaskRunner = runner.run
	node := sslTestNode("/root/.acme.sh", true, true)
	seedSSLNode(t, s, node)
	s.Nodes.Collect = func() (hostinfo.Node, error) { return node, nil }
	saveTestSSLSetting(t, s, "local", nil)

	action := func(certID, name string) *httptest.ResponseRecorder {
		return testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/certificates/"+certID+"/"+name, "")
	}
	acceptAction := func(t *testing.T, response *httptest.ResponseRecorder) sslTaskResponse {
		t.Helper()
		if response.Code != http.StatusAccepted {
			t.Fatalf("action status=%d body=%s", response.Code, response.Body)
		}
		var accepted sslTaskResponse
		decodeSSLJSON(t, response, &accepted)
		if accepted.TaskID == "" {
			t.Fatalf("accepted = %#v, want task_id", accepted)
		}
		return accepted
	}
	getCert := func(certID string) types.SSLCertificate {
		t.Helper()
		response := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl/certificates/"+certID, "")
		if response.Code != http.StatusOK {
			t.Fatalf("get cert %s status=%d body=%s", certID, response.Code, response.Body)
		}
		var cert types.SSLCertificate
		decodeSSLJSON(t, response, &cert)
		return cert
	}

	// renew：active 证书 → ssl.renew（--renew --force）。
	active := seedSSLCert(t, s, types.SSLCertificate{Domain: "actions.test", Status: types.SSLCertActive,
		ValidationMode: types.SSLValidationHTTPAuto})
	accepted := acceptAction(t, action(active.ID, "renew"))
	task := waitForSSLTask(t, s, "local", accepted.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskSSLRenew ||
		task.Method != types.SSLTaskMethod(types.SSLOpRenew, "actions.test") {
		t.Fatalf("renew task = %#v", task)
	}
	var renewPayload types.SSLActionPayload
	if err := json.Unmarshal([]byte(task.Payload), &renewPayload); err != nil {
		t.Fatal(err)
	}
	if !renewPayload.Force || !renewPayload.ECC || renewPayload.CertificateID != active.ID {
		t.Fatalf("renew payload = %#v", renewPayload)
	}
	if cert := getCert(active.ID); cert.Status != types.SSLCertActive || cert.Error != "" {
		t.Fatalf("cert after renew = %#v", cert)
	}

	// revoke：active → revoked（CompleteSSLTask 回写），吊销后不能续期。
	revoked := seedSSLCert(t, s, types.SSLCertificate{Domain: "revoke.test", Status: types.SSLCertActive})
	accepted = acceptAction(t, action(revoked.ID, "revoke"))
	task = waitForSSLTask(t, s, "local", accepted.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskSSLRevoke ||
		task.Method != types.SSLTaskMethod(types.SSLOpRevoke, "revoke.test") {
		t.Fatalf("revoke task = %#v", task)
	}
	eventually(t, "cert revoked", func() bool {
		return getCert(revoked.ID).Status == types.SSLCertRevoked
	})
	if response := action(revoked.ID, "renew"); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "已吊销") {
		t.Fatalf("renew revoked status=%d body=%s", response.Code, response.Body)
	}
	if response := action(revoked.ID, "revoke"); response.Code != http.StatusConflict {
		t.Fatalf("revoke twice status=%d body=%s", response.Code, response.Body)
	}

	// reissue：failed 证书复用签发参数，回到 issuing。
	failed := seedSSLCert(t, s, types.SSLCertificate{Domain: "failed.test", Status: types.SSLCertFailed,
		ValidationMode: types.SSLValidationDNS, DNSProvider: "dns_ali", DNSMode: types.SSLDNSModeAuto,
		Error: "签发失败"})
	accepted = acceptAction(t, action(failed.ID, "reissue"))
	task = waitForSSLTask(t, s, "local", accepted.TaskID)
	if task.Type != types.AgentTaskSSLIssue || task.Method != types.SSLTaskMethod(types.SSLOpReissue, "failed.test") {
		t.Fatalf("reissue task = %#v", task)
	}
	var reissuePayload types.SSLIssuePayload
	if err := json.Unmarshal([]byte(task.Payload), &reissuePayload); err != nil {
		t.Fatal(err)
	}
	if reissuePayload.Domain != "failed.test" || reissuePayload.ValidationMode != types.SSLValidationDNS ||
		reissuePayload.DNSProvider != "dns_ali" || reissuePayload.CertificateID != failed.ID {
		t.Fatalf("reissue payload = %#v", reissuePayload)
	}
	eventually(t, "cert issuing", func() bool {
		return getCert(failed.ID).Status == types.SSLCertIssuing
	})

	// continue 只适用于手动 DNS 验证的签发中证书。
	if response := action(failed.ID, "continue"); response.Code != http.StatusConflict ||
		!strings.Contains(response.Body.String(), "手动 DNS") {
		t.Fatalf("continue status=%d body=%s", response.Code, response.Body)
	}
	// 签发中的证书不能直接删除。
	response := testkit.ConsoleRequest(t, router, http.MethodDelete, "/api/nodes/local/ssl/certificates/"+failed.ID, "")
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "取消") {
		t.Fatalf("delete issuing status=%d body=%s", response.Code, response.Body)
	}

	// 取消本机执行中的任务：runner 阻塞时 cancel 中断执行，任务与证书转为失败。
	blocking := &fakeSSLRunner{block: make(chan struct{})}
	t.Cleanup(func() { close(blocking.block) })
	s.SSL.TaskRunner = blocking.run
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/certificates",
		`{"domain":"cancel.test","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"manual"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("issue cancel.test status=%d body=%s", response.Code, response.Body)
	}
	var cancelling sslIssueResponse
	decodeSSLJSON(t, response, &cancelling)
	waitTaskRunning(t, s, "local", cancelling.TaskID)
	response = action(cancelling.Certificate.ID, "cancel")
	if response.Code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", response.Code, response.Body)
	}
	task = waitForSSLTask(t, s, "local", cancelling.TaskID)
	if task.Status != "failed" || task.Error != "已取消" {
		t.Fatalf("cancelled task = %#v", task)
	}
	eventually(t, "cancelled cert failed", func() bool {
		return getCert(cancelling.Certificate.ID).Status == types.SSLCertFailed
	})
	s.SSL.TaskRunner = runner.run

	// 删除：记录立即消失，排队 ssl.delete 清理任务。
	plain := seedSSLCert(t, s, types.SSLCertificate{Domain: "plain.test", Status: types.SSLCertActive})
	response = testkit.ConsoleRequest(t, router, http.MethodDelete, "/api/nodes/local/ssl/certificates/"+plain.ID, "")
	if response.Code != http.StatusAccepted {
		t.Fatalf("delete status=%d body=%s", response.Code, response.Body)
	}
	var deleted sslTaskResponse
	decodeSSLJSON(t, response, &deleted)
	task = waitForSSLTask(t, s, "local", deleted.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskSSLDelete ||
		task.Method != types.SSLTaskMethod(types.SSLOpDelete, "plain.test") {
		t.Fatalf("delete task = %#v", task)
	}
	if missing := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl/certificates/"+plain.ID, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("deleted cert status=%d body=%s", missing.Code, missing.Body)
	}

	// renew 失败的证书保持状态并记录错误，供页面提示。
	failing := &fakeSSLRunner{err: fmt.Errorf("acme.sh 续期失败")}
	s.SSL.TaskRunner = failing.run
	renewFail := seedSSLCert(t, s, types.SSLCertificate{Domain: "renewfail.test", Status: types.SSLCertActive})
	accepted = acceptAction(t, action(renewFail.ID, "renew"))
	task = waitForSSLTask(t, s, "local", accepted.TaskID)
	if task.Status != "failed" {
		t.Fatalf("failing renew task = %#v", task)
	}
	eventually(t, "renew failure recorded", func() bool {
		cert := getCert(renewFail.ID)
		return cert.Status == types.SSLCertActive && strings.Contains(cert.Error, "续期失败")
	})
}

func TestSSLPreflight(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", true, true))
	seedSSLWebsite(t, s, "local", "site_pre", "pre.test", false)
	disabled := seedSSLWebsite(t, s, "local", "site_off", "pre-off.test", false)
	disabled.Enabled = false
	disabled.State = types.WebsiteStateDisabled
	if err := s.Store.UpdateWebsite(t.Context(), disabled); err != nil {
		t.Fatal(err)
	}
	seedSSLWebsite(t, s, "local", "site_custom", "pre-custom.test", true)

	preflight := func(body string) types.SSLPreflightResult {
		t.Helper()
		response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/preflight", body)
		if response.Code != http.StatusOK {
			t.Fatalf("preflight status=%d body=%s", response.Code, response.Body)
		}
		var result types.SSLPreflightResult
		decodeSSLJSON(t, response, &result)
		return result
	}
	check := func(t *testing.T, result types.SSLPreflightResult, name string) types.SSLPreflightCheck {
		t.Helper()
		for _, entry := range result.Checks {
			if entry.Name == name {
				return entry
			}
		}
		t.Fatalf("check %q missing in %#v", name, result.Checks)
		return types.SSLPreflightCheck{}
	}

	// 非法域名直接失败。
	result := preflight(`{"domain":"localhost","validation_mode":"http-auto"}`)
	if result.Passed || check(t, result, "域名").Status != types.SSLPreflightFail {
		t.Fatalf("bad domain result = %#v", result)
	}

	// http-auto 全部通过（离线环境 DNS 解析只产生 warn）。
	result = preflight(`{"domain":"pre.test","validation_mode":"http-auto"}`)
	if !result.Passed {
		t.Fatalf("http-auto result = %#v", result)
	}
	if entry := check(t, result, "acme.sh 环境"); entry.Status != types.SSLPreflightPass || !strings.Contains(entry.Detail, "v3.1.1") {
		t.Fatalf("acme check = %#v", entry)
	}
	if entry := check(t, result, "DNS 解析"); entry.Status == types.SSLPreflightFail {
		t.Fatalf("dns check = %#v", entry)
	}
	if entry := check(t, result, "Nginx"); entry.Status != types.SSLPreflightPass {
		t.Fatalf("nginx check = %#v", entry)
	}
	if entry := check(t, result, "匹配站点"); entry.Status != types.SSLPreflightPass {
		t.Fatalf("site check = %#v", entry)
	}

	// 匹配站点失败场景。
	result = preflight(`{"domain":"missing.test","validation_mode":"http-auto"}`)
	if result.Passed || !strings.Contains(check(t, result, "匹配站点").Detail, "没有域名为 missing.test 的网站") {
		t.Fatalf("missing site result = %#v", result)
	}
	result = preflight(`{"domain":"pre-off.test","validation_mode":"http-auto"}`)
	if result.Passed || !strings.Contains(check(t, result, "匹配站点").Detail, "停用") {
		t.Fatalf("disabled site result = %#v", result)
	}
	result = preflight(`{"domain":"pre-custom.test","validation_mode":"http-auto"}`)
	if result.Passed || !strings.Contains(check(t, result, "匹配站点").Detail, "自定义配置") {
		t.Fatalf("custom site result = %#v", result)
	}

	// acme.sh 未安装 → fail。
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", false, true))
	result = preflight(`{"domain":"pre.test","validation_mode":"http-auto"}`)
	if result.Passed || check(t, result, "acme.sh 环境").Status != types.SSLPreflightFail {
		t.Fatalf("acme missing result = %#v", result)
	}
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", true, true))

	// standalone：Nginx 运行时提示端口冲突（warn，不阻断）。
	result = preflight(`{"domain":"pre.test","validation_mode":"standalone"}`)
	if !result.Passed || check(t, result, "端口占用").Status != types.SSLPreflightWarn {
		t.Fatalf("standalone result = %#v", result)
	}

	// webroot：无端口冲突。
	result = preflight(`{"domain":"pre.test","validation_mode":"webroot"}`)
	if !result.Passed || check(t, result, "端口占用").Status != types.SSLPreflightPass {
		t.Fatalf("webroot result = %#v", result)
	}

	// dns：无需开放端口。
	result = preflight(`{"domain":"pre.test","validation_mode":"dns"}`)
	if !result.Passed || check(t, result, "DNS 验证").Status != types.SSLPreflightPass {
		t.Fatalf("dns result = %#v", result)
	}

	// 不支持的验证方式与非法请求体。
	result = preflight(`{"domain":"pre.test","validation_mode":"magic"}`)
	if result.Passed || check(t, result, "验证方式").Status != types.SSLPreflightFail {
		t.Fatalf("bad mode result = %#v", result)
	}
	if response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/preflight", `{"domain":`); response.Code != http.StatusBadRequest {
		t.Fatalf("bad body status=%d body=%s", response.Code, response.Body)
	}
}

func TestDNSCredentialsAPI(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", true, true))

	// 服务商目录。
	response := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/ssl/dns-providers", "")
	if response.Code != http.StatusOK {
		t.Fatalf("providers status=%d body=%s", response.Code, response.Body)
	}
	var providers []types.DNSProvider
	decodeSSLJSON(t, response, &providers)
	if types.FindDNSProvider("dns_ali") == nil || len(providers) == 0 {
		t.Fatalf("providers = %#v", providers)
	}

	credentials := func(method, path, body string) *httptest.ResponseRecorder {
		return testkit.ConsoleRequest(t, router, method, "/api/nodes/local/ssl/credentials"+path, body)
	}

	// 创建校验。
	if response := credentials(http.MethodPost, "", `{"provider_id":"dns_x","entries":[]}`); response.Code != http.StatusBadRequest {
		t.Fatalf("bad provider status=%d body=%s", response.Code, response.Body)
	}
	if response := credentials(http.MethodPost, "", `{"provider_id":"dns_ali","name":"主账号","entries":[{"field_id":"Ali_Key","value":"AK123456789"}]}`); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "缺少凭据字段") {
		t.Fatalf("missing field status=%d body=%s", response.Code, response.Body)
	}
	response = credentials(http.MethodPost, "", `{"provider_id":"dns_ali","name":"主账号","entries":[{"field_id":"Ali_Key","value":"AK123456789"},{"field_id":"Ali_Secret","value":"SEC987654321"}]}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var credential types.SSLDNSCredential
	decodeSSLJSON(t, response, &credential)
	if !strings.HasPrefix(credential.ID, "cred_") || credential.Name != "主账号" || credential.UsedBy != 0 {
		t.Fatalf("credential = %#v", credential)
	}
	body := response.Body.String()
	if strings.Contains(body, "AK123456789") || strings.Contains(body, "SEC987654321") {
		t.Fatalf("create response leaks plaintext: %s", body)
	}
	if !strings.Contains(body, "SE••••••••21") || !strings.Contains(body, "AK1234********") {
		t.Fatalf("create response masking = %s", body)
	}

	// 列表返回掩码值。
	response = credentials(http.MethodGet, "", "")
	if response.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", response.Code, response.Body)
	}
	var list []types.SSLDNSCredential
	decodeSSLJSON(t, response, &list)
	if len(list) != 1 || list[0].ID != credential.ID {
		t.Fatalf("list = %#v", list)
	}

	// 更新：entries 为 null 保留原值，只改名称。
	response = credentials(http.MethodPut, "/"+credential.ID, `{"name":"备用账号"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("rename status=%d body=%s", response.Code, response.Body)
	}
	var renamed types.SSLDNSCredential
	decodeSSLJSON(t, response, &renamed)
	if renamed.Name != "备用账号" {
		t.Fatalf("renamed = %#v", renamed)
	}
	secret, err := s.Store.GetDNSCredentialSecret(t.Context(), "local", credential.ID)
	if err != nil {
		t.Fatal(err)
	}
	if secret["Ali_Secret"] != "SEC987654321" || secret["Ali_Key"] != "AK123456789" {
		t.Fatalf("secret after rename = %#v", secret)
	}
	if response := credentials(http.MethodPut, "/"+credential.ID, `{"entries":[{"field_id":"Ali_Key","value":"  "}]}`); response.Code != http.StatusBadRequest {
		t.Fatalf("blank entries status=%d body=%s", response.Code, response.Body)
	}
	if response := credentials(http.MethodPut, "/cred_missing", `{"name":"x"}`); response.Code != http.StatusNotFound {
		t.Fatalf("missing credential status=%d body=%s", response.Code, response.Body)
	}

	// 被证书引用时不能删除。
	cert := seedSSLCert(t, s, types.SSLCertificate{Domain: "cred.test", DNSCredentialID: credential.ID})
	if response := credentials(http.MethodDelete, "/"+credential.ID, ""); response.Code != http.StatusConflict {
		t.Fatalf("delete in-use status=%d body=%s", response.Code, response.Body)
	}
	if err := s.Store.DeleteSSLCertificate(t.Context(), "local", cert.ID); err != nil {
		t.Fatal(err)
	}
	if response := credentials(http.MethodDelete, "/"+credential.ID, ""); response.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", response.Code, response.Body)
	}
	if response := credentials(http.MethodDelete, "/"+credential.ID, ""); response.Code != http.StatusNotFound {
		t.Fatalf("delete twice status=%d body=%s", response.Code, response.Body)
	}
}

func TestDeployUndeployLocal(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	deployed := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(deployed) }) }
	t.Cleanup(release)
	runner := &fakeSSLRunner{block: deployed}
	s.SSL.TaskRunner = runner.run
	node := sslTestNode("/root/.acme.sh", true, true)
	seedSSLNode(t, s, node)
	s.Nodes.Collect = func() (hostinfo.Node, error) { return node, nil }

	seedSSLWebsite(t, s, "local", "site_a", "a.dep.test", false)
	seedSSLWebsite(t, s, "local", "site_b", "b.dep.test", true)
	seedSSLWebsite(t, s, "local", "site_c", "unrelated.test", false)
	issuing := seedSSLCert(t, s, types.SSLCertificate{Domain: "iss.dep.test", Status: types.SSLCertIssuing})
	cert := seedSSLCert(t, s, types.SSLCertificate{Domain: "*.dep.test", Status: types.SSLCertActive, CertDir: "/srv/certs/wild"})

	deploy := func(certID, name, body string) *httptest.ResponseRecorder {
		return testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/ssl/certificates/"+certID+"/"+name, body)
	}
	getSite := func(id string) types.Website {
		t.Helper()
		site, err := s.Store.GetWebsite(t.Context(), "local", id)
		if err != nil {
			t.Fatal(err)
		}
		return site
	}
	getCert := func(certID string) types.SSLCertificate {
		t.Helper()
		response := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl/certificates/"+certID, "")
		if response.Code != http.StatusOK {
			t.Fatalf("get cert status=%d body=%s", response.Code, response.Body)
		}
		var got types.SSLCertificate
		decodeSSLJSON(t, response, &got)
		return got
	}

	// 校验失败场景。
	if response := deploy(issuing.ID, "deploy", `{"website_ids":["site_a"]}`); response.Code != http.StatusConflict {
		t.Fatalf("deploy issuing status=%d body=%s", response.Code, response.Body)
	}
	if response := deploy(cert.ID, "deploy", `{"website_ids":[]}`); response.Code != http.StatusBadRequest {
		t.Fatalf("deploy empty status=%d body=%s", response.Code, response.Body)
	}
	if response := deploy(cert.ID, "deploy", `{"website_ids":["site_missing"]}`); response.Code != http.StatusNotFound {
		t.Fatalf("deploy missing status=%d body=%s", response.Code, response.Body)
	}
	if response := deploy(cert.ID, "deploy", `{"website_ids":["site_b"]}`); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "自定义配置") {
		t.Fatalf("deploy custom status=%d body=%s", response.Code, response.Body)
	}
	if response := deploy(cert.ID, "deploy", `{"website_ids":["site_c"]}`); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "覆盖范围") {
		t.Fatalf("deploy mismatch status=%d body=%s", response.Code, response.Body)
	}

	// 部署受理：部署状态 pending，任务载荷携带写入 SSL 后的网站快照。
	response := deploy(cert.ID, "deploy", `{"website_ids":["site_a"]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("deploy status=%d body=%s", response.Code, response.Body)
	}
	var accepted sslTaskResponse
	decodeSSLJSON(t, response, &accepted)
	if deployment := getCert(cert.ID).Deployments; len(deployment) != 1 ||
		deployment[0].WebsiteID != "site_a" || deployment[0].Status != types.SSLDeployPending {
		t.Fatalf("pending deployments = %#v", deployment)
	}
	release()
	task := waitForSSLTask(t, s, "local", accepted.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskSSLDeploy ||
		task.Method != types.SSLTaskMethod(types.SSLOpDeploy, "*.dep.test") {
		t.Fatalf("deploy task = %#v", task)
	}
	var deployPayload types.SSLDeployPayload
	if err := json.Unmarshal([]byte(task.Payload), &deployPayload); err != nil {
		t.Fatal(err)
	}
	if deployPayload.Undeploy || len(deployPayload.WebsiteIDs) != 1 {
		t.Fatalf("deploy payload = %#v", deployPayload)
	}
	var snapshot types.Website
	for _, site := range deployPayload.Websites {
		if site.ID == "site_a" {
			snapshot = site
		}
	}
	if !snapshot.SSL.Enabled || snapshot.SSL.CertPath != "/srv/certs/wild/fullchain.cer" ||
		snapshot.SSL.KeyPath != "/srv/certs/wild/_.dep.test.key" {
		t.Fatalf("deploy snapshot ssl = %#v", snapshot.SSL)
	}

	// 任务成功后回写：网站 SSL 生效，部署状态 applied。
	eventually(t, "website ssl applied", func() bool {
		site := getSite("site_a")
		return site.SSL.Enabled && site.SSL.CertID == cert.ID && site.SSL.CertPath == "/srv/certs/wild/fullchain.cer"
	})
	eventually(t, "deployment applied", func() bool {
		deployments := getCert(cert.ID).Deployments
		return len(deployments) == 1 && deployments[0].Status == types.SSLDeployApplied && deployments[0].DeployedAt != ""
	})

	// 取消部署：清除网站 SSL 配置。
	response = deploy(cert.ID, "undeploy", `{"website_ids":["site_a"]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("undeploy status=%d body=%s", response.Code, response.Body)
	}
	var undeployed sslTaskResponse
	decodeSSLJSON(t, response, &undeployed)
	task = waitForSSLTask(t, s, "local", undeployed.TaskID)
	if task.Status != "succeeded" || task.Method != types.SSLTaskMethod(types.SSLOpUndeploy, "*.dep.test") {
		t.Fatalf("undeploy task = %#v", task)
	}
	var undeployPayload types.SSLDeployPayload
	if err := json.Unmarshal([]byte(task.Payload), &undeployPayload); err != nil {
		t.Fatal(err)
	}
	if !undeployPayload.Undeploy {
		t.Fatalf("undeploy payload = %#v", undeployPayload)
	}
	eventually(t, "website ssl cleared", func() bool {
		return !getSite("site_a").SSL.Enabled
	})
	eventually(t, "deployments cleared", func() bool {
		return len(getCert(cert.ID).Deployments) == 0
	})

	// 删除已部署的证书：先排队 undeploy 清理网站配置，再排队 delete；
	// 网站的 SSL 配置列立即清除（证书记录已删除，任务回写不会再更新网站）。
	response = deploy(cert.ID, "deploy", `{"website_ids":["site_a"]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("redeploy status=%d body=%s", response.Code, response.Body)
	}
	var redeployed sslTaskResponse
	decodeSSLJSON(t, response, &redeployed)
	waitForSSLTask(t, s, "local", redeployed.TaskID)
	eventually(t, "website ssl reapplied", func() bool { return getSite("site_a").SSL.Enabled })

	response = testkit.ConsoleRequest(t, router, http.MethodDelete, "/api/nodes/local/ssl/certificates/"+cert.ID, "")
	if response.Code != http.StatusAccepted {
		t.Fatalf("delete deployed cert status=%d body=%s", response.Code, response.Body)
	}
	var deleteTask sslTaskResponse
	decodeSSLJSON(t, response, &deleteTask)
	undeployTask := findSSLTask(t, s, "local", types.AgentTaskSSLDeploy, types.SSLTaskMethod(types.SSLOpUndeploy, "*.dep.test"))
	if undeployTask.ID == redeployed.TaskID {
		t.Fatalf("undeploy task not queued: %#v", undeployTask)
	}
	waitForSSLTask(t, s, "local", undeployTask.ID)
	task = waitForSSLTask(t, s, "local", deleteTask.TaskID)
	if task.Status != "succeeded" || task.Type != types.AgentTaskSSLDelete {
		t.Fatalf("delete task = %#v", task)
	}
	if getSite("site_a").SSL.Enabled {
		t.Fatalf("website ssl after cert delete = %#v", getSite("site_a").SSL)
	}
	if missing := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/ssl/certificates/"+cert.ID, ""); missing.Code != http.StatusNotFound {
		t.Fatalf("deleted cert status=%d body=%s", missing.Code, missing.Body)
	}
}

func TestInjectSSLTaskSecrets(t *testing.T) {
	s, _ := testkit.NewAuthenticated(t)
	seedSSLNode(t, s, sslTestNode("/root/.acme.sh", true, true))
	saveTestSSLSetting(t, s, "local", func(setting *types.SSLSetting) {
		setting.DefaultCA = types.AcmeCAZeroSSL
		setting.EABKid = "kid-1"
		setting.EABHmac = "hmac-secret-value"
	})
	credential, err := s.Store.CreateSSLDNSCredential(t.Context(), "local", "dns_ali", "主账号",
		map[string]string{"Ali_Key": "AK123456789", "Ali_Secret": "SEC987654321"})
	if err != nil {
		t.Fatal(err)
	}

	// ZeroSSL 的 acme.install / acme.settings 载荷注入 EAB。
	for _, taskType := range []string{types.AgentTaskAcmeInstall, types.AgentTaskAcmeSettings} {
		task := storage.AgentTask{Type: taskType,
			Payload: `{"install_path":"online","email":"ops@example.test","ca":"zerossl"}`}
		s.SSL.InjectTaskSecrets(t.Context(), "local", &task)
		var payload struct {
			EABKid  string `json:"eab_kid"`
			EABHmac string `json:"eab_hmac"`
		}
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			t.Fatal(err)
		}
		if payload.EABKid != "kid-1" || payload.EABHmac != "hmac-secret-value" {
			t.Fatalf("%s payload = %s", taskType, task.Payload)
		}
	}
	// Let's Encrypt 不注入 EAB。
	task := storage.AgentTask{Type: types.AgentTaskAcmeInstall,
		Payload: `{"install_path":"online","email":"ops@example.test","ca":"letsencrypt"}`}
	s.SSL.InjectTaskSecrets(t.Context(), "local", &task)
	if strings.Contains(task.Payload, "hmac-secret-value") {
		t.Fatalf("letsencrypt payload = %s", task.Payload)
	}

	// ssl.issue 载荷按凭据 ID 注入明文 DNS 凭据与 EAB。
	issuePayload := fmt.Sprintf(`{"certificate_id":"cert_1","domain":"dns.test","key_type":"ecc","ca":"zerossl","validation_mode":"dns","dns_provider":"dns_ali","dns_mode":"auto","credential_id":%q}`, credential.ID)
	task = storage.AgentTask{Type: types.AgentTaskSSLIssue, Payload: issuePayload}
	s.SSL.InjectTaskSecrets(t.Context(), "local", &task)
	var injected types.SSLIssuePayload
	if err := json.Unmarshal([]byte(task.Payload), &injected); err != nil {
		t.Fatal(err)
	}
	if injected.DNSEnv["Ali_Key"] != "AK123456789" || injected.DNSEnv["Ali_Secret"] != "SEC987654321" ||
		injected.EABHmac != "hmac-secret-value" || injected.EABKid != "kid-1" {
		t.Fatalf("injected issue payload = %#v", injected)
	}

	// ssl.renew 手动 DNS 续期同样注入凭据。
	renewPayload := fmt.Sprintf(`{"certificate_id":"cert_1","domain":"dns.test","ecc":true,"force":true,"dns_mode":"manual","credential_id":%q}`, credential.ID)
	task = storage.AgentTask{Type: types.AgentTaskSSLRenew, Payload: renewPayload}
	s.SSL.InjectTaskSecrets(t.Context(), "local", &task)
	var renewed types.SSLActionPayload
	if err := json.Unmarshal([]byte(task.Payload), &renewed); err != nil {
		t.Fatal(err)
	}
	if renewed.DNSEnv["Ali_Secret"] != "SEC987654321" {
		t.Fatalf("injected renew payload = %#v", renewed)
	}

	// 凭据缺失时保留原载荷。
	task = storage.AgentTask{Type: types.AgentTaskSSLIssue,
		Payload: `{"certificate_id":"cert_1","domain":"dns.test","key_type":"ecc","validation_mode":"dns","dns_mode":"auto","credential_id":"cred_missing"}`}
	s.SSL.InjectTaskSecrets(t.Context(), "local", &task)
	if strings.Contains(task.Payload, "dns_env") {
		t.Fatalf("missing credential payload = %s", task.Payload)
	}
}

func TestLocalSSLIssueExecutorEndToEnd(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	home := t.TempDir()
	confDir := t.TempDir()
	webroot := t.TempDir()
	// acme.sh 占位可执行文件，通过 acmeBinary 的安装检测。
	if err := os.WriteFile(filepath.Join(home, "acme.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var acmeMu sync.Mutex
	var issueArgs []string
	s.SSL.Acme = acmeops.AcmeManager{Home: home, Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		acmeMu.Lock()
		defer acmeMu.Unlock()
		if slices.Contains(args, "--issue") {
			issueArgs = slices.Clone(args)
			domain := sslArgValue(args, "-d")
			ecc := sslArgValue(args, "--keylength") == "ec-256"
			writeSSLCertFiles(t, filepath.Join(home, types.AcmeCertDirName(domain, ecc)), domain, 90)
		}
		return []byte("ok"), nil
	}}

	var nginxMu sync.Mutex
	challengeSeen := false
	finalConf := ""
	s.Website.Manager = websiteops.WebsiteManager{ConfigDir: confDir, Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-t" {
			if data, err := os.ReadFile(filepath.Join(confDir, websiteops.WebsiteConfigName("e2e.test"))); err == nil {
				nginxMu.Lock()
				if strings.Contains(string(data), "acme-challenge") {
					challengeSeen = true
				}
				finalConf = string(data)
				nginxMu.Unlock()
			}
		}
		return nil, nil
	}}

	seedSSLNode(t, s, sslTestNode(home, true, true))
	saveTestSSLSetting(t, s, "local", nil)

	// 通过 API 创建网站（本机节点同步应用配置）。
	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"e2e.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create website status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	decodeSSLJSON(t, response, &website)

	// 构造 ssl.issue 任务并用默认执行器运行（challenge 注入 → 签发 → 部署 → 恢复配置）。
	cert := seedSSLCert(t, s, types.SSLCertificate{Domain: "e2e.test", Status: types.SSLCertIssuing,
		ValidationMode: types.SSLValidationHTTPAuto, DeployWebsiteIDs: []string{website.ID}})
	websites, err := s.Store.ListWebsites(t.Context(), "local")
	if err != nil {
		t.Fatal(err)
	}
	payload := types.SSLIssuePayload{
		CertificateID: cert.ID, Domain: "e2e.test", KeyType: types.SSLKeyTypeECC,
		CA: types.AcmeCALetsEncrypt, Email: "ops@example.test",
		ValidationMode: types.SSLValidationHTTPAuto, WebsiteID: website.ID, Webroot: webroot,
		DeployWebsiteIDs: []string{website.ID}, Websites: websites,
	}
	data, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.Store.CreateLocalAgentTask(t.Context(), storage.AgentTaskParams{
		NodeID: "local", Type: types.AgentTaskSSLIssue,
		Method: types.SSLTaskMethod(types.SSLOpIssue, "e2e.test"), Payload: string(data),
	})
	if err != nil {
		t.Fatal(err)
	}
	s.SSL.TaskRunner = nil
	s.SSL.StartLocalTask(task)
	finished := waitForSSLTask(t, s, "local", task.ID)
	if finished.Status != "succeeded" {
		t.Fatalf("issue task = %#v", finished)
	}

	// 签发期间注入了 challenge location，签发结束后已移除并写入 443 配置。
	nginxMu.Lock()
	seen, conf := challengeSeen, finalConf
	nginxMu.Unlock()
	if !seen {
		t.Fatal("challenge location was not applied during issue")
	}
	if strings.Contains(conf, "acme-challenge") {
		t.Fatalf("final config still contains challenge location:\n%s", conf)
	}
	if !strings.Contains(conf, "listen 443 ssl") {
		t.Fatalf("final config missing ssl listen:\n%s", conf)
	}
	acmeMu.Lock()
	args := issueArgs
	acmeMu.Unlock()
	if sslArgValue(args, "-d") != "e2e.test" || sslArgValue(args, "--webroot") != webroot ||
		sslArgValue(args, "--keylength") != "ec-256" || !slices.Contains(args, "--issue") {
		t.Fatalf("acme issue args = %v", args)
	}

	// 证书解析生效并自动部署回写。
	got, err := s.Store.GetSSLCertificate(t.Context(), "local", cert.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != types.SSLCertActive || got.NotAfter == nil ||
		got.CertDir != filepath.Join(home, "e2e.test_ecc") || got.IssuedAt == nil {
		t.Fatalf("cert after issue = %#v", got)
	}
	eventually(t, "website ssl written", func() bool {
		site, siteErr := s.Store.GetWebsite(t.Context(), "local", website.ID)
		if siteErr != nil {
			return false
		}
		return site.SSL.Enabled && site.SSL.CertID == cert.ID &&
			site.SSL.CertPath == filepath.Join(home, "e2e.test_ecc", "fullchain.cer") &&
			site.SSL.KeyPath == filepath.Join(home, "e2e.test_ecc", "e2e.test.key")
	})
	eventually(t, "deployment applied", func() bool {
		current, certErr := s.Store.GetSSLCertificate(t.Context(), "local", cert.ID)
		return certErr == nil && len(current.Deployments) == 1 &&
			current.Deployments[0].Status == types.SSLDeployApplied
	})
}

type sslIssueResponse = schema.SslIssueResponse

type sslTaskResponse = schema.SslTaskResponse

type sslSettingsResponse = schema.SslSettingsResponse
