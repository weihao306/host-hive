package system

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// ErrFileDirSizeLimit 表示递归统计目录大小时达到条目上限，结果是已统计的部分。
var ErrFileDirSizeLimit = errors.New("directory size limit reached")

// MaxFileContentSize 是文件编辑器允许读取和写回的最大文件字节数；
// 超过该大小的文件仍可浏览和下载，但编辑器以只读方式打开或直接拒绝。
const MaxFileContentSize = 5 << 20

// MaxFilePreviewSize bounds read-only previews of larger files.
const MaxFilePreviewSize = 512 << 10

// FileContentResult 是编辑器读取文件内容的结果。Editable 为 false 时
// Reason 说明原因（too_large 或 binary）；too_large 带有界文本预览，binary 不返回内容。
type FileContentResult struct {
	Content  string
	Size     int64
	Editable bool
	Reason   string
}

// ReadFileContent 读取普通文件内容供编辑器使用。超过 5 MiB 返回有界文本预览；内容中
// 检出 NUL 字节（视为二进制）时返回不可编辑结果，不返回内容。
func ReadFileContent(path string) (FileContentResult, error) {
	info, err := os.Stat(path)
	if err != nil {
		return FileContentResult{}, err
	}
	if !info.Mode().IsRegular() {
		return FileContentResult{}, fmt.Errorf("not a regular file: %s", path)
	}
	file, err := os.Open(path)
	if err != nil {
		return FileContentResult{}, err
	}
	defer file.Close()
	limit := int64(MaxFileContentSize + 1)
	if info.Size() > MaxFileContentSize {
		limit = MaxFilePreviewSize
	}
	data, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return FileContentResult{}, err
	}
	tooLarge := info.Size() > MaxFileContentSize || len(data) > MaxFileContentSize
	if tooLarge {
		if len(data) > MaxFilePreviewSize {
			data = data[:MaxFilePreviewSize]
		}
		// A bounded preview may end inside a UTF-8 rune.
		end := len(data)
		for end > 0 && end > len(data)-utf8.UTFMax && !utf8.RuneStart(data[end-1]) {
			end--
		}
		if end > 0 && !utf8.Valid(data[end-1:]) {
			data = data[:end-1]
		}
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		return FileContentResult{Size: info.Size(), Reason: "binary"}, nil
	}
	if tooLarge {
		return FileContentResult{Content: string(data), Size: info.Size(), Reason: "too_large"}, nil
	}
	return FileContentResult{Content: string(data), Size: info.Size(), Editable: true}, nil
}

// CreateFileContentAtomic publishes a complete file without overwriting an
// existing destination. The temporary file and destination share a directory.
func CreateFileContentAtomic(path string, content []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".host-hive-edit-*")
	if err != nil {
		return err
	}
	name := temp.Name()
	defer os.Remove(name)
	if _, err := temp.Write(content); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Link(name, path)
}

// WriteFileContentAtomic 原子写回文件内容：先写入同目录临时文件，
// 保留原文件的权限与属主，再重命名替换，避免写入中途失败留下半截文件。
func WriteFileContentAtomic(path string, content []byte, expectedModTime time.Time) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	temp, err := os.CreateTemp(dir, ".host-hive-edit-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	cleanup := func() {
		_ = temp.Close()
		_ = os.Remove(tempName)
	}
	if _, err := temp.Write(content); err != nil {
		cleanup()
		return err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		// 非 root 时 chown 会失败，属主保持为运行身份即可。
		_ = os.Chown(tempName, int(stat.Uid), int(stat.Gid))
	}
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
		cleanup()
		return err
	}
	if err := temp.Close(); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	current, err := os.Stat(path)
	if err != nil {
		_ = os.Remove(tempName)
		return err
	}
	if !current.ModTime().Equal(expectedModTime) {
		_ = os.Remove(tempName)
		return ErrFileChanged
	}
	if err := os.Rename(tempName, path); err != nil {
		_ = os.Remove(tempName)
		return err
	}
	return nil
}

// ErrFileChanged 表示原子替换前文件又被其他进程修改。
var ErrFileChanged = errors.New("file changed during save")

// maxFileSizeEntries 限制一次目录大小统计遍历的条目数，避免在超大目录上长时间阻塞。
const maxFileSizeEntries = 200_000

// FileEntryInfo 是从文件系统读取的单个条目。Path 是拼接后的绝对路径，
// 符号链接不跟随解析，Link 保存链接目标原文，LinkTargetType 保存跟随解析后
// 目标的类型（dir、file 或 other），目标不存在（悬挂链接）时为空。
type FileEntryInfo struct {
	Name           string
	Path           string
	Type           string
	Size           int64
	Mode           string
	Owner          string
	Group          string
	ModifiedAt     time.Time
	Hidden         bool
	Link           string
	Directory      bool
	LinkTargetType string
}

// FileMountInfo 是路径所在文件系统的挂载点和容量。
type FileMountInfo struct {
	Path           string
	FSType         string
	TotalBytes     uint64
	UsedBytes      uint64
	AvailableBytes uint64
}

// ListDirectory 读取目录内容并按「目录在前、名称升序」排序。
// 传入 dir 必须是已校验过的绝对路径；返回的第二项是被隐藏过滤掉的条目数。
func ListDirectory(dir string, showHidden bool) ([]FileEntryInfo, int, error) {
	items, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, err
	}
	entries := make([]FileEntryInfo, 0, len(items))
	hidden := 0
	for _, item := range items {
		hiddenItem := strings.HasPrefix(item.Name(), ".")
		if hiddenItem && !showHidden {
			hidden++
			continue
		}
		info, err := ReadFileEntry(filepath.Join(dir, item.Name()))
		if err != nil {
			// 读取单项属性失败（例如并发删除）时跳过该项，不影响整个目录。
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return nil, 0, err
		}
		entries = append(entries, info)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		left, right := entries[i], entries[j]
		if (left.Type == "dir") != (right.Type == "dir") {
			return left.Type == "dir"
		}
		return strings.ToLower(left.Name) < strings.ToLower(right.Name)
	})
	return entries, hidden, nil
}

// ReadFileEntry 读取单个路径的属性（不跟随符号链接）。
func ReadFileEntry(path string) (FileEntryInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return FileEntryInfo{}, err
	}
	entry := FileEntryInfo{
		Name:       info.Name(),
		Path:       path,
		Size:       info.Size(),
		ModifiedAt: info.ModTime(),
		Hidden:     strings.HasPrefix(info.Name(), "."),
	}
	switch {
	case info.IsDir():
		entry.Type = "dir"
		entry.Size = 0
	case info.Mode()&os.ModeSymlink != 0:
		entry.Type = "symlink"
		if target, err := os.Readlink(path); err == nil {
			entry.Link = target
		}
		if targetInfo, err := os.Stat(path); err == nil {
			switch {
			case targetInfo.IsDir():
				entry.Directory = true
				entry.LinkTargetType = "dir"
			case targetInfo.Mode().IsRegular():
				entry.LinkTargetType = "file"
			default:
				entry.LinkTargetType = "other"
			}
		}
	default:
		if info.Mode().IsRegular() {
			entry.Type = "file"
		} else {
			entry.Type = "other"
		}
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok {
		entry.Mode = formatFileMode(stat.Mode)
		entry.Owner = lookupUserName(stat.Uid)
		entry.Group = lookupGroupName(stat.Gid)
	} else {
		entry.Mode = formatFileMode(uint32(info.Mode().Perm()))
		entry.Owner = "—"
		entry.Group = "—"
	}
	return entry, nil
}

// DirectorySummary 递归统计目录内容；达到条目上限时返回 ErrFileDirSizeLimit
// 以及已统计部分，调用方据此提示「统计未完成」。
func DirectorySummary(dir string) (files, dirs int, total int64, err error) {
	visited := 0
	walkErr := filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrPermission) {
				return nil
			}
			return walkErr
		}
		if path == dir {
			return nil
		}
		visited++
		if visited > maxFileSizeEntries {
			return ErrFileDirSizeLimit
		}
		info, err := entry.Info()
		if err != nil {
			return nil
		}
		if entry.IsDir() {
			dirs++
			return nil
		}
		if info.Mode().IsRegular() {
			files++
			total += info.Size()
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, ErrFileDirSizeLimit) {
		return files, dirs, total, walkErr
	}
	return files, dirs, total, walkErr
}

// MountInfo 返回路径所在文件系统的挂载点、类型和容量。挂载点取自
// /proc/self/mountinfo 中最长前缀匹配；无法读取时回落到路径本身。
func MountInfo(path string) (FileMountInfo, error) {
	mountPoint, fsType := findMountPoint(path)
	mount := FileMountInfo{Path: mountPoint, FSType: fsType}
	var stat syscall.Statfs_t
	statPath := mountPoint
	if statPath == "" {
		statPath = path
		mount.Path = path
	}
	if err := syscall.Statfs(statPath, &stat); err != nil {
		return mount, err
	}
	blockSize := uint64(stat.Bsize)
	mount.TotalBytes = stat.Blocks * blockSize
	mount.UsedBytes = (stat.Blocks - stat.Bfree) * blockSize
	mount.AvailableBytes = stat.Bavail * blockSize
	return mount, nil
}

func findMountPoint(path string) (string, string) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return "", ""
	}
	bestMount := ""
	bestType := ""
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		separator := -1
		for index := 5; index < len(fields); index++ {
			if fields[index] == "-" {
				separator = index
				break
			}
		}
		if separator < 0 || separator+1 >= len(fields) {
			continue
		}
		mountPoint := unescapeMountField(fields[4])
		if !PathWithin(path, mountPoint) {
			continue
		}
		if len(mountPoint) > len(bestMount) || (bestMount != "" && len(mountPoint) == len(bestMount) && mountPoint < bestMount) {
			bestMount = mountPoint
			bestType = fields[separator+1]
		}
	}
	return bestMount, bestType
}

// unescapeMountField 还原 mountinfo 中的八进制转义（如 \040 表示空格）。
func unescapeMountField(value string) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	var builder strings.Builder
	for index := 0; index < len(value); index++ {
		if value[index] == '\\' && index+3 < len(value) {
			if parsed, err := strconv.ParseUint(value[index+1:index+4], 8, 8); err == nil {
				builder.WriteByte(byte(parsed))
				index += 3
				continue
			}
		}
		builder.WriteByte(value[index])
	}
	return builder.String()
}

// PathWithin 判断 path 是否等于 root 或位于 root 目录下，前缀按路径边界比较。
func PathWithin(path, root string) bool {
	if root == "" {
		return false
	}
	if root == "/" {
		return strings.HasPrefix(path, "/")
	}
	return path == root || strings.HasPrefix(path, root+"/")
}

func formatFileMode(mode uint32) string {
	perm := mode & 0o7777
	if perm > 0o777 {
		return fmt.Sprintf("%04o", perm)
	}
	return fmt.Sprintf("%03o", perm)
}

// lookupUserName / lookupGroupName 使用 NSS 解析 UID/GID；解析失败时显示数字，
// 避免因容器内缺少 passwd 条目而无法列出目录。
func lookupUserName(uid uint32) string {
	value := strconv.FormatUint(uint64(uid), 10)
	if entry, err := user.LookupId(value); err == nil && entry.Username != "" {
		return entry.Username
	}
	return value
}

func lookupGroupName(gid uint32) string {
	value := strconv.FormatUint(uint64(gid), 10)
	if entry, err := user.LookupGroupId(value); err == nil && entry.Name != "" {
		return entry.Name
	}
	return value
}
