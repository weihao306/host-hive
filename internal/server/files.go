package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

const (
	// maxFileWhitelistEntries 限制单个节点可配置的白名单路径数量。
	maxFileWhitelistEntries = 32
)

var (
	errFilePathInvalid = errors.New("invalid file path")
	errFilePathDenied  = errors.New("file path outside whitelist")
	errFileDisabled    = errors.New("file feature disabled")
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

// fileSettingsFor 读取节点设置；没有保存过记录时返回默认值。
func (s *Server) fileSettingsFor(c *gin.Context, nodeID string) (types.FileSettings, error) {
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
func (s *Server) fileNode(c *gin.Context, id string) (types.Node, bool) {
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
			if system.PathWithin(target, candidate) && len(candidate) > bestLength {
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
func fileEntryFromInfo(info system.FileEntryInfo, readOnly bool) types.FileEntry {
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

// ListFiles 列出节点上某个目录的内容。
//
// @Summary 列出目录内容
// @Description 读取本机或 Agent 节点的目录内容，目录排在文件之前、名称升序；默认过滤隐藏项。
// @Description path 省略时使用节点设置的默认根目录。路径必须是绝对路径且位于白名单内，
// @Description 解析符号链接后仍须位于白名单内，否则返回 403。Agent 通过文件通道读取；未连接返回 503，操作超时返回 504。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param path query string false "目录绝对路径，省略时使用默认根目录"
// @Param show_hidden query bool false "是否包含隐藏文件（以点开头）"
// @Success 200 {object} types.FileList "目录内容"
// @Failure 400 {object} apiError "路径格式无效或目标不是目录"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或路径不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files [get]
func (s *Server) ListFiles(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	access, err := resolveFileAccess(settings, c.Query("path"))
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	showHidden := c.Query("show_hidden") == "1" || c.Query("show_hidden") == "true"
	infos, hiddenCount, err := system.ListDirectory(access.RealPath, showHidden)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			c.JSON(http.StatusNotFound, gin.H{"error": "目录不存在"})
			return
		}
		if errors.Is(err, os.ErrInvalid) || isNotDirectory(err) {
			c.JSON(http.StatusBadRequest, gin.H{"error": "目标路径不是目录"})
			return
		}
		writeFileAccessFSError(c, err)
		return
	}
	list := types.FileList{
		Path:        access.Path,
		ReadOnly:    access.ReadOnly,
		Entries:     make([]types.FileEntry, 0, len(infos)),
		HiddenCount: hiddenCount,
	}
	for _, info := range infos {
		entry := fileEntryFromInfo(info, access.ReadOnly)
		// 列表项路径统一用用户侧路径拼接，避免符号链接解析结果泄露到导航路径。
		entry.Path = filepath.Join(access.Path, info.Name)
		// 白名单根目录可写时，更具体的只读规则仍需单独标记，避免页面把只读条目
		// 显示为可编辑或可删除。实际写操作仍由各处理器重新校验。
		entry.ReadOnly = entry.ReadOnly || !writableMutationPath(settings, entry.Path, info.Path)
		list.Entries = append(list.Entries, entry)
		if info.Type == "dir" {
			list.DirCount++
		} else {
			list.FileCount++
			if info.Type == "file" {
				list.FileSize += info.Size
			}
		}
	}
	if access.Path != "/" {
		list.Parent = filepath.Dir(access.Path)
	}
	if mount, err := system.MountInfo(access.RealPath); err == nil {
		list.Mount = types.FileMount{
			Path:           mount.Path,
			FSType:         mount.FSType,
			TotalBytes:     mount.TotalBytes,
			UsedBytes:      mount.UsedBytes,
			AvailableBytes: mount.AvailableBytes,
		}
	}
	c.JSON(http.StatusOK, list)
}

// isNotDirectory 判断错误是否来自对普通文件调用 ReadDir。
func isNotDirectory(err error) bool {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return strings.Contains(pathErr.Err.Error(), "not a directory")
	}
	return false
}

// GetFileStat 返回节点上单个路径的属性；目录会递归统计大小。
//
// @Summary 读取路径属性
// @Description 返回单个文件或目录的权限、所有者、修改时间和大小。目录会递归统计
// @Description 文件数、子目录数与合计大小；统计达到 20 万条目时 truncated 为 true。
// @Description path 必须是绝对路径且位于白名单内。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param path query string true "文件或目录绝对路径"
// @Success 200 {object} types.FileStat "路径属性"
// @Failure 400 {object} apiError "路径格式无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或路径不存在"
// @Failure 501 {object} apiError "Agent 节点暂不支持文件功能"
// @Router /api/nodes/{id}/files/stat [get]
func (s *Server) GetFileStat(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	access, err := resolveFileAccess(settings, c.Query("path"))
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	info, err := system.ReadFileEntry(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	entry := fileEntryFromInfo(info, access.ReadOnly)
	entry.Path = access.Path
	stat := types.FileStat{FileEntry: entry}
	if info.Type == "dir" {
		files, dirs, total, sizeErr := system.DirectorySummary(access.RealPath)
		stat.FileCount = files
		stat.DirCount = dirs
		stat.TotalSize = total
		stat.Truncated = errors.Is(sizeErr, system.ErrFileDirSizeLimit)
		if sizeErr != nil && !stat.Truncated {
			// 统计失败时仍返回基础属性，合计大小保持 0。
			stat.TotalSize = 0
		}
	}
	c.JSON(http.StatusOK, stat)
}

// DownloadFile 下载节点上的文件。
//
// @Summary 下载文件
// @Description 以附件形式下载本机节点上的普通文件，响应带 Content-Disposition。
// @Description 路径必须是绝对路径且位于白名单内；目录不可下载。
// @Tags 文件
// @Produce octet-stream
// @Param id path string true "节点 ID"
// @Param path query string true "文件绝对路径"
// @Success 200 {file} file "文件内容"
// @Failure 400 {object} apiError "路径格式无效或目标是目录"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或文件不存在"
// @Failure 501 {object} apiError "Agent 节点暂不支持文件功能"
// @Router /api/nodes/{id}/files/download [get]
func (s *Server) DownloadFile(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	access, err := resolveFileAccess(settings, c.Query("path"))
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	info, err := os.Stat(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if info.IsDir() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "目录不能直接下载"})
		return
	}
	if !info.Mode().IsRegular() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能下载普通文件"})
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.FileAttachment(access.RealPath, info.Name())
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
func (s *Server) GetFileSettings(c *gin.Context) {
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
func (s *Server) SaveFileSettings(c *gin.Context) {
	if !sameOriginRequest(c) {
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
				allowed = allowed || system.PathWithin(root, rule.Path)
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

// GetFileContent 读取文件内容供编辑器打开。
//
// @Summary 读取文件内容
// @Description 以编辑器格式读取本机节点上普通文件的内容，附带权限、所有者、大小与
// @Description 修改时间（modified_ns，保存时回传用于冲突检测）。line_count 按 LF、CRLF 和 CR 统计。超过 5 MiB 或内容
// @Description 含 NUL 字节或无效 UTF-8 时 editable 为 false；大文件返回前 512 KiB 文本预览，二进制不返回内容。白名单只读路径
// @Description 同样只读打开（reason 为 read_only）。路径必须是绝对路径且位于白名单内。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param path query string true "文件绝对路径"
// @Success 200 {object} types.FileContent "文件内容与元数据"
// @Failure 400 {object} apiError "路径格式无效或目标不是普通文件"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或文件不存在"
// @Failure 501 {object} apiError "Agent 节点暂不支持文件功能"
// @Router /api/nodes/{id}/files/content [get]
func (s *Server) GetFileContent(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	content, ok := s.readFileContent(c, node.ID, c.Query("path"))
	if !ok {
		return
	}
	c.JSON(http.StatusOK, content)
}

// readFileContent 读取文件内容并组装编辑器响应；path 是已由调用方
// 决定来源（GET query 或 PUT body）的原始路径。
func (s *Server) readFileContent(c *gin.Context, nodeID, rawPath string) (types.FileContent, bool) {
	settings, err := s.fileSettingsFor(c, nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return types.FileContent{}, false
	}
	access, err := resolveFileAccess(settings, rawPath)
	if err != nil {
		writeFileAccessError(c, err)
		return types.FileContent{}, false
	}
	info, err := system.ReadFileEntry(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return types.FileContent{}, false
	}
	entry := fileEntryFromInfo(info, access.ReadOnly)
	entry.Path = access.Path
	result := types.FileContent{
		FileEntry:  entry,
		Editable:   false,
		ModifiedNs: strconv.FormatInt(info.ModifiedAt.UnixNano(), 10),
	}
	if info.Type != "file" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能编辑普通文件"})
		return types.FileContent{}, false
	}
	loaded, err := system.ReadFileContent(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return types.FileContent{}, false
	}
	result.Content = loaded.Content
	result.LineCount = countLines(loaded.Content)
	if access.ReadOnly && loaded.Editable {
		// 只读路径仍然展示内容，但编辑器以只读模式打开。
		result.Editable = false
		result.Reason = "read_only"
		return result, true
	}
	result.Editable = loaded.Editable
	result.Reason = loaded.Reason
	return result, true
}

// countLines 统计内容行数，空内容记为 0 行。
func countLines(content string) int {
	if content == "" {
		return 0
	}
	lines := 1
	for i := 0; i < len(content); i++ {
		if content[i] != '\n' && content[i] != '\r' {
			continue
		}
		if content[i] == '\n' {
			lines++
			continue
		}
		// CRLF 计为一行换行符；独立的 CR 同样计为一行。
		if i+1 < len(content) && content[i+1] == '\n' {
			i++
		}
		lines++
	}
	if strings.HasSuffix(content, "\n") || strings.HasSuffix(content, "\r") {
		lines--
	}
	return lines
}

// SaveFileContent 保存编辑器内容。
//
// @Summary 保存文件内容
// @Description 写回本机节点上普通文件的内容。请求携带读取时的 modified_ns 做冲突检测，
// @Description 与磁盘当前修改时间不一致时返回 409 及磁盘现状，要求重新加载后重试。
// @Description 内容超过 5 MiB、含 NUL 字节或非法 UTF-8 时拒绝；白名单只读路径拒绝（403）。
// @Description 写入通过同目录临时文件加重命名原子替换，保留原权限与属主。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileContentInput true "保存内容"
// @Success 200 {object} types.FileContent "保存后的文件内容与元数据"
// @Failure 400 {object} apiError "请求格式、路径或内容无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin 缺失、白名单只读或路径不在白名单内"
// @Failure 404 {object} apiError "节点或文件不存在"
// @Failure 409 {object} types.FileConflict "磁盘文件已被其他进程修改"
// @Failure 501 {object} apiError "Agent 节点暂不支持文件功能"
// @Router /api/nodes/{id}/files/content [put]
func (s *Server) SaveFileContent(c *gin.Context) {
	if !sameOriginRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	var input types.FileContentInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if strings.ContainsRune(input.Content, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "内容不能包含 NUL 字节"})
		return
	}
	if len(input.Content) > system.MaxFileContentSize {
		c.JSON(http.StatusBadRequest, gin.H{"error": "内容超过 5 MiB 上限"})
		return
	}
	if !utf8.ValidString(input.Content) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "内容必须是有效的 UTF-8 文本"})
		return
	}
	// 路径校验走 PUT body 而不是 query，因此这里手工调用同一套校验。
	access, err := resolveFileAccess(settings, input.Path)
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	if access.ReadOnly {
		c.JSON(http.StatusForbidden, gin.H{"error": "该路径在白名单中为只读，不能保存"})
		return
	}
	info, err := os.Stat(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if !info.Mode().IsRegular() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "只能编辑普通文件"})
		return
	}
	currentNs := info.ModTime().UnixNano()
	modifiedNs, parseErr := strconv.ParseInt(input.ModifiedNs, 10, 64)
	if parseErr != nil || modifiedNs == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少修改时间基准，请重新加载文件"})
		return
	}
	if modifiedNs != currentNs {
		c.JSON(http.StatusConflict, types.FileConflict{
			Error:      "磁盘上的文件已被其他进程修改，请重新加载后重试",
			ModifiedNs: strconv.FormatInt(currentNs, 10),
		})
		return
	}
	if err := system.WriteFileContentAtomic(access.RealPath, []byte(input.Content), info.ModTime()); err != nil {
		if errors.Is(err, system.ErrFileChanged) {
			current, statErr := os.Stat(access.RealPath)
			if statErr == nil {
				c.JSON(http.StatusConflict, types.FileConflict{
					Error:      "磁盘上的文件已被其他进程修改，请重新加载后重试",
					ModifiedNs: strconv.FormatInt(current.ModTime().UnixNano(), 10),
				})
				return
			}
		}
		writeFileAccessFSError(c, err)
		return
	}
	saved, ok := s.readFileContent(c, node.ID, input.Path)
	if !ok {
		return
	}
	c.JSON(http.StatusOK, saved)
}

// CreateFileContent creates the editor's Save As destination.
// @Summary 另存为文本文件
// @Description 在白名单可写目录中创建新文件，权限为 0600，内容不落库；不覆盖已有文件。仅支持本机节点，要求同源 Origin。UTF-8 文本上限 5 MiB，允许 UTF-8 BOM。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileContentInput true "新文件路径和内容（不需要 modified_ns）"
// @Success 201 {object} types.FileContent "创建后的文件内容与元数据"
// @Failure 400 {object} apiError "路径或文本内容无效"
// @Failure 401 {object} apiError "未登录"
// @Failure 403 {object} apiError "Origin 无效或路径不可写"
// @Failure 404 {object} apiError "节点或父目录不存在"
// @Failure 409 {object} apiError "目标已存在"
// @Failure 501 {object} apiError "Agent 节点暂不支持"
// @Router /api/nodes/{id}/files/content [post]
func (s *Server) CreateFileContent(c *gin.Context) {
	if !sameOriginRequest(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	var input types.FileContentInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	input.Path = strings.TrimSpace(input.Path)
	if !filepath.IsAbs(input.Path) || strings.ContainsRune(input.Path, 0) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "路径或请求格式无效"})
		return
	}
	if len(input.Content) > system.MaxFileContentSize || strings.ContainsRune(input.Content, 0) || !utf8.ValidString(input.Content) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "内容必须为不含 NUL 的 UTF-8 文本，且不超过 5 MiB"})
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	path := filepath.Clean(input.Path)
	rule, allowed := whitelistRule(settings.Whitelist, path)
	if !settings.Enabled || !allowed || rule.ReadOnly {
		writeFileAccessError(c, errFilePathDenied)
		return
	}
	parent, err := resolveFileAccess(settings, filepath.Dir(path))
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	parentInfo, err := os.Stat(parent.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if !parentInfo.IsDir() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "父路径不是目录"})
		return
	}
	realPath := filepath.Join(parent.RealPath, filepath.Base(path))
	realRule, allowed := whitelistRule(settings.Whitelist, realPath)
	if parent.ReadOnly || !allowed || realRule.ReadOnly {
		writeFileAccessError(c, errFilePathDenied)
		return
	}
	if err := system.CreateFileContentAtomic(realPath, []byte(input.Content)); err != nil {
		if errors.Is(err, os.ErrExist) {
			c.JSON(http.StatusConflict, gin.H{"error": "目标已存在，请选择新文件名"})
			return
		}
		writeFileAccessFSError(c, err)
		return
	}
	created, ok := s.readFileContent(c, node.ID, path)
	if ok {
		c.JSON(http.StatusCreated, created)
	}
}
