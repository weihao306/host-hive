//go:build linux

package website

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"host-hive/internal/system/nginx"
	"host-hive/pkg/types"
)

func testSite(domain string) types.Website {
	return types.Website{
		ID:         "site_" + domain,
		NodeID:     "local",
		Domain:     domain,
		TargetType: types.WebsiteTargetURL,
		Target:     "http://127.0.0.1:3000",
		ProxyHost:  "$host",
		Enabled:    true,
	}
}

func okRunner(_ context.Context, _ string, _ ...string) ([]byte, error) { return nil, nil }

func TestWebsiteConfigName(t *testing.T) {
	tests := []struct {
		domain string
		want   string
	}{
		{"example.test", "host-hive-example.test.conf"},
		{"sub.Example-1.TEST", "host-hive-sub.example-1.test.conf"},
		{"bad domain/*.test", "host-hive-bad_domain__.test.conf"},
		{"", "host-hive-site.conf"},
	}
	for _, tt := range tests {
		if got := WebsiteConfigName(tt.domain); got != tt.want {
			t.Errorf("WebsiteConfigName(%q) = %q, want %q", tt.domain, got, tt.want)
		}
	}
}

func readDirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	return names
}

func TestApplyWritesOneConfigPerWebsite(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}

	if err := m.Apply(context.Background(), []types.Website{testSite("a.test"), testSite("b.test")}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	names := readDirNames(t, dir)
	want := map[string]bool{"host-hive-a.test.conf": true, "host-hive-b.test.conf": true}
	if len(names) != 2 {
		t.Fatalf("config files = %v", names)
	}
	for _, name := range names {
		if !want[name] {
			t.Fatalf("unexpected config file %q", name)
		}
	}
	content, err := os.ReadFile(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "server_name a.test;") || strings.Contains(string(content), "b.test") {
		t.Fatalf("a.test config = %q", content)
	}
	info, err := os.Stat(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Fatalf("config mode = %o, want 640", info.Mode().Perm())
	}

	// 停用 b.test 会移除其文件，新增 c.test 只写自己的文件。
	disabled := testSite("b.test")
	disabled.Enabled = false
	if err := m.Apply(context.Background(), []types.Website{testSite("a.test"), disabled, testSite("c.test")}); err != nil {
		t.Fatalf("apply update: %v", err)
	}
	names = readDirNames(t, dir)
	if len(names) != 2 || names[0] != "host-hive-a.test.conf" || names[1] != "host-hive-c.test.conf" {
		t.Fatalf("config files after update = %v", names)
	}

	// 空列表移除全部托管配置。
	if err := m.Apply(context.Background(), nil); err != nil {
		t.Fatalf("apply empty: %v", err)
	}
	if names := readDirNames(t, dir); len(names) != 0 {
		t.Fatalf("config files after removal = %v", names)
	}
}

func TestRenderWebsiteIncludesAliasServerNames(t *testing.T) {
	site := testSite("app.example.com")
	site.Aliases = []string{"www.example.com:88", "*.example.com"}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "server_name app.example.com www.example.com:88 *.example.com;") {
		t.Fatalf("config = %s", content)
	}
	if err := ValidateWebsite(site); err != nil {
		t.Fatal(err)
	}
	site.Aliases = []string{"app.example.com"}
	if err := ValidateWebsite(site); err == nil {
		t.Fatal("expected duplicate domain error")
	}
}

func TestApplyRemovesLegacySharedConfig(t *testing.T) {
	dir := t.TempDir()
	legacy := filepath.Join(dir, legacyWebsiteConfig)
	if err := os.WriteFile(legacy, []byte("server {}\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	if err := m.Apply(context.Background(), []types.Website{testSite("a.test")}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy config still present: %v", err)
	}
	if names := readDirNames(t, dir); len(names) != 1 || names[0] != "host-hive-a.test.conf" {
		t.Fatalf("config files = %v", names)
	}
}

func TestApplyRollbackRestoresManagedFiles(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	if err := m.Apply(context.Background(), []types.Website{testSite("a.test")}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	before, err := os.ReadFile(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}

	failing := WebsiteManager{ConfigDir: dir, Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return []byte("syntax error"), errors.New("exit status 1")
	}}
	err = failing.Apply(context.Background(), []types.Website{testSite("a.test"), testSite("b.test")})
	if err == nil || !strings.Contains(err.Error(), "nginx -t failed") {
		t.Fatalf("apply error = %v", err)
	}
	names := readDirNames(t, dir)
	if len(names) != 1 || names[0] != "host-hive-a.test.conf" {
		t.Fatalf("config files after rollback = %v", names)
	}
	after, err := os.ReadFile(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatalf("config changed after rollback:\n%q\nwant:\n%q", after, before)
	}
}

func TestParseNginxBuildConfig(t *testing.T) {
	output := `nginx version: nginx/1.26.3
built by gcc 11.4.1
configure arguments: --prefix=/etc/nginx --conf-path=/etc/nginx/nginx.conf --error-log-path=/var/log/nginx/error.log`
	confPath, prefix := nginx.BuildConfig(output)
	if confPath != "/etc/nginx/nginx.conf" || prefix != "/etc/nginx" {
		t.Fatalf("parseNginxBuildConfig = %q, %q", confPath, prefix)
	}

	// 自定义前缀编译、无 --conf-path 时回落到 prefix/conf/nginx.conf。
	confPath, prefix = nginx.BuildConfig("configure arguments: --prefix=/opt/nginx --with-http_ssl_module")
	if confPath != "" || prefix != "/opt/nginx" {
		t.Fatalf("parseNginxBuildConfig = %q, %q", confPath, prefix)
	}
}

func TestParseNginxIncludes(t *testing.T) {
	content := `
user nginx;
http {
    # include /etc/nginx/disabled/*.conf;
    include /etc/nginx/mime.types;   # trailing comment
    include    conf.d/*.conf ;
    server {
        include /etc/nginx/default.d/*.conf;
    }
}
`
	got := parseNginxIncludes(content, nil)
	if len(got) != 3 {
		t.Fatalf("parseNginxIncludes = %v", got)
	}
	if got[0].target != "/etc/nginx/mime.types" || len(got[0].context) != 1 || got[0].context[0] != "http" {
		t.Fatalf("include[0] = %+v", got[0])
	}
	if got[1].target != "conf.d/*.conf" || len(got[1].context) != 1 || got[1].context[0] != "http" {
		t.Fatalf("include[1] = %+v", got[1])
	}
	if got[2].target != "/etc/nginx/default.d/*.conf" || len(got[2].context) != 2 || got[2].context[0] != "http" || got[2].context[1] != "server" {
		t.Fatalf("include[2] = %+v", got[2])
	}

	// 同一行混排块与指令也能解析。
	got = parseNginxIncludes("http { include a/*.conf; server { include b/*.conf; } }", nil)
	if len(got) != 2 || len(got[0].context) != 1 || len(got[1].context) != 2 {
		t.Fatalf("inline parseNginxIncludes = %v", got)
	}

	// 继承被 include 时的上下文。
	got = parseNginxIncludes("include c/*.conf;", []string{"http"})
	if len(got) != 1 || len(got[0].context) != 1 || got[0].context[0] != "http" {
		t.Fatalf("inherited parseNginxIncludes = %v", got)
	}
}

func TestIncludedConfigDirs(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "nginx")
	if err := os.MkdirAll(filepath.Join(prefix, "conf.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(root, "extra")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	serverCtx := filepath.Join(root, "default.d")
	if err := os.MkdirAll(serverCtx, 0o755); err != nil {
		t.Fatal(err)
	}
	// 主配置在 http 块中 include 一个子配置，子配置继承 http 上下文再 include 通配目录；
	// server 块内的通配目录（如 AlmaLinux default.d）不适合写站点配置，必须排除。
	main := filepath.Join(prefix, "nginx.conf")
	sub := filepath.Join(prefix, "http.conf")
	if err := os.WriteFile(sub, []byte("include "+extra+"/*.conf;\ninclude "+filepath.Join(prefix, "conf.d", "*.conf")+";\nserver {\n    include "+serverCtx+"/*.conf;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(main, []byte("http {\n    include http.conf;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirs, err := includedConfigDirs(main, prefix)
	if err != nil {
		t.Fatal(err)
	}
	if len(dirs) != 2 || dirs[0] != extra || dirs[1] != filepath.Join(prefix, "conf.d") {
		t.Fatalf("includedConfigDirs = %v", dirs)
	}
}

func TestDetectWebsiteConfigDir(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "nginx")
	confDir := filepath.Join(prefix, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(prefix, "nginx.conf")
	if err := os.WriteFile(main, []byte("http {\n    include "+confDir+"/*.conf;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	versionOutput := "nginx version: nginx/1.26.3\nconfigure arguments: --prefix=" + prefix + " --conf-path=" + main

	m := WebsiteManager{Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte(versionOutput), nil
		}
		return nil, nil
	}}
	dir, err := m.websiteConfigDir(context.Background())
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if dir != confDir {
		t.Fatalf("detected dir = %q, want %q", dir, confDir)
	}

	// 显式设置的目录直接使用，不执行检测。
	explicit := WebsiteManager{ConfigDir: "/custom/conf.d", Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
		return nil, errors.New("must not run nginx")
	}}
	if dir, err := explicit.websiteConfigDir(context.Background()); err != nil || dir != "/custom/conf.d" {
		t.Fatalf("explicit dir = %q, %v", dir, err)
	}
}

func TestDetectWebsiteConfigDirPrefersConfD(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "nginx")
	confDir := filepath.Join(prefix, "conf.d")
	other := filepath.Join(prefix, "sites")
	for _, dir := range []string{confDir, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	main := filepath.Join(prefix, "nginx.conf")
	// conf.d 按字典序排后，仍应优先。
	if err := os.WriteFile(main, []byte("http {\n    include "+other+"/*.conf;\n    include "+confDir+"/*.conf;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := WebsiteManager{Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("configure arguments: --prefix=" + prefix + " --conf-path=" + main), nil
		}
		return nil, nil
	}}
	dir, err := m.websiteConfigDir(context.Background())
	if err != nil {
		t.Fatalf("detect: %v", err)
	}
	if dir != confDir {
		t.Fatalf("detected dir = %q, want %q", dir, confDir)
	}
}

func TestDetectWebsiteConfigDirWithoutIncludeFails(t *testing.T) {
	root := t.TempDir()
	main := filepath.Join(root, "nginx.conf")
	if err := os.WriteFile(main, []byte("events {}\nhttp {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := WebsiteManager{Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("configure arguments: --conf-path=" + main), nil
		}
		return nil, nil
	}}
	_, err := m.websiteConfigDir(context.Background())
	if err == nil || !strings.Contains(err.Error(), "include") {
		t.Fatalf("expected include error, got %v", err)
	}
}

func TestApplyDetectsConfigDir(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "nginx")
	confDir := filepath.Join(prefix, "conf.d")
	if err := os.MkdirAll(confDir, 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(prefix, "nginx.conf")
	if err := os.WriteFile(main, []byte("http {\n    include "+confDir+"/*.conf;\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := WebsiteManager{Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("configure arguments: --prefix=" + prefix + " --conf-path=" + main), nil
		}
		return nil, nil
	}}
	if err := m.Apply(context.Background(), []types.Website{testSite("auto.test")}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if _, err := os.Stat(filepath.Join(confDir, "host-hive-auto.test.conf")); err != nil {
		t.Fatalf("config not written to detected dir: %v", err)
	}
}

func TestDetectWebsiteConfigDirIgnoresServerContextIncludes(t *testing.T) {
	root := t.TempDir()
	prefix := filepath.Join(root, "nginx")
	serverDir := filepath.Join(prefix, "default.d")
	if err := os.MkdirAll(serverDir, 0o755); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(prefix, "nginx.conf")
	// 通配 include 只在 server 块内（如 AlmaLinux default.d），不能作为网站配置目录。
	content := "http {\n    server {\n        include " + serverDir + "/*.conf;\n    }\n}\n"
	if err := os.WriteFile(main, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	m := WebsiteManager{Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("configure arguments: --prefix=" + prefix + " --conf-path=" + main), nil
		}
		return nil, nil
	}}
	if _, err := m.websiteConfigDir(context.Background()); err == nil || !strings.Contains(err.Error(), "include") {
		t.Fatalf("expected include error, got %v", err)
	}
}

func TestRenderWebsiteAccessLog(t *testing.T) {
	site := testSite("a.test")
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Contains(string(content), "access_log") {
		t.Fatalf("disabled site should not render access_log: %q", content)
	}

	site.LogEnabled = true
	site.LogPath = "/var/log/nginx/a.test.log"
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render with log: %v", err)
	}
	if !strings.Contains(string(content), "    access_log /var/log/nginx/a.test.log;\n") {
		t.Fatalf("config = %q", content)
	}

	// 启用记录日志但未解析路径时渲染报错，避免写出缺失 access_log 的配置。
	site.LogPath = ""
	if _, err := RenderWebsite(site); err == nil || !strings.Contains(err.Error(), "日志文件路径") {
		t.Fatalf("render error = %v", err)
	}

	// 未启用记录日志时即使带有路径也不输出指令。
	site.LogEnabled = false
	site.LogPath = "/var/log/nginx/a.test.log"
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render disabled: %v", err)
	}
	if strings.Contains(string(content), "access_log") {
		t.Fatalf("config = %q", content)
	}
}

func TestValidateWebsiteLogPath(t *testing.T) {
	valid := []string{"", "/var/log/nginx/a.test.log", "/logs/app+web@1.log", "/a/b/c.log"}
	for _, path := range valid {
		site := testSite("a.test")
		site.LogEnabled = true
		site.LogPath = path
		if err := ValidateWebsite(site); err != nil {
			t.Errorf("ValidateWebsite(log_path=%q) = %v", path, err)
		}
	}
	invalid := []string{
		"var/log/nginx/a.test.log", // 相对路径
		"/var/log/../a.test.log",   // 目录穿越
		"/var/log/a b.log",         // 含空格
		"/var/log/a;.log",          // 含指令分隔符
		"/var/log/nginx/",          // 目录而非文件
		"/var/log/$host.log",       // nginx 变量
	}
	for _, path := range invalid {
		site := testSite("a.test")
		site.LogEnabled = true
		site.LogPath = path
		err := ValidateWebsite(site)
		if err == nil || err.Error() != "日志文件路径无效" {
			t.Errorf("ValidateWebsite(log_path=%q) = %v, want 日志文件路径无效", path, err)
		}
	}

	// 未启用记录日志时不校验路径（服务端保存前已清空）。
	site := testSite("a.test")
	site.LogPath = "relative.log"
	if err := ValidateWebsite(site); err != nil {
		t.Errorf("ValidateWebsite(disabled) = %v", err)
	}
}

func TestParseNginxLogDir(t *testing.T) {
	tests := []struct {
		name   string
		output string
		want   string
	}{
		{"http-log-path 优先", "configure arguments: --prefix=/usr/share/nginx --http-log-path=/var/log/nginx/access.log --error-log-path=/var/log/nginx/error.log", "/var/log/nginx"},
		{"回落 error-log-path", "configure arguments: --error-log-path=/var/log/nginx/error.log", "/var/log/nginx"},
		{"跳过相对 http-log-path", "configure arguments: --http-log-path=logs/access.log --error-log-path=/var/log/nginx/error.log", "/var/log/nginx"},
		{"回落 prefix/logs", "configure arguments: --prefix=/usr/share/nginx --conf-path=/etc/nginx/nginx.conf", "/usr/share/nginx/logs"},
		{"无可用参数", "nginx version: nginx/1.26.2", ""},
	}
	for _, tt := range tests {
		if got := nginx.LogDir(tt.output); got != tt.want {
			t.Errorf("%s: nginx.LogDir() = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestApplyResolvesDefaultWebsiteLogPath(t *testing.T) {
	dir := t.TempDir()
	logRoot := filepath.Join(t.TempDir(), "logs")
	m := WebsiteManager{ConfigDir: dir, Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("nginx version: nginx/1.26.2\nconfigure arguments: --prefix=/usr/share/nginx --http-log-path=" + logRoot + "/access.log"), nil
		}
		return nil, nil
	}}
	site := testSite("a.test")
	site.LogEnabled = true
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	want := "access_log " + filepath.Join(logRoot, "a.test.log") + ";"
	if !strings.Contains(string(content), want) {
		t.Fatalf("config = %q, want it to contain %q", content, want)
	}
	// nginx -t 前应先创建日志目录，避免校验因目录不存在失败。
	if info, err := os.Stat(logRoot); err != nil || !info.IsDir() {
		t.Fatalf("log dir %s not created: %v", logRoot, err)
	}

	// nginx -V 中没有日志路径参数时应用配置报错，且不写出配置文件。
	empty := t.TempDir()
	noLog := WebsiteManager{ConfigDir: empty, Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("nginx version: nginx/1.26.2"), nil
		}
		return nil, nil
	}}
	err = noLog.Apply(context.Background(), []types.Website{site})
	if err == nil || !strings.Contains(err.Error(), "无法确定日志目录") {
		t.Fatalf("apply error = %v", err)
	}
	if names := readDirNames(t, empty); len(names) != 0 {
		t.Fatalf("config files after failure = %v", names)
	}
}

func TestApplyCreatesCustomLogDir(t *testing.T) {
	dir := t.TempDir()
	logDir := filepath.Join(t.TempDir(), "custom-logs")
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	site := testSite("a.test")
	site.LogEnabled = true
	site.LogPath = filepath.Join(logDir, "a.test.log")
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	if info, err := os.Stat(logDir); err != nil || !info.IsDir() {
		t.Fatalf("custom log dir %s not created: %v", logDir, err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "access_log "+site.LogPath+";") {
		t.Fatalf("config = %q", content)
	}
}

// TestRenderWebsiteProxyLocations 确认每条路径级代理规则都生成一个 location 块，
// 并排在根路径 location 之后；UNIX Socket 规则转换为 http://unix:/path: 写法。
func TestRenderWebsiteProxyLocations(t *testing.T) {
	site := testSite("app.example.com")
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if strings.Count(string(content), "location ") != 1 {
		t.Fatalf("config without proxies = %q", content)
	}

	site.Proxies = []types.WebsiteProxy{
		{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081", Note: "API 服务"},
		{Path: "/sock", TargetType: types.WebsiteTargetUNIX, Target: "/var/run/app.sock"},
	}
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render with proxies: %v", err)
	}
	want := `        proxy_pass http://127.0.0.1:3000;
    }

    location /api/ {
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_pass http://127.0.0.1:8081;
    }

    location /sock {
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_pass http://unix:/var/run/app.sock:;
    }
}
`
	if !strings.HasSuffix(string(content), want) {
		t.Fatalf("config = %q", content)
	}
	// 备注不写入 Nginx 配置。
	if strings.Contains(string(content), "API 服务") {
		t.Fatalf("config contains note: %q", content)
	}
	// 规则不改变根路径的实际生效地址：第一个 proxy_pass 仍是站点代理目标。
	targetType, target, ok := ParseProxyTarget(string(content))
	if !ok || targetType != types.WebsiteTargetURL || target != "http://127.0.0.1:3000" {
		t.Fatalf("effective target = %q %q %v", targetType, target, ok)
	}
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("validate: %v", err)
	}
}

// TestApplyWritesProxyLocations 确认规则随站点配置一起写入配置文件。
func TestApplyWritesProxyLocations(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	site := testSite("a.test")
	site.Proxies = []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, "host-hive-a.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "location /api/ {") || !strings.Contains(string(content), "proxy_pass http://127.0.0.1:8081;") {
		t.Fatalf("config = %q", content)
	}
}

// TestValidateWebsiteProxies 覆盖路径级代理规则的校验：路径、重复、目标类型和备注。
func TestValidateWebsiteProxies(t *testing.T) {
	site := testSite("a.test")
	site.Proxies = []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("valid proxy: %v", err)
	}
	site.Proxies = []types.WebsiteProxy{{Path: "/sock", TargetType: types.WebsiteTargetUNIX, Target: "/var/run/app.sock"}}
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("valid unix proxy: %v", err)
	}

	tests := []struct {
		name    string
		proxies []types.WebsiteProxy
		want    string
	}{
		{"根路径", []types.WebsiteProxy{{Path: "/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}, "根路径"},
		{"相对路径", []types.WebsiteProxy{{Path: "api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}, "路径"},
		{"注入字符", []types.WebsiteProxy{{Path: "/api; rm -rf /", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}, "路径"},
		{"重复路径", []types.WebsiteProxy{
			{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"},
			{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8082"},
		}, "重复"},
		{"URL 目标无效", []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "ftp://127.0.0.1"}}, "URL 目标地址无效"},
		{"Socket 路径无效", []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetUNIX, Target: "var/run/app.sock"}}, "UNIX Socket 路径无效"},
		{"目标类型无效", []types.WebsiteProxy{{Path: "/api/", TargetType: "grpc", Target: "127.0.0.1:9000"}}, "目标类型不受支持"},
		{"备注过长", []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081", Note: strings.Repeat("备", maxWebsiteProxyNoteRunes+1)}}, "备注"},
		{"备注换行", []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081", Note: "第一行\n第二行"}}, "备注"},
	}
	for _, tt := range tests {
		site := testSite("a.test")
		site.Proxies = tt.proxies
		err := ValidateWebsite(site)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: ValidateWebsite = %v, want error containing %q", tt.name, err, tt.want)
		}
	}

	// 规则数量上限。
	many := make([]types.WebsiteProxy, 0, maxWebsiteProxies+1)
	for index := 0; index <= maxWebsiteProxies; index++ {
		many = append(many, types.WebsiteProxy{Path: fmt.Sprintf("/p%d", index), TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"})
	}
	site = testSite("a.test")
	site.Proxies = many
	if err := ValidateWebsite(site); err == nil || !strings.Contains(err.Error(), "数量超出限制") {
		t.Fatalf("too many proxies: %v", err)
	}
	site.Proxies = many[:maxWebsiteProxies]
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("max proxies: %v", err)
	}
}

// TestRenderWebsiteRedirectLocations 确认每条启用的重定向规则生成一个精确匹配的 location，
// 停用的规则不写入配置；站内路径目标补全为 $scheme://$host 前缀，保留参数时追加 $is_args$args。
func TestRenderWebsiteRedirectLocations(t *testing.T) {
	site := testSite("app.example.com")
	site.Proxies = []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}
	site.Redirects = []types.WebsiteRedirect{
		{Path: "/old", Target: "https://app.example.com/new", Code: types.WebsiteRedirectPermanent, PreserveQuery: true, Enabled: true},
		{Path: "/promo", Target: "/index.html", Code: types.WebsiteRedirectTemporary, Enabled: true},
		{Path: "/paused", Target: "https://example.com/paused", Code: types.WebsiteRedirectPermanent, Enabled: false},
	}
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("validate: %v", err)
	}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	want := `        proxy_pass http://127.0.0.1:8081;
    }

    location = /old {
        return 301 https://app.example.com/new$is_args$args;
    }

    location = /promo {
        return 302 $scheme://$host/index.html;
    }
}
`
	if !strings.HasSuffix(string(content), want) {
		t.Fatalf("config = %q", content)
	}
	// 停用规则不写入 Nginx。
	if strings.Contains(string(content), "/paused") {
		t.Fatalf("disabled rule rendered: %q", content)
	}
	// 重定向不改变根路径的实际生效地址：第一个 proxy_pass 仍是站点代理目标。
	targetType, target, ok := ParseProxyTarget(string(content))
	if !ok || targetType != types.WebsiteTargetURL || target != "http://127.0.0.1:3000" {
		t.Fatalf("effective target = %q %q %v", targetType, target, ok)
	}
}

// TestValidateWebsiteRedirects 覆盖重定向规则的校验：源路径、重复与代理冲突、状态码和目标地址。
func TestValidateWebsiteRedirects(t *testing.T) {
	site := testSite("a.test")
	site.Redirects = []types.WebsiteRedirect{{Path: "/old", Target: "https://app.example.com/new", Code: types.WebsiteRedirectPermanent, PreserveQuery: true, Enabled: true}}
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("valid redirect: %v", err)
	}
	site.Redirects = []types.WebsiteRedirect{{Path: "/promo", Target: "/index.html", Code: types.WebsiteRedirectTemporary, Enabled: false}}
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("valid disabled redirect: %v", err)
	}

	tests := []struct {
		name      string
		redirects []types.WebsiteRedirect
		proxies   []types.WebsiteProxy
		want      string
	}{
		{"根路径", []types.WebsiteRedirect{{Path: "/", Target: "https://example.com", Code: 301, Enabled: true}}, nil, "不能为 /"},
		{"相对源路径", []types.WebsiteRedirect{{Path: "old", Target: "https://example.com", Code: 301, Enabled: true}}, nil, "源路径"},
		{"源路径注入字符", []types.WebsiteRedirect{{Path: "/old; rm -rf /", Target: "https://example.com", Code: 301, Enabled: true}}, nil, "源路径"},
		{"源路径变量", []types.WebsiteRedirect{{Path: "/$host", Target: "https://example.com", Code: 301, Enabled: true}}, nil, "源路径"},
		{"重复源路径", []types.WebsiteRedirect{
			{Path: "/old", Target: "https://example.com/a", Code: 301, Enabled: true},
			{Path: "/old", Target: "https://example.com/b", Code: 302, Enabled: true},
		}, nil, "重复"},
		{"与代理规则冲突", []types.WebsiteRedirect{{Path: "/api/", Target: "https://example.com", Code: 301, Enabled: true}},
			[]types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}, "冲突"},
		{"状态码无效", []types.WebsiteRedirect{{Path: "/old", Target: "https://example.com", Code: 200, Enabled: true}}, nil, "状态码"},
		{"状态码缺失", []types.WebsiteRedirect{{Path: "/old", Target: "https://example.com", Enabled: true}}, nil, "状态码"},
		{"目标为空", []types.WebsiteRedirect{{Path: "/old", Code: 301, Enabled: true}}, nil, "目标地址不能为空"},
		{"目标带查询", []types.WebsiteRedirect{{Path: "/old", Target: "https://example.com/new?a=1", Code: 301, Enabled: true}}, nil, "查询字符串"},
		{"目标带变量", []types.WebsiteRedirect{{Path: "/old", Target: "https://example.com/$host", Code: 301, Enabled: true}}, nil, "非法字符"},
		{"目标含分号", []types.WebsiteRedirect{{Path: "/old", Target: "https://example.com/new;x", Code: 301, Enabled: true}}, nil, "非法字符"},
		{"目标协议无效", []types.WebsiteRedirect{{Path: "/old", Target: "ftp://example.com", Code: 301, Enabled: true}}, nil, "URL 目标地址无效"},
		{"站内目标无效", []types.WebsiteRedirect{{Path: "/old", Target: "/a'b", Code: 301, Enabled: true}}, nil, "目标地址"},
	}
	for _, tt := range tests {
		site := testSite("a.test")
		site.Redirects = tt.redirects
		site.Proxies = tt.proxies
		err := ValidateWebsite(site)
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: ValidateWebsite = %v, want error containing %q", tt.name, err, tt.want)
		}
	}

	// 规则数量上限。
	many := make([]types.WebsiteRedirect, 0, maxWebsiteRedirects+1)
	for index := 0; index <= maxWebsiteRedirects; index++ {
		many = append(many, types.WebsiteRedirect{Path: fmt.Sprintf("/r%d", index), Target: "https://example.com", Code: 301, Enabled: true})
	}
	site = testSite("a.test")
	site.Redirects = many
	if err := ValidateWebsite(site); err == nil || !strings.Contains(err.Error(), "数量超出限制") {
		t.Fatalf("too many redirects: %v", err)
	}
	site.Redirects = many[:maxWebsiteRedirects]
	if err := ValidateWebsite(site); err != nil {
		t.Fatalf("max redirects: %v", err)
	}
}
