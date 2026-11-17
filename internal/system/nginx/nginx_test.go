//go:build linux

package nginx

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"host-hive/internal/platform/osrelease"
)

func TestDetectNginx(t *testing.T) {
	binDir := t.TempDir()
	command := filepath.Join(binDir, "nginx")
	if err := os.WriteFile(command, []byte("#!/bin/sh\necho 'nginx version: nginx/1.26.2' >&2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	got := Detect()
	if !got.Installed {
		t.Fatal("Installed = false, want true")
	}
	if got.Version != "1.26.2" {
		t.Fatalf("Version = %q, want 1.26.2", got.Version)
	}
}

func TestDetectNginxNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got := Detect(); got.Installed || got.Version != "" {
		t.Fatalf("Detect() = %#v, want not installed", got)
	}
}

func TestPackageManagerForOS(t *testing.T) {
	tests := []struct {
		name   string
		id     string
		idLike string
		paths  map[string]string
		want   packageManager
		wantOK bool
	}{
		{name: "Fedora dnf", id: "fedora", paths: map[string]string{"dnf": "/usr/bin/dnf"}, want: packageManager{name: "dnf", path: "/usr/bin/dnf"}, wantOK: true},
		{name: "RHEL yum fallback", id: "rhel", paths: map[string]string{"yum": "/usr/bin/yum"}, want: packageManager{name: "yum", path: "/usr/bin/yum"}, wantOK: true},
		{name: "CentOS Stream dnf", id: "centos", idLike: "rhel", paths: map[string]string{"dnf": "/usr/bin/dnf"}, want: packageManager{name: "dnf", path: "/usr/bin/dnf"}, wantOK: true},
		{name: "RedHat derivative from ID_LIKE", id: "custom", idLike: "fedora rhel", paths: map[string]string{"dnf": "/usr/bin/dnf"}, want: packageManager{name: "dnf", path: "/usr/bin/dnf"}, wantOK: true},
		{name: "Debian is unsupported", id: "debian", paths: map[string]string{"apt-get": "/usr/bin/apt-get"}},
		{name: "missing package manager", id: "centos"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := packageManagerForOS(tt.id, tt.idLike, func(name string) (string, error) {
				if path, exists := tt.paths[name]; exists {
					return path, nil
				}
				return "", errors.New("not found")
			})
			if ok != tt.wantOK || got != tt.want {
				t.Fatalf("packageManagerForOS() = %#v, %v; want %#v, %v", got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

func TestRunPackageManagerInstall(t *testing.T) {
	t.Run("root runs package manager directly", func(t *testing.T) {
		var gotCommand string
		var gotArgs []string
		run := func(_ context.Context, command string, args ...string) ([]byte, error) {
			gotCommand, gotArgs = command, args
			return nil, nil
		}
		manager := packageManager{name: "dnf", path: "/usr/bin/dnf"}
		if err := runPackageManagerInstall(context.Background(), manager, 0, nil, run); err != nil {
			t.Fatalf("runPackageManagerInstall() error = %v", err)
		}
		if gotCommand != "/usr/bin/dnf" || !reflect.DeepEqual(gotArgs, []string{"install", "-y", "nginx"}) {
			t.Fatalf("command = %q %#v, want dnf install -y nginx", gotCommand, gotArgs)
		}
	})

	t.Run("non-root uses non-interactive sudo", func(t *testing.T) {
		var gotCommand string
		var gotArgs []string
		lookPath := func(name string) (string, error) {
			if name == "sudo" {
				return "/usr/bin/sudo", nil
			}
			return "", errors.New("not found")
		}
		run := func(_ context.Context, command string, args ...string) ([]byte, error) {
			gotCommand, gotArgs = command, args
			return nil, nil
		}
		manager := packageManager{name: "yum", path: "/usr/bin/yum"}
		if err := runPackageManagerInstall(context.Background(), manager, 1000, lookPath, run); err != nil {
			t.Fatalf("runPackageManagerInstall() error = %v", err)
		}
		if gotCommand != "/usr/bin/sudo" || !reflect.DeepEqual(gotArgs, []string{"-n", "/usr/bin/yum", "install", "-y", "nginx"}) {
			t.Fatalf("command = %q %#v, want sudo -n yum install -y nginx", gotCommand, gotArgs)
		}
	})

	t.Run("non-root without sudo returns useful error", func(t *testing.T) {
		err := runPackageManagerInstall(context.Background(), packageManager{name: "dnf", path: "/usr/bin/dnf"}, 1000,
			func(string) (string, error) { return "", errors.New("not found") },
			func(context.Context, string, ...string) ([]byte, error) {
				t.Fatal("command should not run")
				return nil, nil
			})
		if err == nil {
			t.Fatal("runPackageManagerInstall() error = nil, want missing sudo error")
		}
	})

	t.Run("includes package manager output on failure", func(t *testing.T) {
		wantErr := errors.New("exit status 1")
		err := runPackageManagerInstall(context.Background(), packageManager{name: "dnf", path: "/usr/bin/dnf"}, 0, nil,
			func(context.Context, string, ...string) ([]byte, error) {
				return []byte("repository unavailable"), wantErr
			})
		if !errors.Is(err, wantErr) || !strings.Contains(err.Error(), "repository unavailable") {
			t.Fatalf("runPackageManagerInstall() error = %v, want wrapped error and command output", err)
		}
	})
}

func TestNginxServiceSystemctlCommands(t *testing.T) {
	binDir := t.TempDir()
	capture := filepath.Join(t.TempDir(), "args")
	// systemctl 与 sudo 桩把参数写入 CAPTURE_FILE；非 root 运行时命令经 sudo -n 转发。
	stub := func(name, body string) {
		if err := os.WriteFile(filepath.Join(binDir, name), []byte(body), 0755); err != nil {
			t.Fatal(err)
		}
	}
	stub("systemctl", "#!/bin/sh\necho \"systemctl $*\" >> \"$CAPTURE_FILE\"\n")
	stub("sudo", "#!/bin/sh\nshift\necho \"$*\" >> \"$CAPTURE_FILE\"\n")
	t.Setenv("PATH", binDir)
	t.Setenv("CAPTURE_FILE", capture)

	ops := []struct {
		name string
		run  func(context.Context) error
		want string
	}{
		{"start", StartNginx, "enable --now nginx"},
		{"stop", StopNginx, "stop nginx"},
		{"restart", RestartNginx, "restart nginx"},
		{"reload", ReloadNginx, "reload nginx"},
	}
	for _, op := range ops {
		t.Run(op.name, func(t *testing.T) {
			if err := op.run(context.Background()); err != nil {
				t.Fatalf("operation error = %v", err)
			}
			data, err := os.ReadFile(capture)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(data), "systemctl "+op.want) {
				t.Fatalf("captured commands = %q, want systemctl %s", data, op.want)
			}
		})
	}
}

func TestNginxServiceRequiresSystemctl(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := StopNginx(context.Background()); err == nil || !strings.Contains(err.Error(), "systemctl") {
		t.Fatalf("StopNginx() error = %v, want missing systemctl error", err)
	}
}

func TestRunPackageManagerRemove(t *testing.T) {
	var gotCommand string
	var gotArgs []string
	run := func(_ context.Context, command string, args ...string) ([]byte, error) {
		gotCommand, gotArgs = command, args
		return nil, nil
	}
	manager := packageManager{name: "dnf", path: "/usr/bin/dnf"}
	if err := runPackageManagerCommand(context.Background(), manager, 0, nil, run, "remove", "-y", "nginx"); err != nil {
		t.Fatalf("runPackageManagerCommand() error = %v", err)
	}
	if gotCommand != "/usr/bin/dnf" || !reflect.DeepEqual(gotArgs, []string{"remove", "-y", "nginx"}) {
		t.Fatalf("command = %q %#v, want dnf remove -y nginx", gotCommand, gotArgs)
	}
}

func TestReadOSRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "os-release")
	if err := os.WriteFile(path, []byte("ID=rocky\nID_LIKE=\"rhel centos fedora\"\nPRETTY_NAME=\"Rocky Linux 9.4 (Blue Onyx)\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := osrelease.Read(path)
	if err != nil {
		t.Fatalf("osrelease.Read() error = %v", err)
	}
	if got["ID"] != "rocky" || got["ID_LIKE"] != "rhel centos fedora" || got["PRETTY_NAME"] != "Rocky Linux 9.4 (Blue Onyx)" {
		t.Fatalf("osrelease.Read() = %#v", got)
	}
}
