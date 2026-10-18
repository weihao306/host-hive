//go:build linux

package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectNginx(t *testing.T) {
	binDir := t.TempDir()
	command := filepath.Join(binDir, "nginx")
	if err := os.WriteFile(command, []byte("#!/bin/sh\necho 'nginx version: nginx/1.26.2' >&2\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir)

	got := detectNginx()
	if !got.Installed {
		t.Fatal("Installed = false, want true")
	}
	if got.Version != "1.26.2" {
		t.Fatalf("Version = %q, want 1.26.2", got.Version)
	}
}

func TestDetectNginxNotInstalled(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if got := detectNginx(); got.Installed || got.Version != "" {
		t.Fatalf("detectNginx() = %#v, want not installed", got)
	}
}
