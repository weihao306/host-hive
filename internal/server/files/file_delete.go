package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"

	"host-hive/internal/server/httpguard"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

const (
	maxFileDeleteEntries   = 64
	fileDeleteConfirmation = "DELETE"
)

type fileDeleteTarget struct {
	path   string
	name   string
	parent fileAccess
}

func normalizeFileDeletePaths(paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("请至少选择一个要删除的条目")
	}
	if len(paths) > maxFileDeleteEntries {
		return nil, fmt.Errorf("单次最多删除 %d 项", maxFileDeleteEntries)
	}
	normalized := make([]string, 0, len(paths))
	seen := make(map[string]bool, len(paths))
	for _, raw := range paths {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.ContainsRune(raw, 0) || !filepath.IsAbs(raw) || filepath.Clean(raw) == "/" {
			return nil, errors.New("删除路径必须是条目绝对路径，不能是根目录")
		}
		path := filepath.Clean(raw)
		if seen[path] {
			return nil, errors.New("删除路径不能重复")
		}
		for _, other := range normalized {
			if fileops.PathWithin(path, other) || fileops.PathWithin(other, path) {
				return nil, errors.New("不能同时选择互为父子目录的路径，请只保留上层目录")
			}
		}
		seen[path] = true
		normalized = append(normalized, path)
	}
	return normalized, nil
}

func fileDeleteSystemReasons(paths ...string) []string {
	reasons := make([]string, 0, 1)
	seen := make(map[string]bool)
	for _, path := range paths {
		for _, candidate := range []struct {
			path  string
			label string
		}{
			{"/etc", "系统配置目录 /etc"},
			{"/usr", "系统程序目录 /usr"},
			{"/var", "系统数据目录 /var"},
			{"/boot", "系统启动目录 /boot"},
		} {
			if fileops.PathWithin(path, candidate.path) && !seen[candidate.label] {
				seen[candidate.label] = true
				reasons = append(reasons, candidate.label)
			}
		}
	}
	return reasons
}

// fileDeleteContainsReadOnlyRule prevents recursive deletion from bypassing a
// more specific read-only rule below an otherwise writable directory.
func fileDeleteContainsReadOnlyRule(settings types.FileSettings, visible, real string) bool {
	for _, rule := range settings.Whitelist {
		if !rule.ReadOnly {
			continue
		}
		candidates := []string{filepath.Clean(rule.Path)}
		if resolved, err := filepath.EvalSymlinks(rule.Path); err == nil && resolved != rule.Path {
			candidates = append(candidates, resolved)
		}
		for _, candidate := range candidates {
			if fileops.PathWithin(candidate, visible) || fileops.PathWithin(candidate, real) {
				return true
			}
		}
	}
	return false
}

func fileDeleteReferenceLabel(field string) string {
	labels := map[string]string{
		"target":        "网站代理目标",
		"log_path":      "网站访问日志",
		"custom_config": "网站自定义配置",
		"ssl.cert_path": "网站 SSL 证书",
		"ssl.key_path":  "网站 SSL 私钥",
		"webroot":       "证书 Webroot",
		"cert_dir":      "证书目录",
		"files":         "证书文件",
	}
	return labels[field]
}

func mergeFileReferences(current, extra []types.FileReference) []types.FileReference {
	result := make([]types.FileReference, 0, len(current)+len(extra))
	seen := make(map[string]bool, len(current)+len(extra))
	for _, group := range [][]types.FileReference{current, extra} {
		for _, reference := range group {
			key := reference.ID + "\x00" + reference.Name + "\x00" + reference.Field + "\x00" + reference.Path
			if seen[key] {
				continue
			}
			seen[key] = true
			result = append(result, reference)
		}
	}
	return result
}

// enrichFileDeletePreview adds reference-derived sensitive reasons. Agent-side
// previews are enriched again by the control center, which owns the database.
func enrichFileDeletePreview(preview *types.FileDeletePreview) {
	preview.AffectedWebsites = mergeFileReferences(nil, preview.AffectedWebsites)
	preview.AffectedCertificates = mergeFileReferences(nil, preview.AffectedCertificates)
	preview.RequiresConfirmation = false
	for index := range preview.Items {
		item := &preview.Items[index]
		seen := make(map[string]bool, len(item.SensitiveReasons))
		merged := make([]string, 0, len(item.SensitiveReasons)+2)
		for _, reason := range item.SensitiveReasons {
			if reason != "" && !seen[reason] {
				seen[reason] = true
				merged = append(merged, reason)
			}
		}
		for _, group := range [][]types.FileReference{preview.AffectedWebsites, preview.AffectedCertificates} {
			for _, reference := range group {
				if !pathReferencesOld(reference.Path, item.Path) {
					continue
				}
				reason := fileDeleteReferenceLabel(reference.Field)
				if reason == "" {
					reason = "网站或证书配置引用"
				}
				if !seen[reason] {
					seen[reason] = true
					merged = append(merged, reason)
				}
			}
		}
		item.SensitiveReasons = merged
		item.Sensitive = len(merged) > 0
		preview.RequiresConfirmation = preview.RequiresConfirmation || item.Sensitive
	}
}

func (s *Handler) fileDeleteReferences(ctx context.Context, nodeID string, paths []string) ([]types.FileReference, []types.FileReference) {
	websites := make([]types.FileReference, 0)
	certificates := make([]types.FileReference, 0)
	for _, path := range paths {
		siteReferences, certificateReferences := s.affectedFileReferences(ctx, nodeID, path)
		websites = mergeFileReferences(websites, siteReferences)
		certificates = mergeFileReferences(certificates, certificateReferences)
	}
	return websites, certificates
}

func (s *Handler) remoteFileDeleteNeedsConfirmation(ctx context.Context, nodeID string, input types.FileDeleteInput) bool {
	paths, err := normalizeFileDeletePaths(input.Paths)
	if err != nil {
		return false
	}
	for _, path := range paths {
		if len(fileDeleteSystemReasons(path)) > 0 {
			return true
		}
	}
	websites, certificates := s.fileDeleteReferences(ctx, nodeID, paths)
	return len(websites) > 0 || len(certificates) > 0
}

// enrichRemoteFileDeleteResponse adds control-center references to the response
// produced on an Agent, whose destination handler deliberately has no database.
func (s *Handler) enrichRemoteFileDeleteResponse(ctx context.Context, nodeID string, preflight bool, data []byte, response *types.FileChannelResponse) {
	var input types.FileDeleteInput
	if json.Unmarshal(data, &input) != nil {
		return
	}
	paths, err := normalizeFileDeletePaths(input.Paths)
	if err != nil {
		return
	}
	websites, certificates := s.fileDeleteReferences(ctx, nodeID, paths)
	if preflight {
		var preview types.FileDeletePreview
		if json.Unmarshal(response.Data, &preview) != nil {
			return
		}
		preview.AffectedWebsites = mergeFileReferences(preview.AffectedWebsites, websites)
		preview.AffectedCertificates = mergeFileReferences(preview.AffectedCertificates, certificates)
		enrichFileDeletePreview(&preview)
		if encoded, marshalErr := json.Marshal(preview); marshalErr == nil {
			response.Data = encoded
		}
		return
	}
	var result types.FileDeleteResult
	if json.Unmarshal(response.Data, &result) != nil {
		return
	}
	result.AffectedWebsites = mergeFileReferences(result.AffectedWebsites, websites)
	result.AffectedCertificates = mergeFileReferences(result.AffectedCertificates, certificates)
	if encoded, marshalErr := json.Marshal(result); marshalErr == nil {
		response.Data = encoded
	}
}

// prepareFileDelete validates every path before the first removal. The visible
// path and its resolved parent must both be writable under the latest whitelist.
func (s *Handler) prepareFileDelete(c *gin.Context, nodeID string, paths []string) ([]fileDeleteTarget, types.FileDeletePreview, bool) {
	normalized, err := normalizeFileDeletePaths(paths)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return nil, types.FileDeletePreview{}, false
	}
	preview := types.FileDeletePreview{
		Items:                make([]types.FileDeleteItem, 0, len(normalized)),
		AffectedWebsites:     make([]types.FileReference, 0),
		AffectedCertificates: make([]types.FileReference, 0),
	}
	targets := make([]fileDeleteTarget, 0, len(normalized))
	for _, path := range normalized {
		parent, settings, ok := s.mutationParent(c, nodeID, filepath.Dir(path))
		if !ok {
			return nil, types.FileDeletePreview{}, false
		}
		name := filepath.Base(path)
		realPath := filepath.Join(parent.RealPath, name)
		if !writableMutationPath(settings, path, realPath) {
			c.JSON(http.StatusForbidden, gin.H{"error": "删除路径为只读或不在可写白名单内"})
			return nil, types.FileDeletePreview{}, false
		}
		info, err := fileops.ReadFileEntry(realPath)
		if err != nil {
			writeFileAccessFSError(c, err)
			return nil, types.FileDeletePreview{}, false
		}
		if info.Type == "dir" && fileDeleteContainsReadOnlyRule(settings, path, realPath) {
			c.JSON(http.StatusForbidden, gin.H{"error": "目录包含更具体的只读白名单路径，不能递归删除"})
			return nil, types.FileDeletePreview{}, false
		}
		entry := fileEntryFromInfo(info, false)
		entry.Path = path
		preview.Items = append(preview.Items, types.FileDeleteItem{
			FileEntry: entry, SensitiveReasons: fileDeleteSystemReasons(path, realPath),
		})
		targets = append(targets, fileDeleteTarget{path: path, name: name, parent: parent})
	}
	preview.AffectedWebsites, preview.AffectedCertificates = s.fileDeleteReferences(c.Request.Context(), nodeID, normalized)
	enrichFileDeletePreview(&preview)
	return targets, preview, true
}

func bindFileDeleteInput(c *gin.Context) (types.FileDeleteInput, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var input types.FileDeleteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效或超过 64 KiB 上限"})
		return types.FileDeleteInput{}, false
	}
	return input, true
}

// PreviewFileDelete validates a batch and returns sensitive paths and persisted references.
// @Summary 预检永久删除
// @Description 校验本机或 Agent 节点最多 64 个待删除路径，返回条目、敏感原因以及受影响的网站和证书记录。所有路径通过白名单、只读和存在性检查后才会返回预检结果；目录包含更具体的只读白名单子路径时拒绝递归删除。不删除任何内容。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileDeleteInput true "待删除绝对路径，confirm 可省略"
// @Success 200 {object} types.FileDeletePreview "删除预检结果"
// @Failure 400 {object} apiError "路径为空、重复、嵌套、包含根目录或请求无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin、白名单或只读路径拒绝"
// @Failure 404 {object} apiError "节点、父目录或待删除条目不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files/delete/preflight [post]
func (s *Handler) PreviewFileDelete(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := bindFileDeleteInput(c)
	if !ok {
		return
	}
	_, preview, ok := s.prepareFileDelete(c, node.ID, input.Paths)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, preview)
}

func fileDeleteFailureMessage(err error) string {
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "路径不存在，可能已被其他进程删除"
	case errors.Is(err, os.ErrPermission):
		return "没有权限删除该路径"
	case errors.Is(err, unix.EROFS):
		return "路径所在文件系统为只读"
	default:
		return "无法删除路径：" + err.Error()
	}
}

func executeFileDelete(ctx context.Context, targets []fileDeleteTarget, preview types.FileDeletePreview) types.FileDeleteResult {
	result := types.FileDeleteResult{
		Deleted:              make([]string, 0, len(targets)),
		Remaining:            make([]string, 0),
		AffectedWebsites:     preview.AffectedWebsites,
		AffectedCertificates: preview.AffectedCertificates,
	}
	for index, target := range targets {
		if ctx.Err() != nil {
			result.Error = "删除已取消，已删除的部分不会回滚"
			for _, pending := range targets[index:] {
				result.Remaining = append(result.Remaining, pending.path)
			}
			break
		}
		root, err := os.OpenRoot(target.parent.RealPath)
		if err == nil {
			_, err = root.Lstat(target.name)
		}
		if err == nil {
			// Root.RemoveAll confines recursion to the validated parent. A final
			// symbolic link is removed itself; its target is never traversed.
			err = root.RemoveAll(target.name)
		}
		if root != nil {
			_ = root.Close()
		}
		if err != nil {
			result.FailedPath = target.path
			result.Error = fileDeleteFailureMessage(err)
			for _, pending := range targets[index:] {
				result.Remaining = append(result.Remaining, pending.path)
			}
			break
		}
		result.Deleted = append(result.Deleted, target.path)
	}
	return result
}

// DeleteFiles permanently deletes files, directories, or symbolic links in request order.
// @Summary 永久删除文件系统条目
// @Description 在本机或 Agent 节点的可写白名单内永久删除最多 64 项。先完整预检，再按请求顺序执行；目录递归删除，软链接只删除自身，目录包含更具体的只读白名单子路径时拒绝。可见或解析后的实际路径命中 /etc、/usr、/var、/boot，以及网站、证书引用路径时 confirm 必须精确为 DELETE。执行失败即停止并返回 200，failed_path、remaining 和 deleted 用于区分结果；已删除项目不会回滚，也不生成文件操作记录。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileDeleteInput true "待删除路径与敏感路径确认"
// @Success 200 {object} types.FileDeleteResult "全部或部分删除结果"
// @Failure 400 {object} apiError "请求无效、路径重复或嵌套、敏感路径未输入 DELETE"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin、白名单或只读路径拒绝"
// @Failure 404 {object} apiError "节点、父目录或待删除条目不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files [delete]
func (s *Handler) DeleteFiles(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := bindFileDeleteInput(c)
	if !ok {
		return
	}
	targets, preview, ok := s.prepareFileDelete(c, node.ID, input.Paths)
	if !ok {
		return
	}
	if preview.RequiresConfirmation && input.Confirm != fileDeleteConfirmation {
		c.JSON(http.StatusBadRequest, gin.H{"error": "包含敏感路径，请输入 DELETE 完成二次确认"})
		return
	}
	c.JSON(http.StatusOK, executeFileDelete(c.Request.Context(), targets, preview))
}
