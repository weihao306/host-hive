//go:build linux

package website

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

func sslTestSite(domain string) types.Website {
	site := testSite(domain)
	site.SSL = types.WebsiteSSL{
		Enabled:  true,
		CertID:   "cert_01",
		CertPath: "/root/.acme.sh/" + domain + "_ecc/fullchain.cer",
		KeyPath:  "/root/.acme.sh/" + domain + "_ecc/" + domain + ".key",
	}
	return site
}

func TestRenderWebsiteSSLSegment(t *testing.T) {
	content, err := RenderWebsite(sslTestSite("secure.test"))
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	rendered := string(content)
	for _, want := range []string{
		"listen 443 ssl;",
		"listen [::]:443 ssl;",
		"http2 on;",
		"ssl_certificate /root/.acme.sh/secure.test_ecc/fullchain.cer;",
		"ssl_certificate_key /root/.acme.sh/secure.test_ecc/secure.test.key;",
		"ssl_protocols TLSv1.2 TLSv1.3;",
		"proxy_set_header X-Forwarded-Proto $scheme;",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("rendered config missing %q:\n%s", want, rendered)
		}
	}

	// 未部署证书的站点不输出 443 配置。
	plain, err := RenderWebsite(testSite("plain.test"))
	if err != nil {
		t.Fatalf("render plain: %v", err)
	}
	for _, banned := range []string{"listen 443", "ssl_certificate"} {
		if strings.Contains(string(plain), banned) {
			t.Errorf("plain config contains %q:\n%s", banned, plain)
		}
	}
}

func TestRenderWebsiteSSLRequiresPaths(t *testing.T) {
	site := testSite("missing-paths.test")
	site.SSL = types.WebsiteSSL{Enabled: true}
	if _, err := RenderWebsite(site); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("error = %v, want https paths required", err)
	}

	site.SSL = types.WebsiteSSL{Enabled: true, CertPath: "/a/b/cer", KeyPath: ""}
	if _, err := RenderWebsite(site); err == nil {
		t.Fatalf("missing key path accepted")
	}
}

func TestRenderWebsiteChallengeRoot(t *testing.T) {
	site := testSite("acme.test")
	site.ChallengeRoot = "/var/www/acme-challenge"
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	rendered := string(content)
	if !strings.Contains(rendered, "location ^~ /.well-known/acme-challenge/ {") {
		t.Errorf("missing challenge location:\n%s", rendered)
	}
	if !strings.Contains(rendered, "root /var/www/acme-challenge;") {
		t.Errorf("missing challenge root:\n%s", rendered)
	}
	// 挑战 location 排在代理 location 之前，保证验证请求不走反代。
	if strings.Index(rendered, "acme-challenge") > strings.Index(rendered, "location / {") {
		t.Errorf("challenge location should precede proxy location:\n%s", rendered)
	}

	// 无挑战目录的站点不输出该 location。
	plain, err := RenderWebsite(testSite("plain2.test"))
	if err != nil {
		t.Fatalf("render plain: %v", err)
	}
	if strings.Contains(string(plain), "acme-challenge") {
		t.Errorf("plain config contains challenge location:\n%s", plain)
	}
}

func TestValidateWebsiteSSLAndChallengePaths(t *testing.T) {
	site := sslTestSite("valid.test")
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("valid site: %v", err)
	}

	// 证书与私钥路径必须是绝对路径且不穿越。
	for _, mutation := range []func(*types.Website){
		func(s *types.Website) { s.SSL.CertPath = "relative/fullchain.cer" },
		func(s *types.Website) { s.SSL.KeyPath = "/root/.acme.sh/../etc/shadow" },
	} {
		invalid := sslTestSite("invalid.test")
		mutation(&invalid)
		if err := ValidateWebsite(invalid); err == nil {
			t.Errorf("invalid ssl paths accepted: %v", invalid.SSL)
		}
	}

	// 挑战目录同样限制为绝对路径。
	invalid := testSite("invalid2.test")
	invalid.ChallengeRoot = "../escape"
	if err := ValidateWebsite(invalid); err == nil {
		t.Fatalf("relative challenge root accepted")
	}
}

func TestApplyWritesSSLConfigFile(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	site := sslTestSite("applied.test")
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "host-hive-applied.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "listen 443 ssl;") {
		t.Fatalf("config missing ssl segment:\n%s", content)
	}
}

func TestApplyRejectsInvalidSSL(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	site := sslTestSite("badssl.test")
	site.SSL.CertPath = "relative/fullchain.cer"
	err := m.Apply(context.Background(), []types.Website{site})
	if err == nil || !strings.Contains(err.Error(), "证书") {
		t.Fatalf("error = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "host-hive-badssl.test.conf")); !os.IsNotExist(statErr) {
		t.Fatalf("config file should not exist")
	}
}
