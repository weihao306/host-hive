//go:build linux

package system

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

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
	confPath, prefix := parseNginxBuildConfig(output)
	if confPath != "/etc/nginx/nginx.conf" || prefix != "/etc/nginx" {
		t.Fatalf("parseNginxBuildConfig = %q, %q", confPath, prefix)
	}

	// 自定义前缀编译、无 --conf-path 时回落到 prefix/conf/nginx.conf。
	confPath, prefix = parseNginxBuildConfig("configure arguments: --prefix=/opt/nginx --with-http_ssl_module")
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
