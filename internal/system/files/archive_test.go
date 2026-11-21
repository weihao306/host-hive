package files

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"testing"
)

func TestCreateArchiveTGZAndZIP(t *testing.T) {
	root := t.TempDir()
	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("top.txt", "top")
	write(".hidden", "hidden")
	write("sub/nested.txt", "nested")
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sub", "nested.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "sub"), filepath.Join(root, "linkdir")); err != nil {
		t.Fatal(err)
	}
	allowed := func(path string) bool { return PathWithin(path, root) }

	for _, format := range []string{ArchiveFormatTGZ, ArchiveFormatZIP} {
		t.Run(format, func(t *testing.T) {
			dest := filepath.Join(t.TempDir(), "bundle."+format)
			var progress ArchiveProgress
			if err := CreateArchive(context.Background(), root, "top", format, dest, allowed, func(p ArchiveProgress) {
				progress = p
			}); err != nil {
				t.Fatalf("create archive: %v", err)
			}
			entries := readArchive(t, dest, format)
			want := map[string]string{
				"top/top.txt":            "top",
				"top/.hidden":            "hidden",
				"top/sub/nested.txt":     "nested",
				"top/link.txt":           "nested",
				"top/linkdir/nested.txt": "nested",
			}
			for name, content := range want {
				got, ok := entries[name]
				if !ok {
					t.Fatalf("%s missing %q, entries=%v", format, name, sortedKeys(entries))
				}
				if got != content {
					t.Fatalf("%s %q content=%q want %q", format, name, got, content)
				}
			}
			for _, name := range []string{"top/", "top/empty/", "top/sub/", "top/linkdir/"} {
				if _, ok := entries[name]; !ok {
					t.Fatalf("%s missing directory %q, entries=%v", format, name, sortedKeys(entries))
				}
			}
			if progress.Files != 5 || progress.Dirs != 4 {
				t.Fatalf("progress=%+v", progress)
			}
			if progress.Bytes != int64(3+6+6+6+6) {
				// 5 regular files are read: top, .hidden, sub/nested, link.txt, linkdir/nested.
				t.Fatalf("progress bytes=%d", progress.Bytes)
			}
		})
	}
}

func readArchive(t *testing.T, path, format string) map[string]string {
	t.Helper()
	entries := make(map[string]string)
	switch format {
	case ArchiveFormatTGZ:
		file, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer file.Close()
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			t.Fatal(err)
		}
		defer gzipReader.Close()
		reader := tar.NewReader(gzipReader)
		for {
			header, err := reader.Next()
			if errors.Is(err, io.EOF) {
				return entries
			}
			if err != nil {
				t.Fatal(err)
			}
			name := header.Name
			entries[name] = ""
			if header.Typeflag == tar.TypeReg {
				data, err := io.ReadAll(reader)
				if err != nil {
					t.Fatal(err)
				}
				entries[name] = string(data)
			}
		}
	case ArchiveFormatZIP:
		reader, err := zip.OpenReader(path)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		for _, file := range reader.File {
			name := file.Name
			entries[name] = ""
			if file.FileInfo().IsDir() {
				continue
			}
			opened, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			data, err := io.ReadAll(opened)
			opened.Close()
			if err != nil {
				t.Fatal(err)
			}
			entries[name] = string(data)
		}
	}
	return entries
}

func sortedKeys(entries map[string]string) []string {
	keys := make([]string, 0, len(entries))
	for name := range entries {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	return keys
}

func TestCreateArchiveRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "bundle.tgz")
	err := CreateArchive(context.Background(), root, "root", ArchiveFormatTGZ, dest, func(path string) bool {
		return PathWithin(path, root)
	}, nil)
	var pathErr *ArchivePathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("err=%v want ArchivePathError", err)
	}
	if !errors.Is(pathErr.Err, os.ErrPermission) {
		t.Fatalf("err=%v want permission", pathErr.Err)
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial archive left behind: %v", statErr)
	}
}

func TestCreateArchiveRejectsSymlinkCycle(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(root, "a", "loop")); err != nil {
		t.Fatal(err)
	}
	err := CreateArchive(context.Background(), root, "root", ArchiveFormatTGZ, filepath.Join(t.TempDir(), "bundle.tgz"), func(string) bool { return true }, nil)
	var pathErr *ArchivePathError
	if !errors.As(err, &pathErr) || !strings.Contains(pathErr.Err.Error(), "循环") {
		t.Fatalf("err=%v want symlink cycle", err)
	}
}

func TestCreateArchiveRejectsSpecialFile(t *testing.T) {
	root := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(root, "pipe"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := CreateArchive(context.Background(), root, "root", ArchiveFormatTGZ, filepath.Join(t.TempDir(), "bundle.tgz"), func(string) bool { return true }, nil)
	var pathErr *ArchivePathError
	if !errors.As(err, &pathErr) || !strings.Contains(pathErr.Err.Error(), "文件类型") {
		t.Fatalf("err=%v want unsupported type", err)
	}
}

func TestCreateArchiveExcludesScratchRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "host-hive-archives-one", "archive-1"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "host-hive-archives-one", "archive-1", "partial.tgz"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "host-hive-archives-one"), filepath.Join(root, "scratch-link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "bundle.tgz")
	err := CreateArchive(context.Background(), root, "root", ArchiveFormatTGZ, dest, func(string) bool { return true }, nil,
		func(name string) bool { return strings.HasPrefix(filepath.Base(name), ArchiveScratchPrefix) })
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(dest)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	entries := map[string]string{}
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if header.Typeflag == tar.TypeReg {
			content, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			entries[header.Name] = string(content)
		} else {
			entries[header.Name] = ""
		}
	}
	if entries["root/keep.txt"] != "keep" || entries["root/scratch-link/archive-1/partial.tgz"] != "" {
		t.Fatalf("unexpected archive entries: %v", entries)
	}
}

func TestCreateArchiveRejectsSwappedSymlink(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	_, _, err := (&archiveWalk{ctx: context.Background(), allowed: func(string) bool { return true }}).open(filepath.Join(root, "escape"))
	if err == nil {
		t.Fatal("opened a symlinked directory after resolution race")
	}
}

func TestCreateArchiveCancellationRemovesPartialFile(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "data.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dest := filepath.Join(t.TempDir(), "bundle.tgz")
	err := CreateArchive(ctx, root, "root", ArchiveFormatTGZ, dest, func(string) bool { return true }, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err=%v want context.Canceled", err)
	}
	if _, statErr := os.Stat(dest); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("partial archive left behind: %v", statErr)
	}
}
