package storage

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"
)

func testSSLCert(nodeID, domain string) types.SSLCertificate {
	return types.SSLCertificate{
		ID:             "cert_" + strings.ReplaceAll(domain, ".", "_"),
		NodeID:         nodeID,
		Domain:         domain,
		AltDomains:     []string{},
		Status:         types.SSLCertIssuing,
		KeyType:        types.SSLKeyTypeECC,
		CA:             types.AcmeCALetsEncrypt,
		ValidationMode: types.SSLValidationHTTPAuto,
		AutoRenew:      true,
		RenewDays:      30,
	}
}

func TestSSLDNSCredentialEncryptionRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}

	values := map[string]string{"Ali_Key": "LTAI5tLongAccessKeyId", "Ali_Secret": "abcd"}
	credential, err := store.CreateSSLDNSCredential(ctx, "local", "dns_ali", "阿里云主账号", values)
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}
	if credential.ProviderName != "阿里云 DNS" {
		t.Errorf("provider name = %q", credential.ProviderName)
	}

	// 明文只在解密接口返回，列表中只有掩码。
	got, err := store.GetDNSCredentialSecret(ctx, "local", credential.ID)
	if err != nil {
		t.Fatalf("get secret: %v", err)
	}
	if got["Ali_Key"] != values["Ali_Key"] || got["Ali_Secret"] != values["Ali_Secret"] {
		t.Fatalf("decrypted values = %#v", got)
	}

	byField := map[string]string{}
	for _, entry := range credential.Entries {
		byField[entry.FieldID] = entry.Value
	}
	if byField["Ali_Key"] != "LTAI5t********" {
		t.Errorf("masked non-secret = %q", byField["Ali_Key"])
	}
	if byField["Ali_Secret"] != "••••" {
		t.Errorf("masked short secret = %q", byField["Ali_Secret"])
	}
	if strings.Contains(string(mustMarshal(t, credential)), values["Ali_Key"]) {
		t.Errorf("credential response leaks plaintext: %#v", credential)
	}

	// 数据库中的密文不是明文。
	var record SSLDNSCredential
	if err := store.db.Where("id = ?", credential.ID).Take(&record).Error; err != nil {
		t.Fatalf("load record: %v", err)
	}
	if strings.Contains(record.Secret, values["Ali_Key"]) {
		t.Fatalf("stored secret is not encrypted: %q", record.Secret)
	}

	// values 为 nil 时保留原密钥值。
	updated, err := store.UpdateSSLDNSCredential(ctx, "local", credential.ID, "改名", nil)
	if err != nil {
		t.Fatalf("update credential: %v", err)
	}
	if updated.Name != "改名" {
		t.Errorf("updated name = %q", updated.Name)
	}
	got, err = store.GetDNSCredentialSecret(ctx, "local", credential.ID)
	if err != nil || got["Ali_Key"] != values["Ali_Key"] {
		t.Fatalf("values after nil update = %#v, err = %v", got, err)
	}

	// 提供 values 时整体替换。
	if _, err := store.UpdateSSLDNSCredential(ctx, "local", credential.ID, "改名",
		map[string]string{"Ali_Key": "newkey", "Ali_Secret": "newsecretvalue"}); err != nil {
		t.Fatalf("update with values: %v", err)
	}
	got, err = store.GetDNSCredentialSecret(ctx, "local", credential.ID)
	if err != nil || got["Ali_Key"] != "newkey" || got["Ali_Secret"] != "newsecretvalue" {
		t.Fatalf("values after replace = %#v, err = %v", got, err)
	}

	list, err := store.ListSSLDNSCredentials(ctx, "local")
	if err != nil || len(list) != 1 || list[0].ID != credential.ID {
		t.Fatalf("list = %#v, err = %v", list, err)
	}

	if _, err := store.GetDNSCredentialSecret(ctx, "local", "missing"); !errors.Is(err, ErrSSLCredentialNotFound) {
		t.Fatalf("missing secret error = %v", err)
	}
}

func TestMaskSecretValue(t *testing.T) {
	for _, tc := range []struct {
		value  string
		secret bool
		want   string
	}{
		{"", true, ""},
		{"abcd", true, "••••"},
		{"abcdefgh", true, "ab••••••••gh"},
		{"short", false, "short"},
		{"exactly8", false, "exactly8"},
		{"longer-than-8", false, "longer********"},
	} {
		if got := maskSecretValue(tc.value, tc.secret); got != tc.want {
			t.Errorf("maskSecretValue(%q, %v) = %q, want %q", tc.value, tc.secret, got, tc.want)
		}
	}
}

func TestDeleteSSLDNSCredentialInUse(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}

	// 被证书引用。
	credential, err := store.CreateSSLDNSCredential(ctx, "local", "dns_cf", "", map[string]string{"CF_Token": "token-value"})
	if err != nil {
		t.Fatalf("create credential: %v", err)
	}
	cert := testSSLCert("local", "example.test")
	cert.ValidationMode = types.SSLValidationDNS
	cert.DNSMode = types.SSLDNSModeAuto
	cert.DNSProvider = "dns_cf"
	cert.DNSCredentialID = credential.ID
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}
	if err := store.DeleteSSLDNSCredential(ctx, "local", credential.ID); !errors.Is(err, ErrSSLCredentialInUse) {
		t.Fatalf("delete referenced by cert error = %v", err)
	}

	// 被 ACME 设置引用。
	other, err := store.CreateSSLDNSCredential(ctx, "local", "dns_dp", "", map[string]string{"DP_Id": "1", "DP_Key": "keyvalue"})
	if err != nil {
		t.Fatalf("create second credential: %v", err)
	}
	setting, err := store.GetSSLSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get setting: %v", err)
	}
	setting.DNSProviderID = "dns_dp"
	setting.DNSCredentialID = other.ID
	if err := store.SaveSSLSetting(ctx, setting); err != nil {
		t.Fatalf("save setting: %v", err)
	}
	if err := store.DeleteSSLDNSCredential(ctx, "local", other.ID); !errors.Is(err, ErrSSLCredentialInUse) {
		t.Fatalf("delete referenced by setting error = %v", err)
	}

	// 引用计数包含证书与设置。
	list, err := store.ListSSLDNSCredentials(ctx, "local")
	if err != nil {
		t.Fatalf("list credentials: %v", err)
	}
	usedBy := map[string]int{}
	for _, item := range list {
		usedBy[item.ID] = item.UsedBy
	}
	if usedBy[credential.ID] != 1 || usedBy[other.ID] != 1 {
		t.Fatalf("used by = %#v", usedBy)
	}

	// 解除引用后可以删除。
	cert.DNSCredentialID = ""
	if err := store.UpdateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("clear cert reference: %v", err)
	}
	if err := store.DeleteSSLDNSCredential(ctx, "local", credential.ID); err != nil {
		t.Fatalf("delete credential: %v", err)
	}
	if err := store.DeleteSSLDNSCredential(ctx, "local", credential.ID); !errors.Is(err, ErrSSLCredentialNotFound) {
		t.Fatalf("delete twice error = %v", err)
	}
}

func TestSSLSettingDefaultsAndUpsert(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}

	setting, err := store.GetSSLSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get default setting: %v", err)
	}
	if setting.DefaultCA != types.AcmeCALetsEncrypt || setting.DefaultKeyType != types.SSLKeyTypeECC ||
		setting.DefaultValidation != types.SSLValidationHTTPAuto || !setting.AutoRenew || setting.RenewDays != 30 {
		t.Fatalf("defaults = %#v", setting)
	}
	if setting.HasEAB || setting.EABHmac != "" {
		t.Fatalf("default EAB = %#v", setting)
	}

	setting.Email = "admin@example.test"
	setting.DefaultCA = types.AcmeCAZeroSSL
	setting.EABKid = "kid-1"
	setting.EABHmac = "hmac-secret-value"
	setting.DefaultValidation = types.SSLValidationDNS
	setting.DefaultHTTPMode = types.SSLValidationWebroot
	if err := store.SaveSSLSetting(ctx, setting); err != nil {
		t.Fatalf("save setting: %v", err)
	}
	got, err := store.GetSSLSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get setting: %v", err)
	}
	if got.Email != setting.Email || got.DefaultCA != types.AcmeCAZeroSSL || got.EABKid != "kid-1" {
		t.Fatalf("saved setting = %#v", got)
	}
	if !got.HasEAB || got.EABHmac != "hmac-secret-value" {
		t.Fatalf("EAB = %#v", got)
	}

	// EABHmac 留空表示沿用已保存的值。
	got.EABHmac = ""
	got.Email = "second@example.test"
	if err := store.SaveSSLSetting(ctx, got); err != nil {
		t.Fatalf("save setting again: %v", err)
	}
	again, err := store.GetSSLSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get setting again: %v", err)
	}
	if again.Email != "second@example.test" {
		t.Errorf("email = %q", again.Email)
	}
	if !again.HasEAB || again.EABHmac != "hmac-secret-value" {
		t.Fatalf("EAB after empty update = %#v", again)
	}

	// 数据库中保存的是密文。
	var record SSLSetting
	if err := store.db.Where("node_id = ?", "local").Take(&record).Error; err != nil {
		t.Fatalf("load record: %v", err)
	}
	if strings.Contains(record.EABHmacEncrypted, "hmac-secret-value") {
		t.Fatalf("EAB hmac stored in plaintext: %q", record.EABHmacEncrypted)
	}
}

func TestCreateSSLCertificateDuplicateDomain(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	cert := testSSLCert("local", "example.test")
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}

	duplicate := testSSLCert("local", "example.test")
	duplicate.ID = "cert_other"
	if err := store.CreateSSLCertificate(ctx, duplicate); !errors.Is(err, ErrSSLCertExists) {
		t.Fatalf("duplicate error = %v", err)
	}

	// 其他节点相同域名不冲突。
	agent := testAgentNodeWithNginx()
	if err := store.SaveAgentNode(ctx, agent); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	other := testSSLCert(agent.ID, "example.test")
	other.ID = "cert_agent"
	if err := store.CreateSSLCertificate(ctx, other); err != nil {
		t.Fatalf("create on other node: %v", err)
	}

	got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if got.Domain != "example.test" || got.Status != types.SSLCertIssuing || got.RenewDays != 30 {
		t.Fatalf("cert = %#v", got)
	}
	if _, err := store.GetSSLCertificate(ctx, "local", "missing"); !errors.Is(err, ErrSSLCertNotFound) {
		t.Fatalf("missing cert error = %v", err)
	}
	if err := store.DeleteSSLCertificate(ctx, "local", cert.ID); err != nil {
		t.Fatalf("delete cert: %v", err)
	}
	if err := store.DeleteSSLCertificate(ctx, "local", cert.ID); !errors.Is(err, ErrSSLCertNotFound) {
		t.Fatalf("delete twice error = %v", err)
	}
}

func TestApplySSLCertStatusTransitions(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	cert := testSSLCert("local", "example.test")
	cert.ChallengeRecords = []types.SSLChallengeRecord{{Domain: "_acme-challenge.example.test", Value: "old"}}
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}

	// 迟到的上报（证书不存在）不报错。
	if err := store.ApplySSLCertStatus(ctx, "local", types.AgentSSLCertStatus{ID: "missing", Found: true}); err != nil {
		t.Fatalf("apply missing cert: %v", err)
	}
	// 文件不存在且无 TXT 记录时不做任何修改。
	if err := store.ApplySSLCertStatus(ctx, "local", types.AgentSSLCertStatus{ID: cert.ID}); err != nil {
		t.Fatalf("apply not found: %v", err)
	}
	got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil || got.Status != types.SSLCertIssuing || len(got.ChallengeRecords) != 1 {
		t.Fatalf("cert after no-op = %#v, err = %v", got, err)
	}

	// 手动 DNS 第一阶段：只保存 TXT 记录。
	records := []types.SSLChallengeRecord{{Domain: "_acme-challenge.example.test", Value: "token-value"}}
	if err := store.ApplySSLCertStatus(ctx, "local", types.AgentSSLCertStatus{ID: cert.ID, ChallengeRecords: records}); err != nil {
		t.Fatalf("apply challenge records: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if got.Status != types.SSLCertIssuing || len(got.ChallengeRecords) != 1 || got.ChallengeRecords[0].Value != "token-value" {
		t.Fatalf("cert after records = %#v", got)
	}

	// 证书文件出现：issuing 转 active，记录签发时间并清空 TXT。
	notBefore := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	notAfter := notBefore.Add(90 * 24 * time.Hour)
	status := types.AgentSSLCertStatus{
		ID: cert.ID, Found: true, CertDir: "/root/.acme.sh/example.test_ecc",
		Issuer: "Let's Encrypt", Serial: "03:AA", Fingerprint: "SHA256:xx", PublicKeyAlgo: "ECDSA",
		NotBefore: &notBefore, NotAfter: &notAfter,
		AltDomains: []string{"www.example.test"},
		Files:      []types.SSLCertFile{{Name: "fullchain.cer", Path: "/root/.acme.sh/example.test_ecc/fullchain.cer", Size: 100}},
	}
	if err := store.SaveSSLCertStatuses(ctx, "local", []types.AgentSSLCertStatus{status}); err != nil {
		t.Fatalf("apply found status: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if got.Status != types.SSLCertActive || got.Error != "" {
		t.Errorf("status = %q, error = %q", got.Status, got.Error)
	}
	if len(got.ChallengeRecords) != 0 {
		t.Errorf("challenge records = %#v, want empty", got.ChallengeRecords)
	}
	if got.IssuedAt == nil || !got.IssuedAt.Equal(notBefore) {
		t.Errorf("issued at = %v, want %v", got.IssuedAt, notBefore)
	}
	if got.Issuer != "Let's Encrypt" || got.CertDir != status.CertDir {
		t.Errorf("cert info = %#v", got)
	}
	if len(got.AltDomains) != 1 || got.AltDomains[0] != "www.example.test" {
		t.Errorf("alt domains = %#v", got.AltDomains)
	}
	if len(got.Files) != 1 || got.Files[0].Name != "fullchain.cer" {
		t.Errorf("files = %#v", got.Files)
	}
	if got.NotAfter == nil || !got.NotAfter.Equal(notAfter) {
		t.Errorf("not after = %v", got.NotAfter)
	}
	if got.ExpiresInDays < 88 || got.ExpiresInDays > 90 {
		t.Errorf("expires in days = %d, want about 89", got.ExpiresInDays)
	}

	// active 状态下再次上报不改变状态与签发时间。
	status.Serial = "03:BB"
	if err := store.ApplySSLCertStatus(ctx, "local", status); err != nil {
		t.Fatalf("apply again: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if got.Status != types.SSLCertActive || got.Serial != "03:BB" {
		t.Fatalf("cert after refresh = %#v", got)
	}
	if got.IssuedAt == nil || !got.IssuedAt.Equal(notBefore) {
		t.Fatalf("issued at changed = %v", got.IssuedAt)
	}
}

func TestListAgentSSLCertRefs(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	nodeID := "agent_web"
	issuing := testSSLCert(nodeID, "example.test")
	if err := store.CreateSSLCertificate(ctx, issuing); err != nil {
		t.Fatalf("create issuing cert: %v", err)
	}
	rsa := testSSLCert(nodeID, "rsa.test")
	rsa.ID = "cert_rsa"
	rsa.KeyType = types.SSLKeyTypeRSA
	rsa.Status = types.SSLCertActive
	rsa.CertDir = "/root/.acme.sh/rsa.test"
	if err := store.CreateSSLCertificate(ctx, rsa); err != nil {
		t.Fatalf("create rsa cert: %v", err)
	}
	failed := testSSLCert(nodeID, "failed.test")
	failed.ID = "cert_failed"
	failed.Status = types.SSLCertFailed
	if err := store.CreateSSLCertificate(ctx, failed); err != nil {
		t.Fatalf("create failed cert: %v", err)
	}
	revoked := testSSLCert(nodeID, "revoked.test")
	revoked.ID = "cert_revoked"
	revoked.Status = types.SSLCertRevoked
	if err := store.CreateSSLCertificate(ctx, revoked); err != nil {
		t.Fatalf("create revoked cert: %v", err)
	}

	refs, err := store.ListAgentSSLCertRefs(ctx, nodeID)
	if err != nil {
		t.Fatalf("list refs: %v", err)
	}
	if len(refs) != 2 {
		t.Fatalf("refs = %#v, want issuing and active only", refs)
	}
	byID := map[string]types.AgentSSLCertRef{}
	for _, ref := range refs {
		byID[ref.ID] = ref
	}
	if ref := byID[issuing.ID]; !ref.ECC || ref.Domain != "example.test" {
		t.Errorf("issuing ref = %#v", ref)
	}
	if ref := byID[rsa.ID]; ref.ECC || ref.CertDir != rsa.CertDir {
		t.Errorf("rsa ref = %#v", ref)
	}
}

// startSSLTask 直接写入一条任务记录并置为终态，供 CompleteSSLTask 测试使用。
func startSSLTask(t *testing.T, store *Store, nodeID, taskType, method string, payload any, status, taskError string) AgentTask {
	t.Helper()
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	task, err := store.CreateLocalAgentTask(context.Background(), AgentTaskParams{
		NodeID: nodeID, Type: taskType, Method: method, Payload: string(encoded),
	})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	finished := time.Now().UTC()
	if err := store.db.Model(&AgentTask{}).Where("id = ?", task.ID).
		Updates(map[string]any{"status": status, "error": taskError, "finished_at": finished}).Error; err != nil {
		t.Fatalf("finish task: %v", err)
	}
	task.Status, task.Error = status, taskError
	return task
}

func TestCompleteSSLIssueTaskWriteBack(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}

	t.Run("failure marks cert failed", func(t *testing.T) {
		cert := testSSLCert("local", "fail.test")
		if err := store.CreateSSLCertificate(ctx, cert); err != nil {
			t.Fatalf("create cert: %v", err)
		}
		task := startSSLTask(t, store, "local", types.AgentTaskSSLIssue,
			types.SSLTaskMethod(types.SSLOpIssue, cert.Domain),
			types.SSLIssuePayload{CertificateID: cert.ID, Domain: cert.Domain, ValidationMode: types.SSLValidationHTTPAuto},
			"failed", "acme: challenge failed")
		if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
			t.Fatalf("complete task: %v", err)
		}
		got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
		if err != nil {
			t.Fatalf("get cert: %v", err)
		}
		if got.Status != types.SSLCertFailed || got.Error != "acme: challenge failed" {
			t.Fatalf("cert = %#v", got)
		}
	})

	t.Run("manual dns phase one is a no-op", func(t *testing.T) {
		cert := testSSLCert("local", "manual.test")
		if err := store.CreateSSLCertificate(ctx, cert); err != nil {
			t.Fatalf("create cert: %v", err)
		}
		task := startSSLTask(t, store, "local", types.AgentTaskSSLIssue,
			types.SSLTaskMethod(types.SSLOpIssue, cert.Domain),
			types.SSLIssuePayload{CertificateID: cert.ID, Domain: cert.Domain,
				ValidationMode: types.SSLValidationDNS, DNSMode: types.SSLDNSModeManual},
			"succeeded", "")
		if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
			t.Fatalf("complete task: %v", err)
		}
		got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
		if err != nil || got.Status != types.SSLCertIssuing {
			t.Fatalf("cert = %#v, err = %v", got, err)
		}
	})

	t.Run("success with deploy writes website ssl", func(t *testing.T) {
		cert := testSSLCert("local", "example.test")
		cert.CertDir = "/root/.acme.sh/example.test_ecc"
		if err := store.CreateSSLCertificate(ctx, cert); err != nil {
			t.Fatalf("create cert: %v", err)
		}
		task := startSSLTask(t, store, "local", types.AgentTaskSSLIssue,
			types.SSLTaskMethod(types.SSLOpIssue, cert.Domain),
			types.SSLIssuePayload{CertificateID: cert.ID, Domain: cert.Domain,
				ValidationMode: types.SSLValidationHTTPAuto, DeployWebsiteIDs: []string{website.ID}},
			"succeeded", "")
		if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
			t.Fatalf("complete task: %v", err)
		}
		site, err := store.GetWebsite(ctx, "local", website.ID)
		if err != nil {
			t.Fatalf("get website: %v", err)
		}
		want := types.WebsiteSSL{Enabled: true, CertID: cert.ID,
			CertPath: cert.CertDir + "/fullchain.cer", KeyPath: cert.CertDir + "/example.test.key"}
		if site.SSL != want {
			t.Fatalf("website ssl = %#v, want %#v", site.SSL, want)
		}
		got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
		if err != nil {
			t.Fatalf("get cert: %v", err)
		}
		if len(got.Deployments) != 1 {
			t.Fatalf("deployments = %#v", got.Deployments)
		}
		deployment := got.Deployments[0]
		if deployment.WebsiteID != website.ID || deployment.Domain != website.Domain ||
			deployment.Status != types.SSLDeployApplied || deployment.DeployedAt == "" {
			t.Fatalf("deployment = %#v", deployment)
		}
	})

	t.Run("cert dir fallback uses node acme home", func(t *testing.T) {
		cert := testSSLCert("local", "fallback.test")
		cert.ID = "cert_fallback"
		if err := store.CreateSSLCertificate(ctx, cert); err != nil {
			t.Fatalf("create cert: %v", err)
		}
		other := testWebsite()
		other.ID, other.Domain = "site_fallback", "fallback.test"
		if err := store.CreateWebsite(ctx, other); err != nil {
			t.Fatalf("create website: %v", err)
		}
		task := startSSLTask(t, store, "local", types.AgentTaskSSLIssue,
			types.SSLTaskMethod(types.SSLOpIssue, cert.Domain),
			types.SSLIssuePayload{CertificateID: cert.ID, Domain: cert.Domain,
				ValidationMode: types.SSLValidationHTTPAuto, DeployWebsiteIDs: []string{other.ID}},
			"succeeded", "")
		if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
			t.Fatalf("complete task: %v", err)
		}
		site, err := store.GetWebsite(ctx, "local", other.ID)
		if err != nil {
			t.Fatalf("get website: %v", err)
		}
		if site.SSL.CertPath != "/root/.acme.sh/fallback.test_ecc/fullchain.cer" ||
			site.SSL.KeyPath != "/root/.acme.sh/fallback.test_ecc/fallback.test.key" {
			t.Fatalf("website ssl = %#v", site.SSL)
		}
	})
}

func TestCompleteSSLRenewRevokeTaskWriteBack(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	cert := testSSLCert("local", "renew.test")
	cert.Status = types.SSLCertActive
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}

	// 续期失败：错误写入证书，状态保持。
	task := startSSLTask(t, store, "local", types.AgentTaskSSLRenew,
		types.SSLTaskMethod(types.SSLOpRenew, cert.Domain),
		types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain, ECC: true},
		"failed", "renew failed: dns problem")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete renew: %v", err)
	}
	got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if got.Status != types.SSLCertActive || got.Error != "renew failed: dns problem" {
		t.Fatalf("cert after failed renew = %#v", got)
	}

	// 续期成功：清除错误。
	task = startSSLTask(t, store, "local", types.AgentTaskSSLRenew,
		types.SSLTaskMethod(types.SSLOpRenew, cert.Domain),
		types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain, ECC: true, Force: true},
		"succeeded", "")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete renew: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil || got.Error != "" {
		t.Fatalf("cert after renew = %#v, err = %v", got, err)
	}

	// 撤销失败不改变状态。
	task = startSSLTask(t, store, "local", types.AgentTaskSSLRevoke,
		types.SSLTaskMethod(types.SSLOpRevoke, cert.Domain),
		types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain, ECC: true},
		"failed", "revoke error")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete revoke: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil || got.Status != types.SSLCertActive {
		t.Fatalf("cert after failed revoke = %#v, err = %v", got, err)
	}

	// 撤销成功转为 revoked。
	task = startSSLTask(t, store, "local", types.AgentTaskSSLRevoke,
		types.SSLTaskMethod(types.SSLOpRevoke, cert.Domain),
		types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain, ECC: true},
		"succeeded", "")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete revoke: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil || got.Status != types.SSLCertRevoked || got.Error != "" {
		t.Fatalf("cert after revoke = %#v, err = %v", got, err)
	}

	// revoked 证书的续期失败不回写错误（status <> revoked 条件）。
	task = startSSLTask(t, store, "local", types.AgentTaskSSLRenew,
		types.SSLTaskMethod(types.SSLOpRenew, cert.Domain),
		types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain, ECC: true},
		"failed", "late renew error")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete renew: %v", err)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil || got.Error != "" {
		t.Fatalf("revoked cert after renew = %#v, err = %v", got, err)
	}
}

func TestCompleteSSLDeployTaskWriteBack(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	cert := testSSLCert("local", "example.test")
	cert.Status = types.SSLCertActive
	cert.CertDir = "/root/.acme.sh/example.test_ecc"
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}
	if err := store.SetSSLCertDeployments(ctx, "local", cert.ID, []types.SSLDeployment{
		{WebsiteID: website.ID, Domain: website.Domain, Status: types.SSLDeployPending},
	}); err != nil {
		t.Fatalf("set deployments: %v", err)
	}

	// 部署失败：网站 SSL 不写入，部署状态为 failed 且带错误。
	task := startSSLTask(t, store, "local", types.AgentTaskSSLDeploy,
		types.SSLTaskMethod(types.SSLOpDeploy, cert.Domain),
		types.SSLDeployPayload{CertificateID: cert.ID, Domain: cert.Domain, WebsiteIDs: []string{website.ID}},
		"failed", "nginx -t failed")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete deploy: %v", err)
	}
	site, err := store.GetWebsite(ctx, "local", website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if site.SSL.Enabled {
		t.Fatalf("website ssl = %#v, want untouched", site.SSL)
	}
	got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if len(got.Deployments) != 1 || got.Deployments[0].Status != types.SSLDeployFailed || got.Deployments[0].Error == "" {
		t.Fatalf("deployments = %#v", got.Deployments)
	}

	// 部署成功：网站 SSL 写入，部署状态 applied。
	task = startSSLTask(t, store, "local", types.AgentTaskSSLDeploy,
		types.SSLTaskMethod(types.SSLOpDeploy, cert.Domain),
		types.SSLDeployPayload{CertificateID: cert.ID, Domain: cert.Domain, WebsiteIDs: []string{website.ID}},
		"succeeded", "")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete deploy: %v", err)
	}
	site, err = store.GetWebsite(ctx, "local", website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if !site.SSL.Enabled || site.SSL.CertID != cert.ID ||
		site.SSL.CertPath != cert.CertDir+"/fullchain.cer" || site.SSL.KeyPath != cert.CertDir+"/example.test.key" {
		t.Fatalf("website ssl = %#v", site.SSL)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if len(got.Deployments) != 1 || got.Deployments[0].Status != types.SSLDeployApplied || got.Deployments[0].DeployedAt == "" {
		t.Fatalf("deployments = %#v", got.Deployments)
	}

	// 取消部署：清除网站 SSL 并从部署列表移除。
	task = startSSLTask(t, store, "local", types.AgentTaskSSLDeploy,
		types.SSLTaskMethod(types.SSLOpUndeploy, cert.Domain),
		types.SSLDeployPayload{CertificateID: cert.ID, Domain: cert.Domain, Undeploy: true, WebsiteIDs: []string{website.ID}},
		"succeeded", "")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete undeploy: %v", err)
	}
	site, err = store.GetWebsite(ctx, "local", website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if site.SSL != (types.WebsiteSSL{}) {
		t.Fatalf("website ssl after undeploy = %#v", site.SSL)
	}
	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if len(got.Deployments) != 0 {
		t.Fatalf("deployments after undeploy = %#v", got.Deployments)
	}

	// 非 ssl.* 任务与未结束任务不触发回写。
	if err := store.CompleteSSLTask(ctx, "local", "missing-task"); err != nil {
		t.Fatalf("complete missing task: %v", err)
	}
}

func TestClearWebsitesSSL(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	other := testWebsite()
	other.ID, other.Domain = "site_other", "other.example.test"
	if err := store.CreateWebsite(ctx, other); err != nil {
		t.Fatalf("create other website: %v", err)
	}
	cert := testSSLCert("local", website.Domain)
	cert.Status = types.SSLCertActive
	cert.CertDir = "/root/.acme.sh/" + website.Domain + "_ecc"
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}
	// 部署成功后网站 SSL 写入。
	task := startSSLTask(t, store, "local", types.AgentTaskSSLDeploy,
		types.SSLTaskMethod(types.SSLOpDeploy, cert.Domain),
		types.SSLDeployPayload{CertificateID: cert.ID, Domain: cert.Domain, WebsiteIDs: []string{website.ID}},
		"succeeded", "")
	if err := store.CompleteSSLTask(ctx, "local", task.ID); err != nil {
		t.Fatalf("complete deploy: %v", err)
	}
	// 删除证书后调用 ClearWebsitesSSL 清除网站 SSL 列；未知网站忽略。
	if err := store.ClearWebsitesSSL(ctx, "local", []string{website.ID, "site_missing"}); err != nil {
		t.Fatalf("clear websites ssl: %v", err)
	}
	site, err := store.GetWebsite(ctx, "local", website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if site.SSL != (types.WebsiteSSL{}) {
		t.Fatalf("website ssl = %#v, want cleared", site.SSL)
	}
	otherSite, err := store.GetWebsite(ctx, "local", other.ID)
	if err != nil {
		t.Fatalf("get other website: %v", err)
	}
	if otherSite.SSL != (types.WebsiteSSL{}) {
		t.Fatalf("other website ssl = %#v, want untouched", otherSite.SSL)
	}
}

func TestCreateLocalAgentTaskAndCancel(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	// 节点不存在时拒绝。
	if _, err := store.CreateLocalAgentTask(ctx, AgentTaskParams{
		NodeID: "missing", Type: types.AgentTaskSSLIssue, Method: types.SSLTaskMethod(types.SSLOpIssue, "example.test"),
	}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing node error = %v", err)
	}

	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	// 待审批节点拒绝。
	pending := testNode()
	pending.ID, pending.Status = "pending-node", "pending"
	if err := store.SaveNode(ctx, pending); err != nil {
		t.Fatalf("save pending node: %v", err)
	}
	if _, err := store.CreateLocalAgentTask(ctx, AgentTaskParams{
		NodeID: pending.ID, Type: types.AgentTaskSSLIssue,
	}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("pending node error = %v", err)
	}

	task, err := store.CreateLocalAgentTask(ctx, AgentTaskParams{
		NodeID: "local", Type: types.AgentTaskSSLIssue,
		Method: types.SSLTaskMethod(types.SSLOpIssue, "example.test"), Payload: "{}",
	})
	if err != nil {
		t.Fatalf("create local task: %v", err)
	}
	if task.Status != "queued" || task.ID == "" {
		t.Fatalf("task = %#v", task)
	}

	// 本机执行入口：queued -> running；重复启动返回 false。
	started, err := store.StartLocalAgentTask(ctx, "local", task.ID)
	if err != nil || !started {
		t.Fatalf("start local task = %v, %v", started, err)
	}
	running, err := store.GetAgentTask(ctx, "local", task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if running.Status != "running" || running.StartedAt == nil {
		t.Fatalf("started task = %#v", running)
	}
	if started, err = store.StartLocalAgentTask(ctx, "local", task.ID); err != nil || started {
		t.Fatalf("restart running task = %v, %v", started, err)
	}

	// 已领取的任务不能走排队取消。
	if _, err := store.ClaimAgentTask(ctx, "local"); err != nil {
		t.Fatalf("claim task: %v", err)
	}
	cancelled, err := store.CancelQueuedAgentTask(ctx, "local", task.ID)
	if err != nil {
		t.Fatalf("cancel running task: %v", err)
	}
	if cancelled {
		t.Fatalf("running task was cancelled")
	}

	// 排队中的任务取消后转为 failed，错误信息为「已取消」。
	second, err := store.CreateLocalAgentTask(ctx, AgentTaskParams{
		NodeID: "local", Type: types.AgentTaskSSLDelete,
		Method: types.SSLTaskMethod(types.SSLOpDelete, "example.test"),
	})
	if err != nil {
		t.Fatalf("create second task: %v", err)
	}
	cancelled, err = store.CancelQueuedAgentTask(ctx, "local", second.ID)
	if err != nil || !cancelled {
		t.Fatalf("cancel queued task = %v, %v", cancelled, err)
	}
	// 已取消的任务不能启动执行。
	if started, err = store.StartLocalAgentTask(ctx, "local", second.ID); err != nil || started {
		t.Fatalf("start cancelled task = %v, %v", started, err)
	}
	got, err := store.GetAgentTask(ctx, "local", second.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if got.Status != "failed" || got.Error != "已取消" || got.FinishedAt == nil {
		t.Fatalf("cancelled task = %#v", got)
	}
}

func TestSSLCertAttachesLatestTask(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save node: %v", err)
	}
	cert := testSSLCert("local", "example.test")
	if err := store.CreateSSLCertificate(ctx, cert); err != nil {
		t.Fatalf("create cert: %v", err)
	}
	other := testSSLCert("local", "other.test")
	other.ID = "cert_other"
	if err := store.CreateSSLCertificate(ctx, other); err != nil {
		t.Fatalf("create other cert: %v", err)
	}

	// 没有任务时 TaskID 为空。
	got, err := store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil || got.TaskID != "" {
		t.Fatalf("cert without task = %#v, err = %v", got, err)
	}

	task := startSSLTask(t, store, "local", types.AgentTaskSSLIssue,
		types.SSLTaskMethod(types.SSLOpIssue, cert.Domain),
		types.SSLIssuePayload{CertificateID: cert.ID, Domain: cert.Domain}, "queued", "")

	got, err = store.GetSSLCertificate(ctx, "local", cert.ID)
	if err != nil {
		t.Fatalf("get cert: %v", err)
	}
	if got.TaskID != task.ID {
		t.Errorf("task id = %q, want %q", got.TaskID, task.ID)
	}
	// 其他域名的证书不受影响。
	gotOther, err := store.GetSSLCertificate(ctx, "local", other.ID)
	if err != nil || gotOther.TaskID != "" {
		t.Fatalf("other cert = %#v, err = %v", gotOther, err)
	}
	// 列表也附带任务 ID。
	certs, err := store.ListSSLCertificates(ctx, "local")
	if err != nil {
		t.Fatalf("list certs: %v", err)
	}
	byID := map[string]string{}
	for _, item := range certs {
		byID[item.ID] = item.TaskID
	}
	if byID[cert.ID] != task.ID || byID[other.ID] != "" {
		t.Fatalf("list task ids = %#v", byID)
	}

	var count int64
	if err := store.CountSSLCertificates(ctx, "local", &count); err != nil || count != 2 {
		t.Fatalf("count = %d, err = %v", count, err)
	}
}

func mustMarshal(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return data
}
