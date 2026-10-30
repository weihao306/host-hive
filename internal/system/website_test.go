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
