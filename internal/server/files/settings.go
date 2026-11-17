package files

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

const (
	// maxFileWhitelistEntries 限制单个节点可配置的白名单路径数量。
	maxFileWhitelistEntries = 32
)

// defaultFileSettings 是节点从未保存过文件设置时使用的默认值：
// 默认根目录为 /，白名单仅包含 /。管理员可随后通过设置接口收紧范围。
func defaultFileSettings(nodeID string) types.FileSettings {
	return types.FileSettings{
		NodeID:      nodeID,
		Enabled:     true,
		DefaultRoot: "/",
		Whitelist:   []types.FilePath{{Path: "/", ReadOnly: false}},
	}
}

// GetFileSettings 返回节点的文件页访问设置。
//
// @Summary 读取文件设置
// @Description 返回节点文件页的启用状态、默认根目录和白名单路径。从未保存过时返回
// @Description 默认值：启用、根目录 /、白名单仅包含 /。Agent 节点暂不支持（501）。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} types.FileSettings "文件设置"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/files/settings [get]
func (s *Handler) GetFileSettings(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	c.JSON(http.StatusOK, settings)
}

// SaveFileSettings 保存节点的文件页访问设置。
//
// @Summary 保存文件设置
// @Description 保存节点独立的文件页设置。白名单路径必须是绝对路径、互不重复且最多 32 条；
// @Description 启用时白名单不能为空，默认根目录必须位于白名单内。启用状态下白名单为空的
// @Description 请求会被拒绝；如需停用请设置 enabled 为 false。写请求要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileSettingsInput true "设置内容"
// @Success 200 {object} types.FileSettings "已保存的设置"
// @Failure 400 {object} apiError "白名单或默认根目录无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin 缺失或不一致"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/files/settings [put]
func (s *Handler) SaveFileSettings(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	var input types.FileSettingsInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	settings, err := normalizeFileSettings(node, input)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := s.store.SaveFileSetting(c.Request.Context(), settings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存文件设置"})
		return
	}
	saved, err := s.store.GetFileSetting(c.Request.Context(), node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	c.JSON(http.StatusOK, saved)
}

// normalizeFileSettings 校验并规范化保存请求。
func normalizeFileSettings(node types.Node, input types.FileSettingsInput) (types.FileSettings, error) {
	if len(input.Whitelist) > maxFileWhitelistEntries {
		return types.FileSettings{}, errors.New("白名单最多 32 条路径")
	}
	whitelist := make([]types.FilePath, 0, len(input.Whitelist))
	seen := make(map[string]bool, len(input.Whitelist))
	for _, item := range input.Whitelist {
		clean, err := normalizeFilePath(item.Path)
		if err != nil {
			return types.FileSettings{}, err
		}
		if seen[clean] {
			return types.FileSettings{}, errors.New("白名单路径不能重复")
		}
		seen[clean] = true
		whitelist = append(whitelist, types.FilePath{
			Path:     clean,
			ReadOnly: item.ReadOnly,
			Label:    strings.TrimSpace(item.Label),
		})
	}
	if input.Enabled && len(whitelist) == 0 {
		return types.FileSettings{}, errors.New("启用文件功能时白名单不能为空")
	}
	root := strings.TrimSpace(input.DefaultRoot)
	if root == "" {
		if len(whitelist) > 0 {
			root = whitelist[0].Path
		}
	} else {
		clean, err := normalizeFilePath(root)
		if err != nil {
			return types.FileSettings{}, err
		}
		root = clean
	}
	if root != "" {
		allowed := false
		if node.ConnectionType == "agent" {
			// Remote paths must never be resolved against the control center's filesystem.
			for _, rule := range whitelist {
				allowed = allowed || fileops.PathWithin(root, rule.Path)
			}
		} else {
			_, allowed = whitelistRule(whitelist, root)
		}
		if !allowed {
			return types.FileSettings{}, errors.New("默认根目录必须位于白名单内")
		}
	}
	return types.FileSettings{
		NodeID:      node.ID,
		Enabled:     input.Enabled,
		DefaultRoot: root,
		Whitelist:   whitelist,
	}, nil
}

// normalizeFilePath 校验单条白名单路径。
func normalizeFilePath(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsRune(raw, 0) || !filepath.IsAbs(raw) {
		return "", errors.New("路径必须是绝对路径")
	}
	return filepath.Clean(raw), nil
}
