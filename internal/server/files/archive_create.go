// 本文件创建打包作业：解析文件访问策略与包名、生成顶层目录，并在后台 goroutine 里完成打包。
package files

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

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

// Resolve the allowed roots once for the packer. The same policy fingerprint
// binds the resulting bytes to the settings and resolved roots used to read them.
func archivePolicy(settings types.FileSettings) ([]string, [32]byte) {
	roots := make([]string, 0, len(settings.Whitelist))
	for _, rule := range settings.Whitelist {
		if resolved, err := filepath.EvalSymlinks(rule.Path); err == nil {
			roots = append(roots, resolved)
		}
	}
	data, _ := json.Marshal(struct {
		Settings types.FileSettings
		Roots    []string
	}{settings, roots})
	return roots, sha256.Sum256(data)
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
		respond.Error(c, http.StatusInternalServerError, "无法读取文件设置")
		return
	}
	var input types.FileArchiveInput
	if !respond.ReadJSON(c, &input) {
		return
	}
	format := strings.ToLower(strings.TrimSpace(input.Format))
	if !fileops.ValidArchiveFormat(format) {
		respond.Error(c, http.StatusBadRequest, "打包格式只支持 tgz 或 zip")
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
		respond.Error(c, http.StatusBadRequest, "只能打包下载目录")
		return
	}
	if err := s.ensureArchiveRoot(); err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法创建临时目录")
		return
	}
	id, err := newFileID()
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法创建打包任务")
		return
	}
	top := archiveTopName(access.Path, node.Name)
	roots, policy := archivePolicy(settings)
	record := &fileArchive{
		id: id, nodeID: node.ID, name: top + "." + format,
		source: access.Path, format: format, keep: input.Keep,
		status: archiveStatusPacking, policy: policy,
	}
	ctx, cancel := context.WithCancel(context.Background())
	record.cancel = cancel
	s.archiveRootMu.Lock()
	root := s.archiveRoot
	s.archiveRootMu.Unlock()

	allowed := func(resolved string) bool {
		return slices.ContainsFunc(roots, func(root string) bool { return fileops.PathWithin(resolved, root) })
	}
	if err := s.archives.start(id, record, func() {
		defer cancel()
		s.packArchive(ctx, root, record, access.RealPath, top, format, allowed)
	}); err != nil {
		cancel()
		respond.Error(c, http.StatusServiceUnavailable, "文件服务已关闭")
		return
	}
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
	tmpRoot, err := filepath.Abs(os.TempDir())
	if err == nil {
		tmpRoot, err = filepath.EvalSymlinks(tmpRoot)
	}
	if err == nil {
		err = fileops.CreateArchive(ctx, source, top, format, target, allowed, record.setProgress, func(name string) bool {
			rel, err := filepath.Rel(tmpRoot, name)
			if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return false
			}
			for _, component := range strings.Split(rel, string(filepath.Separator)) {
				if strings.HasPrefix(component, fileops.ArchiveScratchPrefix) {
					return true
				}
			}
			return false
		})
	}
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
