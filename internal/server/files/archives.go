package files

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

const (
	archiveStatusPacking   = "packing"
	archiveStatusReady     = "ready"
	archiveStatusCanceling = "canceling"
	archiveStatusCanceled  = "canceled"
	archiveStatusFailed    = "failed"

	// archiveTTL 是打包完成后可再次下载的有效期；过期后无论是否保留都会清理。
	archiveTTL = 10 * time.Minute

	// archiveSweepInterval 是后台清理过期压缩包的检查周期，避免保留的压缩包长期占用磁盘。
	archiveSweepInterval = time.Minute
)

var errAgentArchiveGone = errors.New("agent archive unavailable")

// fileArchive 是一次后台目录打包。临时压缩包位于隔离的临时目录，不写回源目录。
type fileArchive struct {
	mu        sync.Mutex
	id        string
	nodeID    string
	name      string
	source    string
	format    string
	keep      bool
	status    string
	size      int64
	files     int
	dirs      int
	bytes     int64
	err       string
	dir       string
	file      string
	cancel    context.CancelFunc
	expiresAt time.Time
}

func (a *fileArchive) snapshot() types.FileArchive {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := types.FileArchive{
		ID: a.id, Name: a.name, Source: a.source, Format: a.format,
		Keep: a.keep, Status: a.status, Size: a.size,
		Files: a.files, Dirs: a.dirs, ReadBytes: a.bytes, Error: a.err,
	}
	if !a.expiresAt.IsZero() {
		out.ExpiresAt = a.expiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (a *fileArchive) setPaths(dir, file string) {
	a.mu.Lock()
	a.dir, a.file = dir, file
	a.mu.Unlock()
}

func (a *fileArchive) setProgress(progress fileops.ArchiveProgress) {
	a.mu.Lock()
	a.files, a.dirs, a.bytes = progress.Files, progress.Dirs, progress.Bytes
	a.mu.Unlock()
}

func (a *fileArchive) finishReady(size int64, expiresAt time.Time) {
	a.mu.Lock()
	a.status = archiveStatusReady
	a.size = size
	a.expiresAt = expiresAt
	a.mu.Unlock()
}

func (a *fileArchive) finishFailed(message string) {
	a.mu.Lock()
	a.status = archiveStatusFailed
	a.err = message
	a.mu.Unlock()
}

func (a *fileArchive) finishCanceled() {
	a.mu.Lock()
	a.status = archiveStatusCanceled
	a.mu.Unlock()
}

// ensureArchiveRoot 初始化压缩包登记表和临时根目录。
func (s *Handler) ensureArchiveRoot() error {
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()
	if s.archives == nil {
		s.archives = make(map[string]*fileArchive)
	}
	if s.archiveRoot == "" {
		root, err := os.MkdirTemp("", "host-hive-archives-")
		if err != nil {
			return err
		}
		s.archiveRoot = root
		s.startArchiveSweeperLocked()
	}
	return nil
}

// startArchiveSweeperLocked 启动过期压缩包清理循环；调用方需持有 archiveMu。
func (s *Handler) startArchiveSweeperLocked() {
	if s.archiveSweepStop != nil {
		return
	}
	stop := make(chan struct{})
	s.archiveSweepStop = stop
	go func() {
		ticker := time.NewTicker(archiveSweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				s.sweepArchives()
			}
		}
	}()
}

// sweepArchives 删除已过保留期的压缩包；记录同时从登记表移除。
func (s *Handler) sweepArchives() {
	s.archiveMu.Lock()
	now := time.Now()
	var expired []*fileArchive
	for _, record := range s.archives {
		record.mu.Lock()
		if record.status == archiveStatusReady && !record.expiresAt.IsZero() && now.After(record.expiresAt) {
			expired = append(expired, record)
		}
		record.mu.Unlock()
	}
	s.archiveMu.Unlock()
	for _, record := range expired {
		s.removeArchive(record)
	}
}

// refreshArchiveRoot 在当前临时根目录丢失时重建；已有其他根目录时直接返回。
func (s *Handler) refreshArchiveRoot(root string) string {
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()
	if s.archiveRoot != root {
		return s.archiveRoot
	}
	rebuilt, err := os.MkdirTemp("", "host-hive-archives-")
	if err != nil {
		return ""
	}
	s.archiveRoot = rebuilt
	return rebuilt
}

func newArchiveID() (string, error) {
	data := make([]byte, 16)
	if _, err := rand.Read(data); err != nil {
		return "", err
	}
	return hex.EncodeToString(data), nil
}

func sanitizeArchiveTop(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20 || r == 0x7f || r == '/' || r == '\\':
			return -1
		default:
			return r
		}
	}, strings.TrimSpace(name))
	if name == "" || name == "." || name == ".." {
		return "archive"
	}
	runes := []rune(name)
	if len(runes) > 100 {
		name = string(runes[:100])
	}
	return name
}

// archiveTopName 生成包内顶层目录名：普通目录使用自身名称，根目录使用节点名。
func archiveTopName(requested, nodeName string) string {
	if filepath.Clean(requested) == "/" {
		return sanitizeArchiveTop(nodeName)
	}
	return sanitizeArchiveTop(filepath.Base(filepath.Clean(requested)))
}

func archiveErrorMessage(err error) string {
	var pathErr *fileops.ArchivePathError
	if errors.As(err, &pathErr) {
		reason := pathErr.Err.Error()
		switch {
		case errors.Is(pathErr.Err, os.ErrNotExist):
			reason = "路径不存在"
		case errors.Is(pathErr.Err, os.ErrPermission):
			reason = "不在白名单内或没有权限读取"
		}
		return fmt.Sprintf("%s：%s", pathErr.Path, reason)
	}
	return err.Error()
}

// CreateFileArchive 开始一次后台目录打包，立即返回 packing 状态供前端轮询。
//
// @Summary 开始目录打包
// @Description 把本机或 Agent 节点白名单内的目录打包为 TGZ（tar + gzip）或 ZIP，
// @Description 在隔离的临时目录生成压缩包并立即返回 packing 状态；前端通过状态接口轮询进度。
// @Description 包内保留一个与目录同名的顶层目录，包含空目录和隐藏项；根目录使用节点名。
// @Description 符号链接按目标内容打包并沿用链接名称，白名单外目标、循环链接、特殊文件或读取失败
// @Description 会终止并返回具体路径。Keep 决定下载完成后是否保留临时压缩包（有效期 10 分钟）。
// @Description Agent 节点的打包与临时文件位于 Agent 主机，经文件通道转发。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param input body types.FileArchiveInput true "源目录、格式与是否保留压缩包"
// @Success 202 {object} types.FileArchive "已开始的打包任务"
// @Failure 400 {object} apiError "路径格式无效或目标不是目录"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或路径不存在"
// @Failure 500 {object} apiError "无法创建临时压缩包"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files/archives [post]
func (s *Handler) CreateFileArchive(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	var input types.FileArchiveInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	format := strings.ToLower(strings.TrimSpace(input.Format))
	if !fileops.ValidArchiveFormat(format) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "打包格式只支持 tgz 或 zip"})
		return
	}
	access, err := resolveFileAccess(settings, input.Path)
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	info, err := os.Stat(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if !info.IsDir() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能打包下载目录"})
		return
	}
	if err := s.ensureArchiveRoot(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建临时目录"})
		return
	}
	id, err := newArchiveID()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建打包任务"})
		return
	}
	top := archiveTopName(access.Path, node.Name)
	record := &fileArchive{
		id: id, nodeID: node.ID, name: top + "." + format,
		source: access.Path, format: format, keep: input.Keep,
		status: archiveStatusPacking,
	}
	ctx, cancel := context.WithCancel(context.Background())
	record.cancel = cancel
	s.archiveMu.Lock()
	root := s.archiveRoot
	s.archives[id] = record
	s.archiveMu.Unlock()

	allowed := func(resolved string) bool {
		_, within := whitelistRule(settings.Whitelist, resolved)
		return within
	}
	s.archiveWG.Add(1)
	go func() {
		defer s.archiveWG.Done()
		defer cancel()
		s.packArchive(ctx, root, record, access.RealPath, top, format, allowed)
	}()
	c.JSON(http.StatusAccepted, record.snapshot())
}

func (s *Handler) packArchive(ctx context.Context, root string, record *fileArchive, source, top, format string, allowed func(string) bool) {
	dir, err := os.MkdirTemp(root, "archive-")
	if err != nil {
		// 临时根目录可能被系统清理（例如 /tmp 的清理策略），重建后重试一次。
		if rebuilt := s.refreshArchiveRoot(root); rebuilt != "" && rebuilt != root {
			dir, err = os.MkdirTemp(rebuilt, "archive-")
		}
	}
	if err != nil {
		record.finishFailed("无法创建临时目录")
		return
	}
	target := filepath.Join(dir, record.name)
	record.setPaths(dir, target)
	err = fileops.CreateArchive(ctx, source, top, format, target, allowed, record.setProgress)
	if err != nil {
		os.RemoveAll(dir)
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			record.finishCanceled()
			return
		}
		record.finishFailed(archiveErrorMessage(err))
		return
	}
	info, err := os.Stat(target)
	if err != nil {
		os.RemoveAll(dir)
		record.finishFailed("无法读取临时压缩包")
		return
	}
	record.finishReady(info.Size(), time.Now().Add(archiveTTL))
}

// archiveByID 读取仍在有效期内的压缩包记录；过期记录立即清理。
func (s *Handler) archiveByID(nodeID, id string) *fileArchive {
	if id == "" {
		return nil
	}
	s.archiveMu.Lock()
	record := s.archives[id]
	s.archiveMu.Unlock()
	if record == nil || record.nodeID != nodeID {
		return nil
	}
	record.mu.Lock()
	expired := record.status == archiveStatusReady && !record.expiresAt.IsZero() && time.Now().After(record.expiresAt)
	record.mu.Unlock()
	if expired {
		s.removeArchive(record)
		return nil
	}
	return record
}

func (s *Handler) removeArchive(record *fileArchive) {
	s.archiveMu.Lock()
	if s.archives[record.id] == record {
		delete(s.archives, record.id)
	}
	s.archiveMu.Unlock()
	record.mu.Lock()
	dir := record.dir
	record.mu.Unlock()
	if dir != "" {
		os.RemoveAll(dir)
	}
}

// GetFileArchive 返回打包任务的状态与已处理项数。
//
// @Summary 读取目录打包状态
// @Description 返回打包状态（packing、ready、canceling、canceled、failed）、已处理文件数、
// @Description 目录数和已读取字节数，以及就绪后的压缩包大小和有效期。记录不存在或已过期返回 404。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param archiveID path string true "打包任务 ID"
// @Success 200 {object} types.FileArchive "打包状态"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或打包任务不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files/archives/{archiveID} [get]
func (s *Handler) GetFileArchive(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	record := s.archiveByID(node.ID, c.Param("archiveID"))
	if record == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "打包任务不存在或已过期"})
		return
	}
	c.JSON(http.StatusOK, record.snapshot())
}

// DownloadFileArchive 下载已就绪的临时压缩包。
//
// @Summary 下载目录压缩包
// @Description 以附件形式返回目录打包结果。压缩包未就绪返回 409，不存在或已过期返回 404。
// @Description Keep 为 false 时在完整发送后立即删除临时压缩包，再次请求返回 404；
// @Description Keep 为 true 时在有效期内可重复下载。Agent 节点经文件通道按 1 MiB 分块流式传输。
// @Tags 文件
// @Produce octet-stream
// @Param id path string true "节点 ID"
// @Param archiveID path string true "打包任务 ID"
// @Success 200 {file} file "压缩包内容"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或压缩包不存在"
// @Failure 409 {object} apiError "压缩包尚未就绪"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件分块读取超时"
// @Router /api/nodes/{id}/files/archives/{archiveID}/download [get]
func (s *Handler) DownloadFileArchive(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	record := s.archiveByID(node.ID, c.Param("archiveID"))
	if record == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "压缩包不存在或已过期"})
		return
	}
	snapshot := record.snapshot()
	if snapshot.Status != archiveStatusReady {
		if snapshot.Status == archiveStatusPacking || snapshot.Status == archiveStatusCanceling {
			c.JSON(http.StatusConflict, gin.H{"error": "压缩包尚未就绪"})
		} else {
			c.JSON(http.StatusGone, gin.H{"error": "压缩包不可用"})
		}
		return
	}
	record.mu.Lock()
	filePath := record.file
	name := record.name
	keep := record.keep
	record.mu.Unlock()
	if _, viaAgent := c.Request.Context().Value(agentFileSettingsKey{}).(types.FileSettings); viaAgent {
		download := downloadChunkRequest(c)
		if download == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "下载范围无效"})
			return
		}
		info, err := os.Stat(filePath)
		if err != nil {
			s.removeArchive(record)
			writeFileAccessFSError(c, err)
			return
		}
		s.serveDownloadChunk(c, filePath, name, info, download)
		return
	}
	file, err := os.Open(filePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.removeArchive(record)
			c.JSON(http.StatusNotFound, gin.H{"error": "压缩包不存在或已清理"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取压缩包"})
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取压缩包"})
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	written, copyErr := io.Copy(c.Writer, file)
	if copyErr == nil && written == info.Size() && !keep {
		s.removeArchive(record)
	}
}

// DeleteFileArchive 取消打包或删除压缩包。
//
// @Summary 取消或删除目录压缩包
// @Description 打包进行中时请求取消并返回 202，临时文件由后台任务清理；
// @Description 其余状态删除临时压缩包并返回 204。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param archiveID path string true "打包任务 ID"
// @Success 202 {object} types.FileArchive "正在取消打包"
// @Success 204 "已删除"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或打包任务不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files/archives/{archiveID} [delete]
func (s *Handler) DeleteFileArchive(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	record := s.archiveByID(node.ID, c.Param("archiveID"))
	if record == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "打包任务不存在或已过期"})
		return
	}
	record.mu.Lock()
	if record.status == archiveStatusPacking || record.status == archiveStatusCanceling {
		record.status = archiveStatusCanceling
		cancel := record.cancel
		record.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		c.JSON(http.StatusAccepted, record.snapshot())
		return
	}
	record.mu.Unlock()
	s.removeArchive(record)
	c.Status(http.StatusNoContent)
}

// streamAgentArchiveDownload 在控制中心把 Agent 上已就绪的压缩包按分块转发给浏览器。
// 调用方必须持有 peer.operation；凭据、白名单与会话在每个分块前重新校验。
func (s *Handler) streamAgentArchiveDownload(c *gin.Context, nodeID string, peer *fileAgentConnection, archiveID string) {
	started := false
	offset := int64(0)
	meta := fileDownloadChunk{}
	fail := func(err error) {
		s.logger.Error("agent archive download failed", "node", nodeID, "archive", archiveID, "started", started, "offset", offset, "error", err)
		if !started {
			switch {
			case errors.Is(err, errAgentChannelGone):
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Agent 文件通道未连接，请升级并启动 Agent"})
			case errors.Is(err, errAgentChannelTimeout):
				c.AbortWithStatusJSON(http.StatusGatewayTimeout, gin.H{"error": "Agent 文件操作超时，请重试"})
			case errors.Is(err, errAgentInvalidResponse):
				c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"error": "Agent 响应无效"})
			case errors.Is(err, errAgentArchiveGone):
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"error": "压缩包不存在或已过期"})
			default:
				c.Abort()
			}
		}
	}
	settings, err := s.fileSettingsFor(c, nodeID)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	status, err := s.agentArchiveStatus(c, peer, settings, archiveID)
	if err != nil {
		fail(err)
		return
	}
	if status.Status != archiveStatusReady {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "压缩包尚未就绪"})
		return
	}
	name := status.Name
	if !validDownloadName(name) {
		name = "archive"
	}
	keep := status.Keep
	requestPath := "/api/nodes/local/files/archives/" + url.PathEscape(archiveID) + "/download"
	for {
		download := &types.FileChannelDownload{Offset: offset, Limit: agentDownloadChunkSize}
		if started {
			download.ExpectSize = meta.Size
			download.ExpectModifiedNs = meta.ModifiedNs
		}
		authenticatedNode, authErr := s.store.AgentNode(c.Request.Context(), peer.credential)
		if c.Request.Context().Err() != nil {
			fail(context.Canceled)
			return
		}
		if authErr != nil || authenticatedNode != nodeID {
			peer.conn.Close()
			if started {
				s.logger.Error("agent archive download stopped", "node", nodeID, "archive", archiveID, "reason", "agent node unavailable")
			} else {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "节点不可用"})
			}
			return
		}
		response, err := s.agentArchiveChunk(c, peer, settings, requestPath, download)
		if err != nil {
			fail(err)
			return
		}
		if response.Status != http.StatusOK {
			if !started {
				c.Data(response.Status, "application/json; charset=utf-8", response.Data)
			} else {
				s.logger.Error("agent archive download failed", "node", nodeID, "archive", archiveID, "started", true, "offset", offset, "status", response.Status)
			}
			return
		}
		var payload fileDownloadChunk
		if err := json.Unmarshal(response.Data, &payload); err != nil {
			peer.conn.Close()
			fail(errAgentInvalidResponse)
			return
		}
		if int64(len(payload.Data)) > download.Limit {
			peer.conn.Close()
			fail(errAgentInvalidResponse)
			return
		}
		if !started {
			if payload.Size < 0 || !validModifiedNs(payload.ModifiedNs) ||
				int64(len(payload.Data)) > payload.Size {
				peer.conn.Close()
				fail(errAgentInvalidResponse)
				return
			}
			meta = payload
			c.Header("Content-Type", "application/octet-stream")
			c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
			c.Header("Content-Length", strconv.FormatInt(payload.Size, 10))
			c.Header("X-Content-Type-Options", "nosniff")
			c.Status(http.StatusOK)
			started = true
		} else if payload.Size != meta.Size || payload.ModifiedNs != meta.ModifiedNs ||
			payload.Size < offset || int64(len(payload.Data)) > meta.Size-offset {
			peer.conn.Close()
			fail(errAgentInvalidResponse)
			return
		}
		if len(payload.Data) == 0 && offset < meta.Size {
			s.logger.Error("agent archive download stalled", "node", nodeID, "archive", archiveID, "offset", offset, "size", meta.Size)
			return
		}
		if len(payload.Data) > 0 {
			if _, err := c.Writer.Write(payload.Data); err != nil {
				s.logger.Error("agent archive download write failed", "node", nodeID, "archive", archiveID, "offset", offset, "error", err)
				return
			}
		}
		offset += int64(len(payload.Data))
		if offset >= meta.Size {
			if !keep {
				if err := s.agentArchiveDelete(c, peer, settings, archiveID); err != nil {
					s.logger.Warn("agent archive cleanup failed", "node", nodeID, "archive", archiveID, "error", err)
				}
			}
			return
		}
	}
}

// agentArchiveStatus 通过文件通道读取 Agent 上的打包状态。
func (s *Handler) agentArchiveStatus(c *gin.Context, peer *fileAgentConnection, settings types.FileSettings, archiveID string) (types.FileArchive, error) {
	response, err := s.agentArchiveRequest(c, peer, settings, http.MethodGet,
		"/api/nodes/local/files/archives/"+url.PathEscape(archiveID), nil, nil)
	if err != nil {
		return types.FileArchive{}, err
	}
	if response.Status != http.StatusOK {
		if response.Status == http.StatusNotFound {
			return types.FileArchive{}, errAgentArchiveGone
		}
		return types.FileArchive{}, errAgentInvalidResponse
	}
	var status types.FileArchive
	if err := json.Unmarshal(response.Data, &status); err != nil {
		return types.FileArchive{}, errAgentInvalidResponse
	}
	return status, nil
}

// agentArchiveDelete 在 Agent 上删除临时压缩包；打包失败或不存在视为已完成清理。
func (s *Handler) agentArchiveDelete(c *gin.Context, peer *fileAgentConnection, settings types.FileSettings, archiveID string) error {
	response, err := s.agentArchiveRequest(c, peer, settings, http.MethodDelete,
		"/api/nodes/local/files/archives/"+url.PathEscape(archiveID), nil, nil)
	if err != nil {
		return err
	}
	if response.Status != http.StatusNoContent && response.Status != http.StatusAccepted &&
		response.Status != http.StatusNotFound {
		return errAgentInvalidResponse
	}
	return nil
}

// agentArchiveChunk 发送一个压缩包分块请求。
func (s *Handler) agentArchiveChunk(c *gin.Context, peer *fileAgentConnection, settings types.FileSettings, requestPath string, download *types.FileChannelDownload) (types.FileChannelResponse, error) {
	return s.agentArchiveRequest(c, peer, settings, http.MethodGet, requestPath, nil, download)
}

func (s *Handler) agentArchiveRequest(c *gin.Context, peer *fileAgentConnection, settings types.FileSettings, method, requestPath string, data []byte, download *types.FileChannelDownload) (types.FileChannelResponse, error) {
	request := types.FileChannelRequest{
		Method:   method,
		Path:     requestPath,
		Settings: settings,
		Data:     data,
		Download: download,
	}
	peer.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if peer.conn.WriteJSON(request) != nil {
		peer.conn.Close()
		return types.FileChannelResponse{}, errAgentChannelGone
	}
	timer := time.NewTimer(agentDownloadChunkTimeout)
	defer timer.Stop()
	select {
	case response := <-peer.responses:
		if response.Status < 200 || response.Status > 599 {
			peer.conn.Close()
			return types.FileChannelResponse{}, errAgentInvalidResponse
		}
		return response, nil
	case <-peer.done:
		return types.FileChannelResponse{}, errAgentChannelGone
	case <-c.Request.Context().Done():
		select {
		case <-peer.responses:
		case <-peer.done:
		case <-timer.C:
			peer.conn.Close()
		}
		return types.FileChannelResponse{}, context.Canceled
	case <-timer.C:
		peer.conn.Close()
		return types.FileChannelResponse{}, errAgentChannelTimeout
	}
}
