package files

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// ArchiveFormatTGZ 和 ArchiveFormatZIP 是目录打包下载支持的两种格式。
const (
	ArchiveFormatTGZ     = "tgz"
	ArchiveFormatZIP     = "zip"
	ArchiveScratchPrefix = "host-hive-archives-"
)

// ArchiveProgress 是打包过程中已处理的项数与已读取的原始字节数。
// 总量在开始前未知，调用方不应据此推算百分比或剩余时间。
type ArchiveProgress struct {
	Files int
	Dirs  int
	Bytes int64
}

// ArchivePathError 指出打包失败时具体的文件系统路径。
type ArchivePathError struct {
	Path string
	Err  error
}

func (e *ArchivePathError) Error() string {
	return fmt.Sprintf("%s: %v", e.Path, e.Err)
}

func (e *ArchivePathError) Unwrap() error { return e.Err }

// ValidArchiveFormat 判断格式名是否受支持。
func ValidArchiveFormat(format string) bool {
	return format == ArchiveFormatTGZ || format == ArchiveFormatZIP
}

// CreateArchive 把 source 目录打包到 dest 文件。包内保留一个与 topName 同名的
// 顶层目录及相对层级，包含空目录与隐藏项；符号链接按目标内容打包并沿用链接
// 名称，循环链接、白名单外目标、特殊文件和读取失败都会终止并返回 ArchivePathError。
// allowed 对每一项解析符号链接后的真实路径做白名单校验；progress 可为 nil。
// 返回错误时已删除未完成的 dest。
func CreateArchive(ctx context.Context, source, topName, format, dest string, allowed func(string) bool, progress func(ArchiveProgress), excluded ...func(string) bool) error {
	if !ValidArchiveFormat(format) {
		return fmt.Errorf("unsupported archive format: %s", format)
	}
	if topName == "" || topName == "." || topName == ".." || strings.ContainsAny(topName, "/\x00") {
		return fmt.Errorf("invalid archive top-level name: %q", topName)
	}
	if allowed == nil {
		allowed = func(string) bool { return true }
	}
	root, err := filepath.EvalSymlinks(source)
	if err != nil {
		return &ArchivePathError{Path: source, Err: err}
	}
	state := &archiveWalk{ctx: ctx, allowed: allowed, progress: progress, excluded: excluded}
	dir, info, err := state.open(root)
	if err != nil {
		return &ArchivePathError{Path: source, Err: err}
	}
	defer dir.Close()
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", source)
	}

	file, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	sink, err := newArchiveSink(file, format)
	if err != nil {
		file.Close()
		os.Remove(dest)
		return err
	}
	err = state.writeDir(sink, topName, info)
	if err == nil {
		err = state.walk(sink, dir, root, topName, []os.FileInfo{info})
	}
	closeErr := sink.Close()
	fileErr := file.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil {
		err = fileErr
	}
	if err != nil {
		os.Remove(dest)
	}
	return err
}

type archiveWalk struct {
	ctx      context.Context
	allowed  func(string) bool
	progress func(ArchiveProgress)
	excluded []func(string) bool
	files    int
	dirs     int
	bytes    int64
}

func (w *archiveWalk) skips(name string) bool {
	return slices.ContainsFunc(w.excluded, func(exclude func(string) bool) bool { return exclude(name) })
}

// open accepts only a canonical, authorized pathname. Reject symlinks at
// every component and reopen the inspected inode, so neither a replacement
// symlink nor a replacement special file can redirect the subsequent read.
func (w *archiveWalk) open(name string) (*os.File, os.FileInfo, error) {
	if !filepath.IsAbs(name) {
		return nil, nil, os.ErrPermission
	}
	fd, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	if name != "/" {
		parts := strings.Split(strings.TrimPrefix(name, "/"), "/")
		for i, part := range parts {
			flags := unix.O_PATH | unix.O_NOFOLLOW | unix.O_CLOEXEC
			if i < len(parts)-1 {
				flags |= unix.O_DIRECTORY
			}
			next, err := unix.Openat(fd, part, flags, 0)
			unix.Close(fd)
			if err != nil {
				return nil, nil, err
			}
			fd = next
		}
	}
	handle := os.NewFile(uintptr(fd), name)
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("不支持的文件类型或路径已变化")
	}
	if w.skips(name) {
		return nil, info, errArchiveExcluded
	}
	if !w.allowed(name) {
		return nil, nil, os.ErrPermission
	}
	file, err := os.Open("/proc/self/fd/" + strconv.Itoa(fd))
	return file, info, err
}

var errArchiveExcluded = errors.New("archive scratch path excluded")

func (w *archiveWalk) report() {
	if w.progress != nil {
		w.progress(ArchiveProgress{Files: w.files, Dirs: w.dirs, Bytes: w.bytes})
	}
}

func (w *archiveWalk) writeDir(sink archiveSink, name string, info os.FileInfo) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	if err := sink.WriteDir(name, info); err != nil {
		return &ArchivePathError{Path: name, Err: err}
	}
	w.dirs++
	w.report()
	return nil
}

// walk 递归处理一个真实目录。stack 保存当前递归路径上已进入的目录身份，
// 用于发现指向祖先目录的符号链接循环。
func (w *archiveWalk) walk(sink archiveSink, opened *os.File, dir, archivePath string, stack []os.FileInfo) error {
	entries, err := opened.ReadDir(-1)
	if err != nil {
		return &ArchivePathError{Path: dir, Err: err}
	}
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, entry := range entries {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		visible := filepath.Join(dir, entry.Name())
		resolved, err := filepath.EvalSymlinks(visible)
		if err != nil {
			return &ArchivePathError{Path: visible, Err: err}
		}
		if w.skips(visible) || w.skips(resolved) {
			continue
		}
		file, info, err := w.open(resolved)
		if err != nil {
			if errors.Is(err, errArchiveExcluded) {
				continue
			}
			return &ArchivePathError{Path: visible, Err: err}
		}
		name := path.Join(archivePath, entry.Name())
		if info.IsDir() {
			if slices.ContainsFunc(stack, func(ancestor os.FileInfo) bool { return os.SameFile(info, ancestor) }) {
				err = &ArchivePathError{Path: visible, Err: fmt.Errorf("符号链接循环")}
			} else if err = w.writeDir(sink, name, info); err == nil {
				err = w.walk(sink, file, resolved, name, append(stack, info))
			}
		} else {
			err = w.writeFile(sink, file, resolved, name, info)
		}
		file.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func (w *archiveWalk) writeFile(sink archiveSink, file *os.File, realPath, name string, info os.FileInfo) error {
	writer, err := sink.CreateFile(name, info)
	if err != nil {
		return &ArchivePathError{Path: realPath, Err: err}
	}
	remaining := info.Size()
	buffer := make([]byte, 256<<10)
	for remaining > 0 {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		chunk := buffer
		if remaining < int64(len(chunk)) {
			chunk = chunk[:remaining]
		}
		read, readErr := file.Read(chunk)
		if read > 0 {
			if _, writeErr := writer.Write(chunk[:read]); writeErr != nil {
				return &ArchivePathError{Path: realPath, Err: writeErr}
			}
			remaining -= int64(read)
			w.bytes += int64(read)
			w.report()
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				// 文件在打包过程中变短；已写入的字节数与头部大小不一致。
				return &ArchivePathError{Path: realPath, Err: fmt.Errorf("文件在打包过程中发生变化")}
			}
			return &ArchivePathError{Path: realPath, Err: readErr}
		}
	}
	w.files++
	w.report()
	return nil
}

type archiveSink interface {
	WriteDir(name string, info os.FileInfo) error
	CreateFile(name string, info os.FileInfo) (io.Writer, error)
	Close() error
}

func newArchiveSink(file *os.File, format string) (archiveSink, error) {
	switch format {
	case ArchiveFormatTGZ:
		gzipWriter := gzip.NewWriter(file)
		return &tarSink{file: file, gzip: gzipWriter, tar: tar.NewWriter(gzipWriter)}, nil
	case ArchiveFormatZIP:
		return &zipSink{writer: zip.NewWriter(file)}, nil
	default:
		return nil, fmt.Errorf("unsupported archive format: %s", format)
	}
}

type tarSink struct {
	file *os.File
	gzip *gzip.Writer
	tar  *tar.Writer
}

func (s *tarSink) WriteDir(name string, info os.FileInfo) error {
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	header.Name = name
	if !strings.HasSuffix(header.Name, "/") {
		header.Name += "/"
	}
	header.Typeflag = tar.TypeDir
	return s.tar.WriteHeader(header)
}

func (s *tarSink) CreateFile(name string, info os.FileInfo) (io.Writer, error) {
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return nil, err
	}
	header.Name = name
	header.Typeflag = tar.TypeReg
	header.Size = info.Size()
	if err := s.tar.WriteHeader(header); err != nil {
		return nil, err
	}
	return s.tar, nil
}

func (s *tarSink) Close() error {
	if err := s.tar.Close(); err != nil {
		return err
	}
	return s.gzip.Close()
}

type zipSink struct {
	writer *zip.Writer
}

func (s *zipSink) WriteDir(name string, info os.FileInfo) error {
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	header.Name = name
	if !strings.HasSuffix(header.Name, "/") {
		header.Name += "/"
	}
	header.Method = zip.Store
	_, err = s.writer.CreateHeader(header)
	return err
}

func (s *zipSink) CreateFile(name string, info os.FileInfo) (io.Writer, error) {
	header, err := zip.FileInfoHeader(info)
	if err != nil {
		return nil, err
	}
	header.Name = name
	header.Method = zip.Deflate
	return s.writer.CreateHeader(header)
}

func (s *zipSink) Close() error {
	return s.writer.Close()
}
