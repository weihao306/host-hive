package files

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

var (
	errFilePathInvalid = errors.New("invalid file path")
	errFilePathDenied  = errors.New("file path outside whitelist")
	errFileDisabled    = errors.New("file feature disabled")
)

// fileSettingsFor 读取节点设置；没有保存过记录时返回默认值。
func (s *Handler) fileSettingsFor(c *gin.Context, nodeID string) (types.FileSettings, error) {
	if settings, ok := c.Request.Context().Value(agentFileSettingsKey{}).(types.FileSettings); ok {
		return settings, nil
	}
	setting, err := s.store.GetFileSetting(c.Request.Context(), nodeID)
	if err != nil {
		return types.FileSettings{}, err
	}
	if setting.UpdatedAt == "" {
		return defaultFileSettings(nodeID), nil
	}
	return setting, nil
}

// fileNode 读取目标节点；不存在时写入 404，Agent 节点暂不支持文件功能时写入 501。
func (s *Handler) fileNode(c *gin.Context, id string) (types.Node, bool) {
	if _, ok := c.Request.Context().Value(agentFileSettingsKey{}).(types.FileSettings); ok && id == localNodeID {
		return types.Node{ID: localNodeID, ConnectionType: "local"}, true
	}
	node, err := s.store.GetNode(c.Request.Context(), id)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return types.Node{}, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return types.Node{}, false
	}
	if node.ConnectionType != "local" && !(node.ConnectionType == "agent" && strings.HasSuffix(c.FullPath(), "/settings")) {
		c.JSON(http.StatusNotImplemented, gin.H{"error": "Agent 节点的文件功能尚未实现"})
		return types.Node{}, false
	}
	return node, true
}

// fileAccess 是校验通过的路径。Path 是用户看到的规范化路径，
// RealPath 是解析符号链接后实际访问的路径，两者都必须在白名单内。
type fileAccess struct {
	Path     string
	RealPath string
	ReadOnly bool
}

// resolveFileAccess 校验请求路径：必须是绝对路径、位于白名单内，
// 且解析符号链接后仍位于白名单内，防止借链接逃逸。
func resolveFileAccess(settings types.FileSettings, requested string) (fileAccess, error) {
	if !settings.Enabled {
		return fileAccess{}, errFileDisabled
	}
	requested = strings.TrimSpace(requested)
	if requested == "" {
		requested = settings.DefaultRoot
	}
	if requested == "" || strings.ContainsRune(requested, 0) || !filepath.IsAbs(requested) {
		return fileAccess{}, errFilePathInvalid
	}
	cleaned := filepath.Clean(requested)
	rule, ok := whitelistRule(settings.Whitelist, cleaned)
	if !ok {
		return fileAccess{}, errFilePathDenied
	}
	resolved, err := filepath.EvalSymlinks(cleaned)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// 路径尚不存在时保留清理后的绝对路径，由调用方返回 404。
			return fileAccess{Path: cleaned, RealPath: cleaned, ReadOnly: rule.ReadOnly}, nil
		}
		return fileAccess{}, err
	}
	if _, ok := whitelistRule(settings.Whitelist, resolved); !ok {
		return fileAccess{}, errFilePathDenied
	}
	return fileAccess{Path: cleaned, RealPath: resolved, ReadOnly: rule.ReadOnly}, nil
}

// whitelistRule 返回匹配 target 的最长白名单规则；白名单根目录是符号链接时
// 同时比对解析后的真实路径。
func whitelistRule(paths []types.FilePath, target string) (types.FilePath, bool) {
	best := types.FilePath{}
	bestLength := -1
	for _, rule := range paths {
		candidates := []string{rule.Path}
		if resolved, err := filepath.EvalSymlinks(rule.Path); err == nil && resolved != rule.Path {
			candidates = append(candidates, resolved)
		}
		for _, candidate := range candidates {
			if fileops.PathWithin(target, candidate) && len(candidate) > bestLength {
				best = rule
				bestLength = len(candidate)
			}
		}
	}
	return best, bestLength >= 0
}

// writeFileAccessError 把路径校验错误映射为 HTTP 响应。
func writeFileAccessError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, errFileDisabled):
		c.JSON(http.StatusForbidden, gin.H{"error": "文件功能已在节点设置中停用"})
	case errors.Is(err, errFilePathInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"error": "路径必须是合法的绝对路径"})
	case errors.Is(err, errFilePathDenied):
		c.JSON(http.StatusForbidden, gin.H{"error": "路径不在该节点的文件白名单内"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法解析路径"})
	}
}

// writeFileAccessFSError 把文件系统错误映射为 HTTP 响应。
func writeFileAccessFSError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, os.ErrNotExist):
		c.JSON(http.StatusNotFound, gin.H{"error": "路径不存在"})
	case errors.Is(err, os.ErrPermission):
		c.JSON(http.StatusForbidden, gin.H{"error": "没有权限访问该路径"})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法访问路径"})
	}
}

// fileEntryFromInfo 把系统层条目转换为 API 结构。
func fileEntryFromInfo(info fileops.FileEntryInfo, readOnly bool) types.FileEntry {
	return types.FileEntry{
		Name:           info.Name,
		Path:           info.Path,
		Type:           info.Type,
		Size:           info.Size,
		Mode:           info.Mode,
		Owner:          info.Owner,
		Group:          info.Group,
		ModifiedAt:     info.ModifiedAt.UTC().Format(time.RFC3339),
		Hidden:         info.Hidden,
		Symlink:        info.Link,
		Directory:      info.Directory,
		LinkTargetType: info.LinkTargetType,
		ReadOnly:       readOnly,
	}
}
