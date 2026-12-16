package files

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
)

const uploadChunkSize = 4 << 20
const uploadMaxSize int64 = 2 << 30

// lockedUpload rechecks access on every operation; callers hold uploadMu.
func (s *Handler) lockedUpload(c *gin.Context) (*fileUpload, bool) {
	if c.Request.Method != http.MethodGet && !httpguard.RequireSameOrigin(c) {
		return nil, false
	}
	u := s.uploads[c.Param("uploadID")]
	if u == nil || u.nodeID != c.Param("id") {
		respond.Error(c, 404, "上传会话不存在或已过期")
		return nil, false
	}
	if !time.Now().Before(u.expiresAt) {
		s.removeUpload(c.Param("uploadID"))
		respond.Error(c, 404, "上传会话已过期")
		return nil, false
	}
	a, settings, ok := s.uploadDirectory(c, u.path)
	if !ok {
		return nil, false
	}
	if u.result != nil {
		if !writableUploadPath(settings, u.result.Path) {
			writeFileAccessError(c, errFilePathDenied)
			return nil, false
		}
		return u, true
	}
	current, err := os.Stat(a.RealPath)
	held, heldErr := u.root.Stat(".")
	if err != nil || heldErr != nil || !os.SameFile(current, held) {
		respond.Error(c, 409, "上传目录已被移动或替换，请取消后重新上传")
		return nil, false
	}
	if !writableUploadPath(settings, filepath.Join(u.path, u.name)) || !writableUploadPath(settings, filepath.Join(u.root.Name(), u.name)) {
		writeFileAccessError(c, errFilePathDenied)
		return nil, false
	}
	// Resetting the timer preserves pause/retry without keeping abandoned files forever.
	u.expiresAt = time.Now().Add(uploadLifetime)
	u.timer.Reset(uploadLifetime)
	return u, true
}

// GetFileUpload returns the server-confirmed resume offset.
// @Summary 读取上传进度
// @Description 返回已确认偏移；要求管理员会话。仅支持当前服务生命周期内的续传。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param uploadID path string true "上传 ID"
// @Success 200 {object} FileUploadResult
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Failure 404 {object} apiError
// @Failure 409 {object} apiError "上传目录已被移动或替换"
// @Failure 503 {object} apiError
// @Failure 504 {object} apiError
// @Router /api/nodes/{id}/files/uploads/{uploadID} [get]
func (s *Handler) GetFileUpload(c *gin.Context) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	u, ok := s.lockedUpload(c)
	if ok {
		if u.result != nil {
			c.JSON(200, u.result)
			return
		}
		c.JSON(200, FileUploadResult{ID: c.Param("uploadID"), Offset: u.offset, ChunkSize: uploadChunkSize})
	}
}

// WriteFileUpload appends exactly one chunk at the expected offset.
// @Summary 上传文件分块
// @Tags 文件
// @Accept octet-stream
// @Produce json
// @Param id path string true "节点 ID"
// @Param uploadID path string true "上传 ID"
// @Param offset query integer true "分块起始字节偏移"
// @Param chunk body string true "二进制分块，最大 4 MiB"
// @Success 200 {object} FileUploadResult
// @Failure 400 {object} apiError
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Failure 404 {object} apiError
// @Failure 409 {object} apiError
// @Failure 413 {object} apiError
// @Failure 503 {object} apiError
// @Failure 504 {object} apiError
// @Router /api/nodes/{id}/files/uploads/{uploadID} [put]
func (s *Handler) WriteFileUpload(c *gin.Context) {
	s.uploadMu.Lock()
	u, ok := s.lockedUpload(c)
	if !ok {
		s.uploadMu.Unlock()
		return
	}
	if u.result != nil {
		s.uploadMu.Unlock()
		respond.Error(c, 409, "上传已经完成")
		return
	}
	offset, err := strconv.ParseInt(c.Query("offset"), 10, 64)
	if err != nil || offset != u.offset {
		s.uploadMu.Unlock()
		respond.Error(c, 409, "分块偏移不一致，请重新读取上传进度")
		return
	}
	s.uploadMu.Unlock()
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, uploadChunkSize))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			respond.Error(c, 413, "分块超过 4 MiB")
		} else {
			respond.Error(c, 400, "分块读取失败")
		}
		return
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	current, ok := s.lockedUpload(c)
	if !ok {
		return
	}
	if current != u || u.result != nil || u.offset != offset {
		respond.Error(c, 409, "分块偏移已变化，请重新读取上传进度")
		return
	}
	if len(data) == 0 || int64(len(data)) > u.size-u.offset {
		respond.Error(c, 400, "分块大小与声明的文件大小不符")
		return
	}
	if _, err = u.file.WriteAt(data, u.offset); err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	u.digest.Write(data)
	u.offset += int64(len(data))
	c.JSON(200, FileUploadResult{ID: c.Param("uploadID"), Offset: u.offset, ChunkSize: uploadChunkSize})
}

// CompleteFileUpload atomically publishes the file.
// @Summary 完成上传
// @Description 全部分块到齐后原子发布文件，返回最终路径和 SHA-256。覆盖拒绝只读文件及符号链接；保留两者追加 -1、-2 后缀；跳过返回 skipped。不会保留服务重启前的会话。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param uploadID path string true "上传 ID"
// @Success 200 {object} FileUploadResult
// @Failure 400 {object} apiError
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Failure 404 {object} apiError
// @Failure 409 {object} apiError
// @Failure 503 {object} apiError
// @Failure 504 {object} apiError
// @Router /api/nodes/{id}/files/uploads/{uploadID}/complete [post]
func (s *Handler) CompleteFileUpload(c *gin.Context) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	u, ok := s.lockedUpload(c)
	if !ok {
		return
	}
	if u.result != nil {
		c.JSON(200, u.result)
		return
	}
	if u.offset != u.size {
		respond.Error(c, 409, "文件尚未传输完成")
		return
	}
	if u.uid >= 0 {
		if err := u.file.Chown(u.uid, u.gid); err != nil {
			writeFileAccessFSError(c, err)
			return
		}
	}
	if err := u.file.Chmod(u.mode); err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if !u.modified.IsZero() {
		stamp := syscall.Timeval{Sec: u.modified.Unix(), Usec: int64(u.modified.Nanosecond() / 1000)}
		if err := syscall.Futimes(int(u.file.Fd()), []syscall.Timeval{stamp, stamp}); err != nil {
			writeFileAccessFSError(c, err)
			return
		}
	}
	if err := u.file.Sync(); err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	info, statErr := u.file.Stat()
	tempInfo, tempErr := u.root.Lstat(u.temp)
	if statErr != nil || tempErr != nil || !os.SameFile(info, tempInfo) || !tempInfo.Mode().IsRegular() {
		respond.Error(c, 409, "上传临时文件已被替换，请取消后重新上传")
		return
	}
	name, status := u.name, "completed"
	if u.policy == "overwrite" {
		info, err := u.root.Lstat(name)
		if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0222 == 0) {
			respond.Error(c, 403, "不能覆盖只读文件、目录或符号链接")
			return
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			writeFileAccessFSError(c, err)
			return
		}
		if err := u.root.Rename(u.temp, name); err != nil {
			writeFileAccessFSError(c, err)
			return
		}
	} else {
		for index := 0; ; index++ {
			if index > 10000 {
				respond.Error(c, 409, "同名文件过多，请重命名后上传")
				return
			}
			if index > 0 {
				ext := filepath.Ext(u.name)
				name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(u.name, ext), index, ext)
			}
			// Every generated name must respect more specific read-only whitelist rules.
			settings, err := s.fileSettingsFor(c, u.nodeID)
			if err != nil {
				respond.Error(c, 500, "无法读取文件设置")
				return
			}
			if !writableUploadPath(settings, filepath.Join(u.path, name)) || !writableUploadPath(settings, filepath.Join(u.root.Name(), name)) {
				writeFileAccessError(c, errFilePathDenied)
				return
			}
			err = u.root.Link(u.temp, name)
			if errors.Is(err, os.ErrExist) {
				if u.policy == "skip" {
					status = "skipped"
					break
				}
				continue
			}
			if err != nil {
				writeFileAccessFSError(c, err)
				return
			}
			break
		}
	}
	result := FileUploadResult{ID: c.Param("uploadID"), Offset: u.offset, Path: filepath.Join(u.path, name), Status: status, SHA256: hex.EncodeToString(u.digest.Sum(nil))}
	// Retain a bounded completion receipt so a lost response cannot publish twice on retry.
	u.result = &result
	u.file.Close()
	u.file = nil
	u.root.Remove(u.temp)
	u.root.Close()
	u.root = nil
	c.JSON(200, result)
}

// CancelFileUpload removes a partial upload.
// @Summary 取消上传并清理临时文件
// @Tags 文件
// @Param id path string true "节点 ID"
// @Param uploadID path string true "上传 ID"
// @Success 204
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Failure 404 {object} apiError
// @Failure 503 {object} apiError
// @Failure 504 {object} apiError
// @Router /api/nodes/{id}/files/uploads/{uploadID} [delete]
func (s *Handler) CancelFileUpload(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	u := s.uploads[c.Param("uploadID")]
	if u == nil || u.nodeID != c.Param("id") {
		respond.Error(c, 404, "上传会话不存在")
		return
	}
	s.removeUpload(c.Param("uploadID"))
	c.Status(204)
}

// CreateFileDirectory creates a single child directory for the upload picker.
// @Summary 新建上传目录
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body FileDirectoryInput true "新目录绝对路径，父目录必须存在"
// @Success 201 {object} FileDirectoryInput
// @Failure 400 {object} apiError
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Failure 404 {object} apiError
// @Failure 409 {object} apiError
// @Failure 503 {object} apiError
// @Failure 504 {object} apiError
// @Router /api/nodes/{id}/files/directories [post]
func (s *Handler) CreateFileDirectory(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var input FileDirectoryInput
	if c.ShouldBindJSON(&input) != nil || !filepath.IsAbs(input.Path) || strings.ContainsRune(input.Path, 0) || filepath.Clean(input.Path) == "/" {
		respond.Error(c, 400, "目录路径无效")
		return
	}
	path := filepath.Clean(input.Path)
	a, settings, ok := s.uploadDirectory(c, filepath.Dir(path))
	if !ok {
		return
	}
	if !writableUploadPath(settings, path) || !writableUploadPath(settings, filepath.Join(a.RealPath, filepath.Base(path))) {
		writeFileAccessError(c, errFilePathDenied)
		return
	}
	root, err := os.OpenRoot(a.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	defer root.Close()
	if err = root.Mkdir(filepath.Base(path), 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			respond.Error(c, 409, "目录或同名文件已存在")
		} else {
			writeFileAccessFSError(c, err)
		}
		return
	}
	c.JSON(201, FileDirectoryInput{Path: path})
}
