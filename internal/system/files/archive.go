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
	"strings"
)

// ArchiveFormatTGZ 和 ArchiveFormatZIP 是目录打包下载支持的两种格式。
const (
	ArchiveFormatTGZ = "tgz"
	ArchiveFormatZIP = "zip"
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
func CreateArchive(ctx context.Context, source, topName, format, dest string, allowed func(string) bool, progress func(ArchiveProgress)) error {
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
	info, err := os.Stat(root)
	if err != nil {
		return &ArchivePathError{Path: source, Err: err}
	}
	if !info.IsDir() {
		return fmt.Errorf("not a directory: %s", source)
	}
	if !allowed(root) {
		return &ArchivePathError{Path: source, Err: os.ErrPermission}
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
	state := &archiveWalk{ctx: ctx, allowed: allowed, progress: progress}
	err = state.writeDir(sink, topName, info)
	if err == nil {
		err = state.walk(sink, root, topName, map[string]bool{root: true})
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
	files    int
	dirs     int
	bytes    int64
}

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

// walk 递归处理一个真实目录。stack 保存当前递归路径上已进入的真实目录，
// 用于发现指向祖先目录的符号链接循环。
func (w *archiveWalk) walk(sink archiveSink, dir, archivePath string, stack map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return &ArchivePathError{Path: dir, Err: err}
	}
	for _, entry := range entries {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		visible := filepath.Join(dir, entry.Name())
		resolved, err := filepath.EvalSymlinks(visible)
		if err != nil {
			return &ArchivePathError{Path: visible, Err: err}
		}
		if !w.allowed(resolved) {
			return &ArchivePathError{Path: visible, Err: os.ErrPermission}
		}
		info, err := os.Stat(resolved)
		if err != nil {
			return &ArchivePathError{Path: visible, Err: err}
		}
		name := path.Join(archivePath, entry.Name())
		switch {
		case info.IsDir():
			if stack[resolved] {
				return &ArchivePathError{Path: visible, Err: fmt.Errorf("符号链接循环")}
			}
			if err := w.writeDir(sink, name, info); err != nil {
				return err
			}
			stack[resolved] = true
			err = w.walk(sink, resolved, name, stack)
			delete(stack, resolved)
			if err != nil {
				return err
			}
		case info.Mode().IsRegular():
			if err := w.writeFile(sink, resolved, name, info); err != nil {
				return err
			}
		default:
			return &ArchivePathError{Path: visible, Err: fmt.Errorf("不支持的文件类型")}
		}
	}
	return nil
}

func (w *archiveWalk) writeFile(sink archiveSink, realPath, name string, info os.FileInfo) error {
	file, err := os.Open(realPath)
	if err != nil {
		return &ArchivePathError{Path: realPath, Err: err}
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return &ArchivePathError{Path: realPath, Err: err}
	}
	if !opened.Mode().IsRegular() {
		return &ArchivePathError{Path: realPath, Err: fmt.Errorf("不是普通文件")}
	}
	writer, err := sink.CreateFile(name, opened)
	if err != nil {
		return &ArchivePathError{Path: realPath, Err: err}
	}
	remaining := opened.Size()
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
