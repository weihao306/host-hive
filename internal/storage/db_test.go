package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenRestrictsDatabasePermissions(t *testing.T) {
	path := filepath.Join(t.TempDir(), "host-hive.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}

	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Close(); err != nil {
			t.Errorf("close store: %v", err)
		}
	}()

	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		info, err := os.Stat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("stat %s: %v", name, err)
		}
		if mode := info.Mode().Perm(); mode != 0o600 {
			t.Errorf("%s mode = %o, want 600", name, mode)
		}
	}
}

// TestDatabaseFileSizeReporting: file-backed stores report their SQLite file size
// (used by monitoring status 「存储占用」); :memory: and file: DSNs must report 0
// so the page shows 「未统计」 instead of a fake number.
func TestDatabaseFileSizeReporting(t *testing.T) {
	path := filepath.Join(t.TempDir(), "monitoring.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("open file store: %v", err)
	}
	defer store.Close()
	if store.DatabaseFileSize() == 0 {
		t.Fatal("file store reports zero size after open+migrate")
	}

	memory, err := Open(":memory:")
	if err != nil {
		t.Fatalf("open memory store: %v", err)
	}
	defer memory.Close()
	if memory.DatabaseFileSize() != 0 {
		t.Fatalf("memory store size = %d, want 0 (未统计)", memory.DatabaseFileSize())
	}
}
