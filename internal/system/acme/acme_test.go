//go:build linux

package acme

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"
)

// fakeCommand 记录一次外部命令调用。
type fakeCommand struct {
	name string
	args []string
}

// newAcmeTestManager 创建带假 acme.sh 可执行文件的临时 home，返回注入了
// 记录用 Runner/ShRunner 的管理器；runner 为 nil 时所有命令返回成功。
func newAcmeTestManager(t *testing.T, runner func(cmd fakeCommand) ([]byte, error)) (AcmeManager, *[]fakeCommand, *[]string) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "acme.sh"), []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write acme.sh: %v", err)
	}
	calls := &[]fakeCommand{}
	scripts := &[]string{}
	m := AcmeManager{
		Home: home,
		Runner: func(_ context.Context, name string, args ...string) ([]byte, error) {
			cmd := fakeCommand{name: name, args: args}
			*calls = append(*calls, cmd)
			if runner != nil {
				return runner(cmd)
			}
			return []byte("ok\n"), nil
		},
		ShRunner: func(_ context.Context, _ []string, script string) ([]byte, error) {
			*scripts = append(*scripts, script)
			return []byte("ok\n"), nil
		},
	}
	return m, calls, scripts
}

// hasSubsequence 判断 args 中是否依次出现 want 的连续子序列。
func hasSubsequence(args []string, want ...string) bool {
	for i := 0; i+len(want) <= len(args); i++ {
		matched := true
		for j, value := range want {
			if args[i+j] != value {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func findCall(calls []fakeCommand, arg string) *fakeCommand {
	for i := range calls {
		for _, value := range calls[i].args {
			if value == arg {
				return &calls[i]
			}
		}
	}
	return nil
}

// findLastCall 返回最后一次包含指定参数的调用。
func findLastCall(calls []fakeCommand, arg string) *fakeCommand {
	for i := len(calls) - 1; i >= 0; i-- {
		for _, value := range calls[i].args {
			if value == arg {
				return &calls[i]
			}
		}
	}
	return nil
}

func TestIssueCertificateHTTPAutoCommand(t *testing.T) {
	m, calls, _ := newAcmeTestManager(t, nil)
	home := m.Home
	webroot := filepath.Join(t.TempDir(), "challenge")
	var output strings.Builder
	payload := types.SSLIssuePayload{
		Domain: "example.test", AltDomains: []string{"www.example.test", " "},
		KeyType: types.SSLKeyTypeECC, CA: types.AcmeCALetsEncrypt, Email: "admin@example.test",
		ValidationMode: types.SSLValidationHTTPAuto, Webroot: webroot,
	}

	certDir, records, err := m.IssueCertificate(context.Background(), payload, func(s string) { output.WriteString(s) })
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if records != nil {
		t.Fatalf("records = %#v, want nil", records)
	}
	if certDir != filepath.Join(home, "example.test_ecc") {
		t.Fatalf("cert dir = %q", certDir)
	}
	if _, err := os.Stat(webroot); err != nil {
		t.Fatalf("webroot not created: %v", err)
	}

	issue := findCall(*calls, "--issue")
	if issue == nil {
		t.Fatalf("no --issue call in %#v", *calls)
	}
	for _, want := range [][]string{
		{"--home", home},
		{"--server", types.AcmeServerLetsEncrypt},
		{"-m", "admin@example.test"},
		{"-d", "example.test"},
		{"-d", "www.example.test"},
		{"--keylength", "ec-256"},
		{"--webroot", webroot},
	} {
		if !hasSubsequence(issue.args, want...) {
			t.Errorf("issue args %v missing %v", issue.args, want)
		}
	}
	// 空白附加域名被过滤，只保留两个 -d。
	dCount := 0
	for _, arg := range issue.args {
		if arg == "-d" {
			dCount++
		}
	}
	if dCount != 2 {
		t.Errorf("issue args %v, want exactly 2 -d flags", issue.args)
	}

	install := findCall(*calls, "--install-cert")
	if install == nil {
		t.Fatalf("no --install-cert call in %#v", *calls)
	}
	for _, want := range [][]string{
		{"-d", "example.test"},
		{"--ecc"},
		{"--fullchain-file", filepath.Join(home, "example.test_ecc", "fullchain.cer")},
		{"--key-file", filepath.Join(home, "example.test_ecc", "example.test.key")},
		{"--reloadcmd", "nginx -s reload"},
	} {
		if !hasSubsequence(install.args, want...) {
			t.Errorf("install args %v missing %v", install.args, want)
		}
	}
}

func TestIssueCertificateRSANoECCFlags(t *testing.T) {
	m, calls, _ := newAcmeTestManager(t, nil)
	payload := types.SSLIssuePayload{
		Domain: "rsa.test", KeyType: types.SSLKeyTypeRSA,
		ValidationMode: types.SSLValidationStandalone, StandalonePort: 8080,
	}
	certDir, _, err := m.IssueCertificate(context.Background(), payload, nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if certDir != filepath.Join(m.Home, "rsa.test") {
		t.Fatalf("cert dir = %q", certDir)
	}
	issue := findCall(*calls, "--issue")
	if !hasSubsequence(issue.args, "--standalone", "--httpport", "8080") {
		t.Errorf("issue args = %v", issue.args)
	}
	if !hasSubsequence(issue.args, "--keylength", "2048") {
		t.Errorf("issue args = %v", issue.args)
	}
	install := findCall(*calls, "--install-cert")
	for _, arg := range install.args {
		if arg == "--ecc" {
			t.Errorf("rsa cert installed with --ecc: %v", install.args)
		}
	}
}

func TestIssueCertificateStandaloneDefaultPort(t *testing.T) {
	m, calls, _ := newAcmeTestManager(t, nil)
	payload := types.SSLIssuePayload{
		Domain: "sa.test", ValidationMode: types.SSLValidationStandalone, StandalonePort: 80,
	}
	if _, _, err := m.IssueCertificate(context.Background(), payload, nil); err != nil {
		t.Fatalf("issue: %v", err)
	}
	issue := findCall(*calls, "--issue")
	if !hasSubsequence(issue.args, "--standalone") {
		t.Fatalf("issue args = %v", issue.args)
	}
	for _, arg := range issue.args {
		if arg == "--httpport" {
			t.Fatalf("default port should not add --httpport: %v", issue.args)
		}
	}
}

func TestIssueCertificateWebrootRequired(t *testing.T) {
	m, _, _ := newAcmeTestManager(t, nil)
	payload := types.SSLIssuePayload{Domain: "wr.test", ValidationMode: types.SSLValidationWebroot}
	_, _, err := m.IssueCertificate(context.Background(), payload, nil)
	if err == nil || !strings.Contains(err.Error(), "webroot") {
		t.Fatalf("error = %v, want webroot required", err)
	}

	payload.ValidationMode = "ftp"
	if _, _, err := m.IssueCertificate(context.Background(), payload, nil); err == nil {
		t.Fatalf("unknown validation mode accepted")
	}
}

func TestIssueCertificateDNSAutoUsesEnvScript(t *testing.T) {
	m, calls, scripts := newAcmeTestManager(t, nil)
	payload := types.SSLIssuePayload{
		Domain: "dns.test", ValidationMode: types.SSLValidationDNS,
		DNSMode: types.SSLDNSModeAuto, DNSProvider: "dns_ali",
		DNSEnv:         map[string]string{"Ali_Secret": "sec'ret", "Ali_Key": "keyid"},
		ChallengeAlias: "acme.example.com",
	}
	certDir, _, err := m.IssueCertificate(context.Background(), payload, nil)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	if certDir == "" {
		t.Fatalf("cert dir empty")
	}
	// 带环境变量时走 shell 脚本，凭据按 key 排序并 shell 引用。
	if len(*scripts) != 1 {
		t.Fatalf("scripts = %#v, want one", *scripts)
	}
	script := (*scripts)[0]
	if !strings.HasPrefix(script, "env ") {
		t.Errorf("script = %q", script)
	}
	if !strings.Contains(script, "Ali_Key=keyid") || !strings.Contains(script, `'Ali_Secret=sec'\''ret'`) {
		t.Errorf("script missing quoted env: %q", script)
	}
	if !strings.Contains(script, "--dns dns_ali") {
		t.Errorf("script missing dns provider: %q", script)
	}
	if !strings.Contains(script, "--challenge-alias acme.example.com") {
		t.Errorf("script missing challenge alias: %q", script)
	}
	// --issue 本体走 shell 脚本；只有 --install-cert 仍通过直接命令执行。
	if findCall(*calls, "--issue") != nil {
		t.Errorf("issue should run via env script: %#v", *calls)
	}
	if findCall(*calls, "--install-cert") == nil {
		t.Errorf("install-cert call missing: %#v", *calls)
	}

	// 缺少服务商时报错。
	payload.DNSProvider = ""
	if _, _, err := m.IssueCertificate(context.Background(), payload, nil); err == nil {
		t.Fatalf("dns auto without provider accepted")
	}
}

func TestIssueCertificateDNSManualPhases(t *testing.T) {
	acmeOutput := `[Wed Nov  5 10:00:00 UTC 2026] Domain: '_acme-challenge.manual.test'
[Wed Nov  5 10:00:00 UTC 2026] TXT value: 'token-abc-123'
[Wed Nov  5 10:00:00 UTC 2026] Please add the TXT records to your DNS provider.
`
	m, calls, _ := newAcmeTestManager(t, func(cmd fakeCommand) ([]byte, error) {
		if findCall([]fakeCommand{cmd}, "--issue") != nil {
			return []byte(acmeOutput), nil
		}
		return []byte("ok\n"), nil
	})

	// 第一阶段：只输出 TXT 记录，不登记部署路径。
	payload := types.SSLIssuePayload{
		Domain: "manual.test", ValidationMode: types.SSLValidationDNS, DNSMode: types.SSLDNSModeManual,
	}
	certDir, records, err := m.IssueCertificate(context.Background(), payload, nil)
	if err != nil {
		t.Fatalf("phase one: %v", err)
	}
	if certDir != "" {
		t.Errorf("phase one cert dir = %q, want empty", certDir)
	}
	if len(records) != 1 || records[0].Domain != "_acme-challenge.manual.test" || records[0].Value != "token-abc-123" {
		t.Fatalf("records = %#v", records)
	}
	if findCall(*calls, "--install-cert") != nil {
		t.Errorf("phase one should not install cert: %#v", *calls)
	}

	// 输出解析不到 TXT 时保留尾部原文供页面展示。
	m2, _, _ := newAcmeTestManager(t, func(fakeCommand) ([]byte, error) {
		return []byte("some unexpected failure text\n"), nil
	})
	_, records, err = m2.IssueCertificate(context.Background(), payload, nil)
	if err != nil {
		t.Fatalf("phase one fallback: %v", err)
	}
	if len(records) != 1 || records[0].Domain != "_acme-challenge.manual.test" ||
		!strings.Contains(records[0].Value, "unexpected failure") {
		t.Fatalf("fallback records = %#v", records)
	}

	// 第二阶段：--renew --force 继续完成签发。
	payload.ManualContinue = true
	certDir, records, err = m.IssueCertificate(context.Background(), payload, nil)
	if err != nil {
		t.Fatalf("phase two: %v", err)
	}
	if records != nil {
		t.Errorf("phase two records = %#v", records)
	}
	if certDir != filepath.Join(m.Home, "manual.test_ecc") {
		t.Errorf("phase two cert dir = %q", certDir)
	}
	issue := findLastCall(*calls, "--issue")
	if !hasSubsequence(issue.args, "--dns", "--yes-I-know-dns-manual-mode-enough-go-ahead-please") ||
		!hasSubsequence(issue.args, "--renew", "--force") {
		t.Fatalf("phase two args = %v", issue.args)
	}
}

func TestIssueCertificateRunnerFailure(t *testing.T) {
	m, _, _ := newAcmeTestManager(t, func(cmd fakeCommand) ([]byte, error) {
		return []byte("acme: challenge type http-01 failed\n"), errors.New("exit status 1")
	})
	payload := types.SSLIssuePayload{Domain: "err.test", ValidationMode: types.SSLValidationStandalone}
	_, _, err := m.IssueCertificate(context.Background(), payload, nil)
	if err == nil || !strings.Contains(err.Error(), "challenge type http-01 failed") {
		t.Fatalf("error = %v, want command output included", err)
	}
}

func TestIssueCertificateWithoutInstall(t *testing.T) {
	// Home 下没有 acme.sh 时拒绝执行。
	empty := AcmeManager{Home: filepath.Join(t.TempDir(), "missing")}
	payload := types.SSLIssuePayload{Domain: "x.test", ValidationMode: types.SSLValidationStandalone}
	if _, _, err := empty.IssueCertificate(context.Background(), payload, nil); err == nil {
		t.Fatalf("missing acme.sh accepted")
	}
}

func TestRenewRevokeRemoveCommands(t *testing.T) {
	m, calls, scripts := newAcmeTestManager(t, nil)
	ctx := context.Background()

	renew := types.SSLActionPayload{Domain: "example.test", ECC: true, Force: true}
	if err := m.RenewCertificate(ctx, renew, nil); err != nil {
		t.Fatalf("renew: %v", err)
	}
	call := findCall(*calls, "--renew")
	if !hasSubsequence(call.args, "--renew", "-d", "example.test", "--force", "--ecc") {
		t.Errorf("renew args = %v", call.args)
	}

	// 手动 DNS 续期附带手动模式参数并通过环境变量脚本执行。
	manual := types.SSLActionPayload{Domain: "manual.test", DNSMode: types.SSLDNSModeManual,
		DNSEnv: map[string]string{"CF_Token": "tok"}}
	if err := m.RenewCertificate(ctx, manual, nil); err != nil {
		t.Fatalf("manual renew: %v", err)
	}
	if len(*scripts) != 1 || !strings.Contains((*scripts)[0], "--dns --yes-I-know-dns-manual-mode-enough-go-ahead-please") {
		t.Errorf("scripts = %#v", *scripts)
	}

	if err := m.RevokeCertificate(ctx, types.SSLActionPayload{Domain: "example.test", ECC: true}, nil); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	call = findCall(*calls, "--revoke-cert")
	if !hasSubsequence(call.args, "--revoke-cert", "-d", "example.test", "--ecc") {
		t.Errorf("revoke args = %v", call.args)
	}

	// 删除：--remove 后清理证书目录。
	certDir := filepath.Join(m.Home, "example.test_ecc")
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(certDir, "fullchain.cer"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveCertificate(ctx, types.SSLActionPayload{Domain: "example.test", ECC: true}, nil); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(certDir); !os.IsNotExist(err) {
		t.Fatalf("cert dir still exists")
	}
	call = findCall(*calls, "--remove")
	if !hasSubsequence(call.args, "--remove", "-d", "example.test", "--ecc") {
		t.Errorf("remove args = %v", call.args)
	}
}

func TestRemoveCertificateToleratesMissingRecord(t *testing.T) {
	ctx := context.Background()
	// acme.sh 报「not found」时仍然清理目录。
	m, _, _ := newAcmeTestManager(t, func(cmd fakeCommand) ([]byte, error) {
		if findCall([]fakeCommand{cmd}, "--remove") != nil {
			return []byte("Error: Cert record not found\n"), errors.New("exit status 1")
		}
		return []byte("ok\n"), nil
	})
	certDir := filepath.Join(m.Home, "gone.test_ecc")
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := m.RemoveCertificate(ctx, types.SSLActionPayload{Domain: "gone.test", ECC: true}, nil); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := os.Stat(certDir); !os.IsNotExist(err) {
		t.Fatalf("cert dir still exists")
	}

	// 其他错误不吞掉。
	m2, _, _ := newAcmeTestManager(t, func(cmd fakeCommand) ([]byte, error) {
		return []byte("permission denied\n"), errors.New("exit status 1")
	})
	if err := m2.RemoveCertificate(ctx, types.SSLActionPayload{Domain: "gone.test"}, nil); err == nil {
		t.Fatalf("remove error swallowed")
	}
}

func TestUpgradeRenewCheckApplySettings(t *testing.T) {
	m, calls, _ := newAcmeTestManager(t, nil)
	ctx := context.Background()
	home := m.Home

	if err := m.UpgradeAcme(ctx, nil); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	call := findCall(*calls, "--upgrade")
	if !hasSubsequence(call.args, "--home", home, "--upgrade") {
		t.Errorf("upgrade args = %v", call.args)
	}

	if err := m.RenewCheckAcme(ctx, nil); err != nil {
		t.Fatalf("renew check: %v", err)
	}
	if findCall(*calls, "--cron") == nil {
		t.Errorf("no --cron call in %#v", *calls)
	}

	// 设置：先设默认 CA，再注册账户（ZeroSSL 携带 EAB）。
	*calls = (*calls)[:0]
	payload := types.AcmeSettingsPayload{Email: "admin@example.test", CA: types.AcmeCAZeroSSL,
		EABKid: "kid-1", EABHmac: "hmac-1"}
	if err := m.ApplyAcmeSettings(ctx, payload); err != nil {
		t.Fatalf("apply settings: %v", err)
	}
	call = findCall(*calls, "--set-default-ca")
	if !hasSubsequence(call.args, "--set-default-ca", "--server", types.AcmeServerZeroSSL) {
		t.Errorf("set-default-ca args = %v", call.args)
	}
	call = findCall(*calls, "--register-account")
	if !hasSubsequence(call.args, "--register-account", "-m", "admin@example.test",
		"--server", types.AcmeServerZeroSSL, "--eab-kid", "kid-1", "--eab-hmac", "hmac-1") {
		t.Errorf("register args = %v", call.args)
	}

	// 邮箱为空时不注册账户。
	*calls = (*calls)[:0]
	if err := m.ApplyAcmeSettings(ctx, types.AcmeSettingsPayload{CA: types.AcmeCALetsEncrypt}); err != nil {
		t.Fatalf("apply settings without email: %v", err)
	}
	if findCall(*calls, "--register-account") != nil {
		t.Errorf("registered without email: %#v", *calls)
	}
}

func TestInstallAcmeOnlineAndIdempotent(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects offline install path", func(t *testing.T) {
		m, _, _ := newAcmeTestManager(t, nil)
		err := m.InstallAcme(ctx, types.AcmeInstallPayload{InstallPath: types.AcmeInstallOffline}, nil)
		if err == nil || !strings.Contains(err.Error(), "不支持的安装方式") {
			t.Fatalf("error = %v", err)
		}
	})

	t.Run("already installed registers account and cron", func(t *testing.T) {
		m, calls, scripts := newAcmeTestManager(t, nil)
		var output strings.Builder
		payload := types.AcmeInstallPayload{InstallPath: types.AcmeInstallOnline,
			Email: "admin@example.test", CA: types.AcmeCALetsEncrypt}
		if err := m.InstallAcme(ctx, payload, func(s string) { output.WriteString(s) }); err != nil {
			t.Fatalf("install: %v", err)
		}
		if len(*scripts) != 0 {
			t.Errorf("should not re-download when installed: %#v", *scripts)
		}
		if findCall(*calls, "--set-default-ca") == nil || findCall(*calls, "--register-account") == nil {
			t.Errorf("calls = %#v", *calls)
		}
		// 非 root 环境写 cron 失败只记录输出，不中断安装。
		if os.Geteuid() != 0 && !strings.Contains(output.String(), "cron") {
			t.Errorf("output = %q, want cron failure note", output.String())
		}
	})

	t.Run("fresh install downloads then registers", func(t *testing.T) {
		home := t.TempDir() // 没有 acme.sh 文件
		var scripts []string
		m := AcmeManager{
			Home: home,
			Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
				return []byte("ok\n"), nil
			},
			ShRunner: func(_ context.Context, _ []string, script string) ([]byte, error) {
				scripts = append(scripts, script)
				// 模拟安装脚本落盘。
				if err := os.WriteFile(filepath.Join(home, "acme.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
					t.Fatalf("simulate install: %v", err)
				}
				return []byte("installed\n"), nil
			},
		}
		payload := types.AcmeInstallPayload{Email: "admin@example.test"}
		if err := m.InstallAcme(ctx, payload, nil); err != nil {
			t.Fatalf("install: %v", err)
		}
		if len(scripts) != 1 || !strings.Contains(scripts[0], "curl -sSL https://get.acme.sh") ||
			!strings.Contains(scripts[0], "email=admin@example.test") {
			t.Fatalf("scripts = %#v", scripts)
		}
	})
}

func TestResolveCertDir(t *testing.T) {
	m, _, _ := newAcmeTestManager(t, nil)
	home := m.Home

	// 都不存在时按密钥类型推测。
	if got, err := m.ResolveCertDir(home, "new.test", types.SSLKeyTypeECC); err != nil || got != filepath.Join(home, "new.test_ecc") {
		t.Fatalf("ecc guess = %q, %v", got, err)
	}
	if got, err := m.ResolveCertDir(home, "new.test", types.SSLKeyTypeRSA); err != nil || got != filepath.Join(home, "new.test") {
		t.Fatalf("rsa guess = %q, %v", got, err)
	}

	// 实际存在的目录优先（推测 ecc 但磁盘上只有 rsa 目录）。
	if err := os.MkdirAll(filepath.Join(home, "exist.test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := m.ResolveCertDir(home, "exist.test", types.SSLKeyTypeECC); err != nil || got != filepath.Join(home, "exist.test") {
		t.Fatalf("existing dir = %q, %v", got, err)
	}

	// 泛域名目录名转义。
	if got, _ := m.ResolveCertDir(home, "*.wild.test", types.SSLKeyTypeECC); got != filepath.Join(home, "_.wild.test_ecc") {
		t.Fatalf("wildcard dir = %q", got)
	}
}

func TestInstallCertificateKeyGlobFallback(t *testing.T) {
	m, calls, _ := newAcmeTestManager(t, nil)
	home := m.Home
	certDir := filepath.Join(home, "_.wild.test_ecc")
	if err := os.MkdirAll(certDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// 目录内只有一个 .key 文件且文件名与推测不一致时按 glob 兜底。
	if err := os.WriteFile(filepath.Join(certDir, "wild.key"), []byte("k"), 0o600); err != nil {
		t.Fatal(err)
	}
	payload := types.SSLIssuePayload{Domain: "*.wild.test", ValidationMode: types.SSLValidationDNS,
		DNSMode: types.SSLDNSModeAuto, DNSProvider: "dns_cf"}
	if _, _, err := m.IssueCertificate(context.Background(), payload, nil); err != nil {
		t.Fatalf("issue: %v", err)
	}
	install := findCall(*calls, "--install-cert")
	if !hasSubsequence(install.args, "--key-file", filepath.Join(certDir, "wild.key")) {
		t.Fatalf("install args = %v", install.args)
	}
}

func TestParseAcmeChallengeRecords(t *testing.T) {
	output := `[Wed] Domain: '_acme-challenge.example.test'
[Wed] TXT value: 'token-one'
[Wed] Domain: '_acme-challenge.www.example.test'
[Wed] TXT value: 'token-two'
`
	records := parseAcmeChallengeRecords(output)
	want := []types.SSLChallengeRecord{
		{Domain: "_acme-challenge.example.test", Value: "token-one"},
		{Domain: "_acme-challenge.www.example.test", Value: "token-two"},
	}
	if len(records) != len(want) {
		t.Fatalf("records = %#v", records)
	}
	for i := range want {
		if records[i] != want[i] {
			t.Fatalf("records[%d] = %#v, want %#v", i, records[i], want[i])
		}
	}

	if got := parseAcmeChallengeRecords("no records here\n"); got != nil {
		t.Fatalf("records = %#v, want nil", got)
	}
	// TXT 值没有 domain 前导行时被忽略。
	if got := parseAcmeChallengeRecords("TXT value: 'orphan'\n"); got != nil {
		t.Fatalf("orphan records = %#v", got)
	}
}

func TestTailOutput(t *testing.T) {
	if got := tailOutput("a\nb\n", 100); got != "a\nb" {
		t.Errorf("tail = %q", got)
	}
	lines := make([]string, 0, 20)
	for i := 0; i < 20; i++ {
		lines = append(lines, fmt.Sprintf("line-%02d", i))
	}
	got := tailOutput(strings.Join(lines, "\n"), 1000)
	if !strings.HasPrefix(got, "line-08") || !strings.HasSuffix(got, "line-19") {
		t.Errorf("tail = %q, want last 12 lines", got)
	}
	got = tailOutput(strings.Join(lines, "\n"), 10)
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "line-19") || len([]rune(got)) != 11 {
		t.Errorf("truncated tail = %q", got)
	}
}

func TestAcmeEnvList(t *testing.T) {
	if got := acmeEnvList(nil); got != nil {
		t.Errorf("nil env = %#v", got)
	}
	got := acmeEnvList(map[string]string{"B": "2", "A": "1", "C": "3"})
	want := []string{"A=1", "B=2", "C=3"}
	if len(got) != 3 {
		t.Fatalf("env = %#v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("env = %#v, want sorted %#v", got, want)
		}
	}
}

func TestParseAcmeAccountConf(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "account.conf")
	content := `# comment
ACCOUNT_EMAIL='admin@example.test'
ACCOUNT_CA_SERVER='` + types.AcmeServerLetsEncrypt + `'
`
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	email, caServer := parseAcmeAccountConf(path)
	if email != "admin@example.test" || caServer != types.AcmeServerLetsEncrypt {
		t.Fatalf("email = %q, ca = %q", email, caServer)
	}

	// 文件不存在时返回空。
	email, caServer = parseAcmeAccountConf(filepath.Join(dir, "missing.conf"))
	if email != "" || caServer != "" {
		t.Fatalf("missing conf = %q %q", email, caServer)
	}
}

func TestDetectAcme(t *testing.T) {
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, "acme.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	content := "ACCOUNT_EMAIL='admin@example.test'\nACCOUNT_CA_SERVER='" + types.AcmeServerLetsEncrypt + "'\n"
	if err := os.WriteFile(filepath.Join(home, "account.conf"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	m := AcmeManager{
		Home: home,
		Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) > 0 && args[0] == "--version" {
				return []byte("https://get.acme.sh\nv3.0.7\n"), nil
			}
			return nil, errors.New("unexpected")
		},
	}

	status := m.DetectAcme()
	if !status.Installed || status.Home != home {
		t.Fatalf("status = %#v", status)
	}
	if status.Version != "v3.0.7" {
		t.Errorf("version = %q", status.Version)
	}
	if status.Email != "admin@example.test" || status.CA != types.AcmeCALetsEncrypt || status.CAName != "Let's Encrypt" {
		t.Errorf("account = %#v", status)
	}

	// account.conf 未设置 CA 时按 acme.sh 3.x 默认 ZeroSSL。
	if err := os.WriteFile(filepath.Join(home, "account.conf"), []byte("ACCOUNT_EMAIL='a@b.c'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	status = m.DetectAcme()
	if status.CA != types.AcmeCAZeroSSL || status.CAName != "ZeroSSL" {
		t.Fatalf("default ca = %#v", status)
	}

	// home 中没有 acme.sh 且 PATH 中也没有时视为未安装。
	if os.Geteuid() != 0 {
		empty := AcmeManager{Home: t.TempDir()}
		t.Setenv("HOME", t.TempDir())
		t.Setenv("PATH", t.TempDir())
		if got := empty.DetectAcme(); got.Installed {
			t.Fatalf("status = %#v, want not installed", got)
		}
	}
}

func writeTestCertificate(t *testing.T, dir string, keyType string) (*x509.Certificate, []byte) {
	t.Helper()
	notBefore := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	notAfter := notBefore.Add(90 * 24 * time.Hour)
	template := x509.Certificate{
		SerialNumber: big.NewInt(0x030201),
		Subject:      pkix.Name{CommonName: "Test CA", Organization: []string{"Test Org"}},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		DNSNames:     []string{"example.test", "www.example.test"},
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
	}
	var der []byte
	var err error
	if keyType == types.SSLKeyTypeRSA {
		key, keyErr := rsa.GenerateKey(rand.Reader, 2048)
		if keyErr != nil {
			t.Fatalf("generate rsa key: %v", keyErr)
		}
		der, err = x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	} else {
		key, keyErr := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if keyErr != nil {
			t.Fatalf("generate ecdsa key: %v", keyErr)
		}
		der, err = x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	}
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fullchain.cer"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("parse generated certificate: %v", err)
	}
	return parsed, pemBytes
}

func TestParseCertificateFilesECC(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "example.test_ecc")
	cert, pemBytes := writeTestCertificate(t, dir, types.SSLKeyTypeECC)
	if err := os.WriteFile(filepath.Join(dir, "example.test.key"), []byte("private-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ca.cer"), []byte("ca"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 终端实体证书（<域名>.cer）也进入列表，供页面查看与下载。
	if err := os.WriteFile(filepath.Join(dir, "example.test.cer"), pemBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	// 无关文件不进入列表。
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	status, err := ParseCertificateFiles(dir)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !status.Found || status.CertDir != dir {
		t.Fatalf("status = %#v", status)
	}
	if status.NotBefore == nil || !status.NotBefore.Equal(cert.NotBefore) ||
		status.NotAfter == nil || !status.NotAfter.Equal(cert.NotAfter) {
		t.Errorf("validity = %v ~ %v, want %v ~ %v", status.NotBefore, status.NotAfter, cert.NotBefore, cert.NotAfter)
	}
	if status.Serial != "03:02:01" {
		t.Errorf("serial = %q", status.Serial)
	}
	if status.Issuer != "Test Org · Test CA" {
		t.Errorf("issuer = %q", status.Issuer)
	}
	if status.KeyType != types.SSLKeyTypeECC {
		t.Errorf("key type = %q", status.KeyType)
	}
	if !strings.HasPrefix(status.PublicKeyAlgo, "ECDSA P-256") {
		t.Errorf("public key algo = %q", status.PublicKeyAlgo)
	}
	if len(status.AltDomains) != 1 || status.AltDomains[0] != "www.example.test" {
		t.Errorf("alt domains = %#v", status.AltDomains)
	}
	// 指纹是 DER 的 SHA-256。
	if status.Fingerprint == "" || len(strings.Split(status.Fingerprint, ":")) != 32 {
		t.Errorf("fingerprint = %q", status.Fingerprint)
	}
	wantFiles := map[string]int64{
		"ca.cer": 2, "example.test.cer": int64(len(pemBytes)),
		"example.test.key": int64(len("private-key")), "fullchain.cer": int64(len(pemBytes)),
	}
	if len(status.Files) != len(wantFiles) {
		t.Fatalf("files = %#v", status.Files)
	}
	for _, file := range status.Files {
		want, ok := wantFiles[file.Name]
		if !ok {
			t.Fatalf("unexpected file %#v", file)
		}
		if file.Size != want || file.Path != filepath.Join(dir, file.Name) {
			t.Fatalf("file = %#v, want size %d", file, want)
		}
	}
	// 按文件名排序，fullchain.cer 不重复登记。
	if status.Files[0].Name != "ca.cer" || status.Files[1].Name != "example.test.cer" ||
		status.Files[2].Name != "example.test.key" || status.Files[3].Name != "fullchain.cer" {
		t.Fatalf("files order = %#v", status.Files)
	}
}

func TestParseCertificateFilesRSAAndErrors(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "rsa.test")
	_, _ = writeTestCertificate(t, dir, types.SSLKeyTypeRSA)
	status, err := ParseCertificateFiles(dir)
	if err != nil {
		t.Fatalf("parse rsa: %v", err)
	}
	if status.KeyType != types.SSLKeyTypeRSA {
		t.Errorf("key type = %q", status.KeyType)
	}
	if !strings.HasPrefix(status.PublicKeyAlgo, "RSA 2048") {
		t.Errorf("public key algo = %q", status.PublicKeyAlgo)
	}

	// 目录不存在 / 文件不是 PEM。
	if _, err := ParseCertificateFiles(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Errorf("missing dir accepted")
	}
	bad := t.TempDir()
	if err := os.WriteFile(filepath.Join(bad, "fullchain.cer"), []byte("not a pem"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCertificateFiles(bad); err == nil || !strings.Contains(err.Error(), "PEM") {
		t.Errorf("bad pem error = %v", err)
	}
}
