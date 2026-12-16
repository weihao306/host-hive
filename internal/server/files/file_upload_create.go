package files

// 上传目录校验与上传会话创建。

import (
	"crypto/sha256"
	"errors"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// uploadDirectory validates both the visible path and the resolved writable directory.
func (s *Handler) uploadDirectory(c *gin.Context, path string) (fileAccess, types.FileSettings, bool) {
	if c.Request.Method != http.MethodGet && !httpguard.RequireSameOrigin(c) {
		return fileAccess{}, types.FileSettings{}, false
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return fileAccess{}, types.FileSettings{}, false
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		respond.Error(c, 500, "无法读取文件设置")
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
		respond.Error(c, 400, "目标路径不是目录")
		return a, settings, false
	}
	return a, settings, true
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
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	var input FileUploadInput
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if c.ShouldBindJSON(&input) != nil || !validUploadName(input.Name) || input.Size < 0 || input.ModifiedMS < 0 {
		respond.Error(c, 400, "上传元数据无效")
		return
	}
	if input.Size > uploadMaxSize {
		respond.Error(c, 413, "单文件上限为 2 GiB")
		return
	}
	if input.Policy != "keep_both" && input.Policy != "overwrite" && input.Policy != "skip" {
		respond.Error(c, 400, "同名文件策略无效")
		return
	}
	mode := uint64(0600)
	if input.Mode != "" {
		var err error
		mode, err = strconv.ParseUint(input.Mode, 8, 12)
		if err != nil || mode > 0777 || len(input.Mode) < 3 || len(input.Mode) > 4 {
			respond.Error(c, 400, "权限必须为 0000–0777 的八进制数")
			return
		}
	}
	uid, gid := -1, -1
	if input.OwnerWWW {
		u, e := user.Lookup("www")
		g, e2 := user.LookupGroup("www")
		if e != nil || e2 != nil {
			respond.Error(c, 400, "节点上不存在 www 用户或 www 组")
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
		respond.Error(c, 429, "最多 50 个活动上传，请取消或完成已有上传")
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
			respond.Error(c, 400, "上传子路径必须是普通目录，不能是符号链接")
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
	id := uploadIdentifier()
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
