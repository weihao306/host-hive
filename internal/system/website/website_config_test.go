//go:build linux

package website

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

func TestNormalizeWebsiteConfig(t *testing.T) {
	tests := []struct {
		name    string
		content string
		want    string
		wantErr bool
	}{
		{name: "empty resets to generated", content: "   \n\t ", want: ""},
		{name: "crlf becomes lf", content: "server {\r\n}\r\n", want: "server {\n}\n"},
		{name: "trailing newline added", content: "server {}", want: "server {}\n"},
		{name: "surrounding blank lines trimmed", content: "\n\nserver {}\n\n\n", want: "server {}\n"},
		{name: "nul rejected", content: "server {}\x00", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NormalizeWebsiteConfig(tt.content)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("NormalizeWebsiteConfig(%q) error = nil", tt.content)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeWebsiteConfig(%q) error = %v", tt.content, err)
			}
			if got != tt.want {
				t.Fatalf("NormalizeWebsiteConfig(%q) = %q, want %q", tt.content, got, tt.want)
			}
		})
	}

	if _, err := NormalizeWebsiteConfig(strings.Repeat("a", maxWebsiteCustomConfigBytes+1)); !errors.Is(err, ErrWebsiteConfigTooLarge) {
		t.Fatalf("oversized config error = %v", err)
	}
	if _, err := NormalizeWebsiteConfig(strings.Repeat("a", maxWebsiteCustomConfigBytes)); err != nil {
		t.Fatalf("config at limit error = %v", err)
	}
}

// TestRenderWebsiteUsesCustomConfig 验证自定义配置原样写入，且不需要解析默认日志目录。
func TestRenderWebsiteUsesCustomConfig(t *testing.T) {
	website := testSite("custom.test")
	website.CustomConfig = "server {\r\n    listen 8080;\r\n}\r\n"
	// 启用记录日志但留空路径：自动生成会报错，自定义配置不受影响。
	website.LogEnabled = true

	content, err := RenderWebsite(website)
	if err != nil {
		t.Fatalf("RenderWebsite: %v", err)
	}
	if string(content) != "server {\n    listen 8080;\n}\n" {
		t.Fatalf("RenderWebsite = %q", content)
	}
	if !HasCustomConfig(website) {
		t.Fatal("HasCustomConfig = false")
	}
	if HasCustomConfig(testSite("plain.test")) {
		t.Fatal("HasCustomConfig for generated site = true")
	}
}

// TestApplyWritesCustomConfigVerbatim 验证 Apply 写入自定义内容，并且不为其解析日志目录。
func TestApplyWritesCustomConfigVerbatim(t *testing.T) {
	dir := t.TempDir()
	var nginxArgs [][]string
	m := WebsiteManager{ConfigDir: dir, Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		nginxArgs = append(nginxArgs, args)
		return nil, nil
	}}
	custom := testSite("custom.test")
	custom.CustomConfig = "server {\n    listen 8080;\n    server_name custom.test;\n}\n"
	custom.LogEnabled = true

	if err := m.Apply(context.Background(), []types.Website{custom}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "host-hive-custom.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != custom.CustomConfig {
		t.Fatalf("config = %q, want %q", content, custom.CustomConfig)
	}
	// 只有 -t 和 reload，没有为解析日志目录执行 nginx -V。
	if len(nginxArgs) != 2 || nginxArgs[0][0] != "-t" || nginxArgs[1][0] != "-s" {
		t.Fatalf("nginx invocations = %v", nginxArgs)
	}
}

// TestApplyConfigTestErrorCarriesOutput 验证 nginx -t 失败时错误中保留 nginx 输出。
func TestApplyConfigTestErrorCarriesOutput(t *testing.T) {
	dir := t.TempDir()
	output := "nginx: [emerg] unknown directive \"foo\" in /etc/nginx/conf.d/host-hive-a.test.conf:3\nnginx: configuration file /etc/nginx/nginx.conf test failed\n"
	m := WebsiteManager{ConfigDir: dir, Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if args[0] == "-t" {
			return []byte(output), errors.New("exit status 1")
		}
		return nil, nil
	}}
	err := m.Apply(context.Background(), []types.Website{testSite("a.test")})
	var testErr *ConfigTestError
	if !errors.As(err, &testErr) {
		t.Fatalf("apply error = %v (%T)", err, err)
	}
	if !strings.Contains(err.Error(), "nginx -t failed") || !strings.Contains(err.Error(), "unknown directive") {
		t.Fatalf("error message = %q", err.Error())
	}
	if got := ParseNginxErrorLine(testErr.Output, "/etc/nginx/conf.d/host-hive-a.test.conf"); got != 3 {
		t.Fatalf("ParseNginxErrorLine = %d, want 3", got)
	}
}

func TestParseNginxErrorLine(t *testing.T) {
	path := "/etc/nginx/conf.d/host-hive-a.test.conf"
	tests := []struct {
		name   string
		output string
		target string
		want   int
	}{
		{name: "matching absolute path", output: `nginx: [emerg] unexpected ";" in ` + path + `:12`, target: path, want: 12},
		{name: "matching basename", output: `nginx: [emerg] unexpected "}" in /other/conf.d/host-hive-a.test.conf:7`, target: path, want: 7},
		{name: "other file ignored", output: `nginx: [emerg] duplicate server in /etc/nginx/conf.d/host-hive-b.test.conf:4`, target: path, want: 0},
		{name: "no line number", output: "nginx: [emerg] bind() failed", target: path, want: 0},
		{name: "empty output", output: "", target: path, want: 0},
		{name: "empty path", output: `nginx: [emerg] unexpected ";" in ` + path + `:12`, target: "", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ParseNginxErrorLine(tt.output, tt.target); got != tt.want {
				t.Fatalf("ParseNginxErrorLine() = %d, want %d", got, tt.want)
			}
		})
	}
}

// TestWebsiteConfigPathAndRead 验证配置文件路径解析与读取，包含文件不存在的情况。
func TestWebsiteConfigPathAndRead(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	if err := m.Apply(context.Background(), []types.Website{testSite("a.test")}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	path, err := m.WebsiteConfigPath(context.Background(), "a.test")
	if err != nil || path != filepath.Join(dir, "host-hive-a.test.conf") {
		t.Fatalf("WebsiteConfigPath = %q, %v", path, err)
	}
	gotPath, content, err := m.ReadWebsiteConfig(context.Background(), "a.test")
	if err != nil || gotPath != path || !strings.Contains(content, "server_name a.test;") {
		t.Fatalf("ReadWebsiteConfig = %q, %q, %v", gotPath, content, err)
	}
	missingPath, _, err := m.ReadWebsiteConfig(context.Background(), "missing.test")
	if !errors.Is(err, os.ErrNotExist) || missingPath != filepath.Join(dir, "host-hive-missing.test.conf") {
		t.Fatalf("missing config = %q, %v", missingPath, err)
	}
	if resolved, err := m.WebsiteConfigDir(context.Background()); err != nil || resolved != dir {
		t.Fatalf("WebsiteConfigDir = %q, %v", resolved, err)
	}
}

func TestPreviewWebsite(t *testing.T) {
	custom := testSite("custom.test")
	custom.CustomConfig = "server { listen 8080; }\r\n"
	got, err := PreviewWebsite(custom, "", "")
	if err != nil || got != "server { listen 8080; }\n" {
		t.Fatalf("PreviewWebsite(custom) = %q, %v", got, err)
	}

	generated := testSite("plain.test")
	got, err = PreviewWebsite(generated, "", "")
	if err != nil || !strings.Contains(got, "proxy_pass http://127.0.0.1:3000;") {
		t.Fatalf("PreviewWebsite(generated) = %q, %v", got, err)
	}

	logged := testSite("log.test")
	logged.LogEnabled = true
	got, err = PreviewWebsite(logged, "/var/log/nginx/", "")
	if err != nil || !strings.Contains(got, "access_log /var/log/nginx/log.test.log;") {
		t.Fatalf("PreviewWebsite(logged) = %q, %v", got, err)
	}
	if _, err := PreviewWebsite(logged, "", ""); err == nil {
		t.Fatal("PreviewWebsite without log dir error = nil")
	}
}

// TestParseProxyTarget 校验从自定义配置内容中解析实际生效的转发地址。
func TestParseProxyTarget(t *testing.T) {
	tests := []struct {
		name       string
		content    string
		targetType string
		target     string
		ok         bool
	}{
		{
			name:       "url target",
			content:    "server {\n    location / {\n        proxy_pass http://127.0.0.1:4000;\n    }\n}\n",
			targetType: types.WebsiteTargetURL, target: "http://127.0.0.1:4000", ok: true,
		},
		{
			name:       "first proxy_pass wins",
			content:    "location /a { proxy_pass http://127.0.0.1:4000; }\nlocation /b { proxy_pass http://127.0.0.1:5000; }\n",
			targetType: types.WebsiteTargetURL, target: "http://127.0.0.1:4000", ok: true,
		},
		{
			name:       "target keeps path",
			content:    "proxy_pass https://internal-api:8443/v1/;\n",
			targetType: types.WebsiteTargetURL, target: "https://internal-api:8443/v1/", ok: true,
		},
		{
			name:       "unix socket",
			content:    "proxy_pass http://unix:/run/app.sock:;\n",
			targetType: types.WebsiteTargetUNIX, target: "/run/app.sock", ok: true,
		},
		{
			name:       "unix socket with uri",
			content:    "proxy_pass http://unix:/run/app.sock:/api;\n",
			targetType: types.WebsiteTargetUNIX, target: "/run/app.sock", ok: true,
		},
		{
			name:       "commented directive ignored",
			content:    "# proxy_pass http://127.0.0.1:3000;\n    proxy_pass http://127.0.0.1:4000;\n",
			targetType: types.WebsiteTargetURL, target: "http://127.0.0.1:4000", ok: true,
		},
		{
			name:       "inline comment ignored",
			content:    "proxy_pass http://127.0.0.1:4000; # 旧地址 proxy_pass http://127.0.0.1:3000;\n",
			targetType: types.WebsiteTargetURL, target: "http://127.0.0.1:4000", ok: true,
		},
		{
			name:       "hash inside quotes is not a comment",
			content:    "proxy_pass http://127.0.0.1:4000; # add_header X-Tag \"a#b\";\n",
			targetType: types.WebsiteTargetURL, target: "http://127.0.0.1:4000", ok: true,
		},
		{
			name:       "nginx variable kept as-is",
			content:    "proxy_pass http://$backend;\n",
			targetType: types.WebsiteTargetURL, target: "http://$backend", ok: true,
		},
		{
			name:       "empty value skipped",
			content:    "proxy_pass ;\nproxy_pass http://127.0.0.1:4000;\n",
			targetType: types.WebsiteTargetURL, target: "http://127.0.0.1:4000", ok: true,
		},
		{name: "no proxy_pass", content: "server {\n    listen 8080;\n    return 404;\n}\n"},
		{name: "empty content", content: ""},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			targetType, target, ok := ParseProxyTarget(test.content)
			if ok != test.ok || targetType != test.targetType || target != test.target {
				t.Fatalf("ParseProxyTarget(%q) = %q, %q, %v; want %q, %q, %v",
					test.content, targetType, target, ok, test.targetType, test.target, test.ok)
			}
		})
	}
}

// TestEffectiveWebsiteTarget 确认自定义配置中的 proxy_pass 优先于网站记录的目标，
// 解析不出 proxy_pass 时回落到网站记录。
func TestEffectiveWebsiteTarget(t *testing.T) {
	website := testSite("app.test")
	if targetType, target := EffectiveWebsiteTarget(website); targetType != types.WebsiteTargetURL || target != "http://127.0.0.1:3000" {
		t.Fatalf("EffectiveWebsiteTarget(record) = %q, %q", targetType, target)
	}

	website.CustomConfig = "server {\n    location / {\n        proxy_pass http://unix:/run/app.sock:;\n    }\n}\n"
	decorated := EffectiveWebsite(website)
	if decorated.EffectiveTargetType != types.WebsiteTargetUNIX || decorated.EffectiveTarget != "/run/app.sock" {
		t.Fatalf("EffectiveWebsite(custom) = %#v", decorated)
	}
	// 网站记录中的目标不被解析结果覆盖，前端仍能展示原始字段。
	if decorated.TargetType != types.WebsiteTargetURL || decorated.Target != "http://127.0.0.1:3000" {
		t.Fatalf("EffectiveWebsite overwrote record target = %#v", decorated)
	}

	website.CustomConfig = "server {\n    listen 8080;\n    return 404;\n}\n"
	if targetType, target := EffectiveWebsiteTarget(website); targetType != types.WebsiteTargetURL || target != "http://127.0.0.1:3000" {
		t.Fatalf("EffectiveWebsiteTarget(no proxy_pass) = %q, %q", targetType, target)
	}
}
