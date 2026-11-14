package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadFileEntrySymlinkTypes(t *testing.T) {
	root := t.TempDir()
	targetDir := filepath.Join(root, "target-dir")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(root, "target-file")
	if err := os.WriteFile(targetFile, []byte("content"), 0o644); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(root, "dir-link")
	fileLink := filepath.Join(root, "file-link")
	brokenLink := filepath.Join(root, "broken-link")
	for link, target := range map[string]string{
		dirLink: targetDir, fileLink: targetFile, brokenLink: filepath.Join(root, "missing"),
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}

	tests := []struct {
		path               string
		wantDirectory      bool
		wantLinkTargetType string
	}{
		{dirLink, true, "dir"},
		{fileLink, false, "file"},
		{brokenLink, false, ""},
	}
	for _, test := range tests {
		t.Run(filepath.Base(test.path), func(t *testing.T) {
			entry, err := ReadFileEntry(test.path)
			if err != nil {
				t.Fatal(err)
			}
			if entry.Type != "symlink" {
				t.Fatalf("type = %q, want symlink", entry.Type)
			}
			if entry.Directory != test.wantDirectory {
				t.Fatalf("directory = %t, want %t", entry.Directory, test.wantDirectory)
			}
			if entry.LinkTargetType != test.wantLinkTargetType {
				t.Fatalf("linkTargetType = %q, want %q", entry.LinkTargetType, test.wantLinkTargetType)
			}
			if entry.Link == "" {
				t.Fatal("expected symlink target")
			}
		})
	}
}
