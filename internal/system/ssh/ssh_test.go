package ssh

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeExec 按命令名返回预设输出。
func fakeExec(outputs map[string]struct {
	out string
	err error
}) func(ctx context.Context, name string, args ...string) (string, error) {
	return func(ctx context.Context, name string, args ...string) (string, error) {
		if v, ok := outputs[name]; ok {
			return v.out, v.err
		}
		return "", errors.New("unexpected command: " + name)
	}
}

func TestStatusInactiveIsStopped(t *testing.T) {
	c := &Client{execFn: fakeExec(map[string]struct {
		out string
		err error
	}{
		"systemctl": {out: "LoadState=loaded\nActiveState=inactive\nSubState=dead\n"},
		"ss":        {out: ""},
	})}
	// is-enabled/is-active 与 show 共用 systemctl，这里按输出区分不够；
	// 改用带参数判断的 execFn。
	c.execFn = func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "ss" {
			return "", nil
		}
		if len(args) > 0 && args[0] == "is-enabled" {
			return "enabled\n", nil
		}
		if len(args) > 0 && args[0] == "is-active" {
			return "inactive\n", errors.New("exit status 3")
		}
		return "LoadState=loaded\nActiveState=inactive\nSubState=dead\n", nil
	}
	status, err := c.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != "stopped" || !status.CanStart {
		t.Fatalf("state=%s canStart=%v, want stopped/true", status.State, status.CanStart)
	}
	if status.Autostart == nil || !*status.Autostart {
		t.Fatalf("autostart=%v, want true", status.Autostart)
	}
}

func TestStatusActiveIsRunning(t *testing.T) {
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "ss" {
			return "LISTEN 0 128 0.0.0.0:22 0.0.0.0:* users:((\"sshd\",pid=1,fd=3))\nLISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=2,fd=6))\n", nil
		}
		if len(args) > 0 && args[0] == "is-active" {
			return "active\n", nil
		}
		if len(args) > 0 && args[0] == "is-enabled" {
			return "disabled\n", nil
		}
		return "LoadState=loaded\n", nil
	}}
	status, err := c.Status(context.Background())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.State != "running" || status.CanStart {
		t.Fatalf("state=%s canStart=%v, want running/false", status.State, status.CanStart)
	}
	if len(status.ListenAddresses) != 1 || status.ListenAddresses[0] != "0.0.0.0:22" {
		t.Fatalf("listen=%v, want only 0.0.0.0:22", status.ListenAddresses)
	}
}

func TestListenAddressesNoSSHDProcess(t *testing.T) {
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		return "LISTEN 0 511 0.0.0.0:80 0.0.0.0:* users:((\"nginx\",pid=2,fd=6))\n", nil
	}}
	if addrs := c.listenAddresses(context.Background()); len(addrs) != 0 {
		t.Fatalf("addrs=%v, want empty when no sshd process listens", addrs)
	}
}

func TestParseJournalLine(t *testing.T) {
	cases := []struct {
		line string
		ok   bool
		user string
	}{
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Accepted publickey for alice from 1.2.3.4 port 22 ssh2", true, "alice"},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Failed password for bob from 1.2.3.4 port 22 ssh2", true, "bob"},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Invalid user carol", false, ""},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Invalid user carol from 1.2.3.4 port 22 ssh2", true, "carol"},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Connection closed by 1.2.3.4 port 22", false, ""},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Connection closed by 1.2.3.4 port 22 [preauth]", true, ""},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Did not receive identification string from 1.2.3.4 port 22", true, ""},
		{"2027-01-01T10:00:00+08:00 host sshd[123]: Server listening on 0.0.0.0 port 22", false, ""},
	}
	for _, tc := range cases {
		log, ok := parseJournalLine(tc.line)
		if ok != tc.ok {
			t.Errorf("%q: ok=%v want %v", tc.line, ok, tc.ok)
			continue
		}
		if ok && log.User != tc.user {
			t.Errorf("%q: user=%q want %q", tc.line, log.User, tc.user)
		}
	}
}

func TestParseConfigFileIncludeRelative(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "conf.d"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "conf.d", "a.conf"), []byte("Port 2222\nPasswordAuthentication no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	main := filepath.Join(dir, "sshd_config")
	if err := os.WriteFile(main, []byte("Include conf.d/*.conf\nPermitRootLogin yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ports, pw, _, pr, ok := parseConfigFile(main, 0, map[string]bool{})
	if !ok || len(ports) != 1 || ports[0] != 2222 {
		t.Fatalf("ports=%v ok=%v, want [2222]", ports, ok)
	}
	if pw == nil || *pw {
		t.Fatalf("passwordAuth=%v, want false", pw)
	}
	if pr != "yes" {
		t.Fatalf("permitRoot=%q, want yes", pr)
	}
}

func TestAuthorizedKeysFilesNone(t *testing.T) {
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		return "port 22\nauthorizedkeysfile none\n", nil
	}}
	files, err := c.authorizedKeysFiles(context.Background(), passwdEntry{Name: "alice", Home: "/home/alice"})
	if err != nil {
		t.Fatalf("authorizedKeysFiles: %v", err)
	}
	if len(files) != 0 {
		t.Fatalf("files=%v, want empty for none", files)
	}
}

func TestAuthorizedKeysFilesProbeFailure(t *testing.T) {
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		return "", errors.New("sshd -T failed")
	}}
	if _, err := c.authorizedKeysFiles(context.Background(), passwdEntry{Name: "alice", Home: "/home/alice"}); err == nil {
		t.Fatal("probe failure should return error, not default path")
	}
}

func TestSingleKeyFileMultipleTemplates(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		return "port 22\nauthorizedkeysfile .ssh/authorized_keys .ssh/authorized_keys2\n", nil
	}}
	entry := passwdEntry{Name: "alice", Home: home}
	// 都不存在：取第一个。
	got, err := c.singleKeyFile(context.Background(), entry)
	if err != nil || got != filepath.Join(sshDir, "authorized_keys") {
		t.Fatalf("none exist: got %q err %v", got, err)
	}
	// 恰好一个存在：取存在的那个。
	if err := os.WriteFile(filepath.Join(sshDir, "authorized_keys2"), []byte("ssh-ed25519 AAAA x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err = c.singleKeyFile(context.Background(), entry)
	if err != nil || got != filepath.Join(sshDir, "authorized_keys2") {
		t.Fatalf("only second exists: got %q err %v", got, err)
	}
	// 多个都存在：歧义，拒绝。
	if err := os.WriteFile(filepath.Join(sshDir, "authorized_keys"), []byte("ssh-ed25519 AAAA x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := c.singleKeyFile(context.Background(), entry); err == nil {
		t.Fatal("both exist should be ambiguous")
	}
}

func TestParseShadowByUsername(t *testing.T) {
	locked := parseShadow("alice:!:18000:0:99999:7:::\nbob:$6$hash:18000:0:99999:7:::\ncarol:*:18000:0:99999:7:::\n")
	if !locked["alice"] || locked["bob"] || !locked["carol"] {
		t.Fatalf("locked=%v, want alice/carol locked, bob not", locked)
	}
}

func TestImportAndRemoveKey(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		switch name {
		case "getent":
			return "alice:x:" + itoa(os.Getuid()) + ":" + itoa(os.Getgid()) + ":Alice:" + home + ":/bin/bash\n", nil
		case "sshd":
			return "port 22\nauthorizedkeysfile .ssh/authorized_keys\n", nil
		}
		return "", errors.New("unexpected: " + name)
	}}
	ctx := context.Background()
	key1 := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl test1"
	key2 := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQCiy4AXTeNKEIZf59pHSvO14IVKnUYu73NWH/pwcZUr+KFHz4eZQpqDuprLD8qNh8t6HB8IJuphrkwiKpg4xJzWOWqdt3qg585aRgb9EeNDr9ys0/1j6RT/Ofg6KPiqOeswkexZjvlabPNDg11LPnLPr+mcf7YTqiCJjgh0WPqhZSDThrUUXcAqgKfjEd3EyOqyAx5SM0gNMFiM1+oVk4lwV2o+A25GO/aJi8SS1CCGs7yl3tLUaTEey2SKPvpyRdGl1SFE1eT9FSb9zrNOcp5HmgdgRANoYCYuUQHGFH8BhJxs5l/3Ci1xK91wSMH9rpQiQuiTuaaJZXAmFCRhnTmP test2"
	if _, err := c.ImportKey(ctx, "alice", key1); err != nil {
		t.Fatalf("import key1: %v", err)
	}
	if _, err := c.ImportKey(ctx, "alice", key1); err == nil {
		t.Fatal("duplicate import should fail")
	} else if !errors.As(err, new(*SSHError)) {
		t.Fatalf("duplicate error type %T, want *SSHError", err)
	}
	if _, err := c.ImportKey(ctx, "alice", key2); err != nil {
		t.Fatalf("import key2: %v", err)
	}
	keys, path, err := c.AccountKeys(ctx, "alice")
	if err != nil || len(keys) != 2 {
		t.Fatalf("AccountKeys: keys=%d err=%v", len(keys), err)
	}
	if err := c.RemoveKey(ctx, "alice", 0); err != nil {
		t.Fatalf("remove key1: %v", err)
	}
	// 只剩一把时不能再移除。
	if err := c.RemoveKey(ctx, "alice", 0); err == nil {
		t.Fatal("removing last key should fail")
	}
	// 文件应只剩 key2。
	data, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(data), "test2") || strings.Contains(string(data), "test1") {
		t.Fatalf("file content: %q err=%v", data, err)
	}
}

func TestImportKeyRejectsMultiline(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		switch name {
		case "getent":
			return "alice:x:" + itoa(os.Getuid()) + ":" + itoa(os.Getgid()) + ":Alice:" + home + ":/bin/bash\n", nil
		case "sshd":
			return "port 22\nauthorizedkeysfile .ssh/authorized_keys\n", nil
		}
		return "", errors.New("unexpected: " + name)
	}}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl test1"
	if _, err := c.ImportKey(context.Background(), "alice", key+"\n"+key); err == nil {
		t.Fatal("multiline import should fail")
	}
	keys, _, err := c.AccountKeys(context.Background(), "alice")
	if err != nil || len(keys) != 0 {
		t.Fatalf("multiline import should not write: keys=%d err=%v", len(keys), err)
	}
}

func TestRemoveKeyByIndexWithDuplicateFingerprint(t *testing.T) {
	home := filepath.Join(t.TempDir(), "alice")
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o755); err != nil {
		t.Fatal(err)
	}
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	if err := os.WriteFile(filepath.Join(sshDir, "authorized_keys"), []byte("# comment\n"+key+" first\n"+key+" second\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		switch name {
		case "getent":
			return "alice:x:" + itoa(os.Getuid()) + ":" + itoa(os.Getgid()) + ":Alice:" + home + ":/bin/bash\n", nil
		case "sshd":
			return "port 22\nauthorizedkeysfile .ssh/authorized_keys\n", nil
		}
		return "", errors.New("unexpected: " + name)
	}}
	if err := c.RemoveKey(context.Background(), "alice", 1); err != nil {
		t.Fatalf("remove index 1: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(sshDir, "authorized_keys"))
	if err != nil || !strings.Contains(string(data), "first") || strings.Contains(string(data), "second") {
		t.Fatalf("file should keep first only: %q err=%v", data, err)
	}
}

func TestParseConfigFileIgnoresMatchBlock(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "sshd_config")
	if err := os.WriteFile(main, []byte("Port 2222\nMatch User alice\n  PasswordAuthentication yes\n  PubkeyAuthentication no\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ports, pw, pk, _, ok := parseConfigFile(main, 0, map[string]bool{})
	if !ok || len(ports) != 1 || ports[0] != 2222 {
		t.Fatalf("ports=%v ok=%v, want [2222]", ports, ok)
	}
	if pw != nil || pk != nil {
		t.Fatalf("Match-block values should be ignored: pw=%v pk=%v", pw, pk)
	}
}

func TestListenAddressesNoProcessNoMatchReturnsEmpty(t *testing.T) {
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "ss" {
			return "LISTEN 0 511 0.0.0.0:80 0.0.0.0:*\n", nil
		}
		return "port 22\n", nil
	}}
	if addrs := c.listenAddresses(context.Background()); len(addrs) != 0 {
		t.Fatalf("addrs=%v, want empty when port does not match", addrs)
	}
}

func TestListenAddressesSSFailureReturnsEmpty(t *testing.T) {
	c := &Client{execFn: func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "ss" {
			return "", errors.New("ss unavailable")
		}
		return "port 22\n", nil
	}}
	if addrs := c.listenAddresses(context.Background()); len(addrs) != 0 {
		t.Fatalf("addrs=%v, want empty (unknown) when ss fails", addrs)
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func TestStatusCode(t *testing.T) {
	if got := StatusCode(&SSHError{Code: http.StatusConflict}); got != http.StatusConflict {
		t.Fatalf("StatusCode=%d, want 409", got)
	}
	if got := StatusCode(errors.New("plain")); got != http.StatusBadGateway {
		t.Fatalf("StatusCode=%d, want 502", got)
	}
}
