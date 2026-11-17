package files

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/pkg/types"
)

const uploadChunkSize = 4 << 20
const uploadMaxSize int64 = 2 << 30
const uploadLifetime = 30 * time.Minute

type fileUpload struct {
	nodeID, path, name, temp, policy string
	root                             *os.Root
	file                             *os.File
	size, offset                     int64
	modified                         time.Time
	mode                             os.FileMode
	uid, gid                         int
	digest                           hash.Hash
	timer                            *time.Timer
	expiresAt                        time.Time
	result                           *FileUploadResult
}

type FileUploadInput struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Policy     string `json:"policy"`
	ModifiedMS int64  `json:"modified_ms"`
	Mode       string `json:"mode"`
	OwnerWWW   bool   `json:"owner_www"`
} // @name server.FileUploadInput

type FileUploadResult struct {
	ID        string `json:"id"`
	Offset    int64  `json:"offset"`
	ChunkSize int    `json:"chunk_size"`
	Path      string `json:"path,omitempty"`
	Status    string `json:"status,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
} // @name server.FileUploadResult

type FileDirectoryInput struct {
	Path string `json:"path"`
} // @name server.FileDirectoryInput

// uploadDirectory validates both the visible path and the resolved writable directory.
func (s *Handler) uploadDirectory(c *gin.Context, path string) (fileAccess, types.FileSettings, bool) {
	if c.Request.Method != http.MethodGet && !httpguard.SameOrigin(c) {
		c.JSON(403, gin.H{"error": "request origin rejected"})
		return fileAccess{}, types.FileSettings{}, false
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return fileAccess{}, types.FileSettings{}, false
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(500, gin.H{"error": "无法读取文件设置"})
		return fileAccess{}, settings, false
	}
	if !filepath.IsAbs(path) {
		writeFileAccessError(c, errFilePathInvalid)
		return fileAccess{}, settings, false
	}
	a, err := resolveFileAccess(settings, path)
	if err != nil {
		writeFileAccessError(c, err)
		return a, settings, false
	}
	rule, allowed := whitelistRule(settings.Whitelist, a.RealPath)
	if a.ReadOnly || !allowed || rule.ReadOnly {
		writeFileAccessError(c, errFilePathDenied)
		return a, settings, false
	}
	info, err := os.Stat(a.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return a, settings, false
	}
	if !info.IsDir() {
		c.JSON(400, gin.H{"error": "目标路径不是目录"})
		return a, settings, false
	}
	return a, settings, true
}

func validUploadName(name string) bool {
	if name == "" || filepath.IsAbs(name) || strings.ContainsAny(name, "\\\x00") || len(name) > 4096 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func writableUploadPath(settings types.FileSettings, path string) bool {
	rule, ok := whitelistRule(settings.Whitelist, path)
	return settings.Enabled && ok && !rule.ReadOnly
}

// CreateFileUpload starts a bounded, expiring upload session on the owning host.
// @Summary 创建文件上传会话
// @Description 本机及 Agent 节点，单文件最大 2 GiB，每个执行端最多 50 个活动会话；4 MiB 分块，空闲 30 分钟过期。name 为相对文件路径，文件夹上传会创建其中的子目录；path 必须已存在。要求同源 Origin 和可写白名单。policy 为 keep_both、overwrite 或 skip；mode 可选三/四位八进制权限，owner_www 要求目标节点存在 www 用户和组。Agent 通过 WSS 文件通道执行，断线清理未完成会话，未连接返回 503，超时返回 504。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body FileUploadInput true "上传元数据"
// @Success 201 {object} FileUploadResult
// @Failure 400 {object} apiError
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Failure 404 {object} apiError
// @Failure 413 {object} apiError
// @Failure 429 {object} apiError
// @Failure 503 {object} apiError
// @Failure 504 {object} apiError
// @Router /api/nodes/{id}/files/uploads [post]
func (s *Handler) CreateFileUpload(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	var input FileUploadInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if c.ShouldBindJSON(&input) != nil || !validUploadName(input.Name) || input.Size < 0 || input.ModifiedMS < 0 {
		c.JSON(400, gin.H{"error": "上传元数据无效"})
		return
	}
	if input.Size > uploadMaxSize {
		c.JSON(413, gin.H{"error": "单文件上限为 2 GiB"})
		return
	}
	if input.Policy != "keep_both" && input.Policy != "overwrite" && input.Policy != "skip" {
		c.JSON(400, gin.H{"error": "同名文件策略无效"})
		return
	}
	mode := uint64(0600)
	if input.Mode != "" {
		var err error
		mode, err = strconv.ParseUint(input.Mode, 8, 12)
		if err != nil || mode > 0777 || len(input.Mode) < 3 || len(input.Mode) > 4 {
			c.JSON(400, gin.H{"error": "权限必须为 0000–0777 的八进制数"})
			return
		}
	}
	uid, gid := -1, -1
	if input.OwnerWWW {
		u, e := user.Lookup("www")
		g, e2 := user.LookupGroup("www")
		if e != nil || e2 != nil {
			c.JSON(400, gin.H{"error": "节点上不存在 www 用户或 www 组"})
			return
		}
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(g.Gid)
	}
	a, settings, ok := s.uploadDirectory(c, input.Path)
	if !ok {
		return
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	active := 0
	for id, upload := range s.uploads {
		if upload.result == nil {
			active++
		} else if len(s.uploads) >= 150 {
			s.removeUpload(id)
		}
	}
	if active >= 50 {
		c.JSON(429, gin.H{"error": "最多 50 个活动上传，请取消或完成已有上传"})
		return
	}
	root, err := os.OpenRoot(a.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	// Traverse one directory at a time and reject links, including links inside the whitelist.
	parts := strings.Split(input.Name, "/")
	visible, real := a.Path, a.RealPath
	for _, part := range parts[:len(parts)-1] {
		visible = filepath.Join(visible, part)
		real = filepath.Join(real, part)
		if !writableUploadPath(settings, visible) || !writableUploadPath(settings, real) {
			root.Close()
			writeFileAccessError(c, errFilePathDenied)
			return
		}
		err = root.Mkdir(part, 0700)
		if err != nil && !errors.Is(err, os.ErrExist) {
			root.Close()
			writeFileAccessFSError(c, err)
			return
		}
		info, e := root.Lstat(part)
		if e != nil || !info.IsDir() {
			root.Close()
			c.JSON(400, gin.H{"error": "上传子路径必须是普通目录，不能是符号链接"})
			return
		}
		next, e := root.OpenRoot(part)
		root.Close()
		if e != nil {
			writeFileAccessFSError(c, e)
			return
		}
		root = next
	}
	name := parts[len(parts)-1]
	if !writableUploadPath(settings, filepath.Join(visible, name)) || !writableUploadPath(settings, filepath.Join(real, name)) {
		root.Close()
		writeFileAccessError(c, errFilePathDenied)
		return
	}
	id := hex.EncodeToString(randomUploadBytes())
	temp := ".host-hive-upload-" + id
	file, err := root.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		root.Close()
		writeFileAccessFSError(c, err)
		return
	}
	u := &fileUpload{nodeID: c.Param("id"), path: visible, name: name, temp: temp, policy: input.Policy, root: root, file: file, size: input.Size, mode: os.FileMode(mode), uid: uid, gid: gid, digest: sha256.New()}
	if input.ModifiedMS > 0 {
		u.modified = time.UnixMilli(input.ModifiedMS)
	}
	if s.uploads == nil {
		s.uploads = map[string]*fileUpload{}
	}
	s.uploads[id] = u
	u.expiresAt = time.Now().Add(uploadLifetime)
	u.timer = time.AfterFunc(uploadLifetime, func() { s.expireUpload(id) })
	c.JSON(201, FileUploadResult{ID: id, ChunkSize: uploadChunkSize})
}

func randomUploadBytes() []byte {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

func (s *Handler) removeUpload(id string) {
	u := s.uploads[id]
	if u == nil {
		return
	}
	u.timer.Stop()
	if u.file != nil {
		u.file.Close()
	}
	if u.root != nil {
		u.root.Remove(u.temp)
		u.root.Close()
	}
	delete(s.uploads, id)
}

func (s *Handler) expireUpload(id string) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	u := s.uploads[id]
	if u == nil {
		return
	}
	// A callback may already be waiting for the lock when a request extends the deadline.
	if remaining := time.Until(u.expiresAt); remaining > 0 {
		u.timer.Reset(remaining)
		return
	}
	s.removeUpload(id)
}

// lockedUpload rechecks access on every operation; callers hold uploadMu.
func (s *Handler) lockedUpload(c *gin.Context) (*fileUpload, bool) {
	if c.Request.Method != http.MethodGet && !httpguard.SameOrigin(c) {
		c.JSON(403, gin.H{"error": "request origin rejected"})
		return nil, false
	}
	u := s.uploads[c.Param("uploadID")]
	if u == nil || u.nodeID != c.Param("id") {
		c.JSON(404, gin.H{"error": "上传会话不存在或已过期"})
		return nil, false
	}
	if !time.Now().Before(u.expiresAt) {
		s.removeUpload(c.Param("uploadID"))
		c.JSON(404, gin.H{"error": "上传会话已过期"})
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
		c.JSON(409, gin.H{"error": "上传目录已被移动或替换，请取消后重新上传"})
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
		c.JSON(409, gin.H{"error": "上传已经完成"})
		return
	}
	offset, err := strconv.ParseInt(c.Query("offset"), 10, 64)
	if err != nil || offset != u.offset {
		s.uploadMu.Unlock()
		c.JSON(409, gin.H{"error": "分块偏移不一致，请重新读取上传进度"})
		return
	}
	s.uploadMu.Unlock()
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, uploadChunkSize))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			c.JSON(413, gin.H{"error": "分块超过 4 MiB"})
		} else {
			c.JSON(400, gin.H{"error": "分块读取失败"})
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
		c.JSON(409, gin.H{"error": "分块偏移已变化，请重新读取上传进度"})
		return
	}
	if len(data) == 0 || int64(len(data)) > u.size-u.offset {
		c.JSON(400, gin.H{"error": "分块大小与声明的文件大小不符"})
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
		c.JSON(409, gin.H{"error": "文件尚未传输完成"})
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
		c.JSON(409, gin.H{"error": "上传临时文件已被替换，请取消后重新上传"})
		return
	}
	name, status := u.name, "completed"
	if u.policy == "overwrite" {
		info, err := u.root.Lstat(name)
		if err == nil && (!info.Mode().IsRegular() || info.Mode().Perm()&0222 == 0) {
			c.JSON(403, gin.H{"error": "不能覆盖只读文件、目录或符号链接"})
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
				c.JSON(409, gin.H{"error": "同名文件过多，请重命名后上传"})
				return
			}
			if index > 0 {
				ext := filepath.Ext(u.name)
				name = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(u.name, ext), index, ext)
			}
			// Every generated name must respect more specific read-only whitelist rules.
			settings, err := s.fileSettingsFor(c, u.nodeID)
			if err != nil {
				c.JSON(500, gin.H{"error": "无法读取文件设置"})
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
	if !httpguard.SameOrigin(c) {
		c.JSON(403, gin.H{"error": "request origin rejected"})
		return
	}
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	u := s.uploads[c.Param("uploadID")]
	if u == nil || u.nodeID != c.Param("id") {
		c.JSON(404, gin.H{"error": "上传会话不存在"})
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
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var input FileDirectoryInput
	if c.ShouldBindJSON(&input) != nil || !filepath.IsAbs(input.Path) || strings.ContainsRune(input.Path, 0) || filepath.Clean(input.Path) == "/" {
		c.JSON(400, gin.H{"error": "目录路径无效"})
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
			c.JSON(409, gin.H{"error": "目录或同名文件已存在"})
		} else {
			writeFileAccessFSError(c, err)
		}
		return
	}
	c.JSON(201, FileDirectoryInput{Path: path})
}
