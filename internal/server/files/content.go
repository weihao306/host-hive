package files

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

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
func (s *Handler) GetFileContent(c *gin.Context) {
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
func (s *Handler) readFileContent(c *gin.Context, nodeID, rawPath string) (types.FileContent, bool) {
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
	info, err := fileops.ReadFileEntry(access.RealPath)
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
	loaded, err := fileops.ReadFileContent(access.RealPath)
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
func (s *Handler) SaveFileContent(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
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
	if len(input.Content) > fileops.MaxFileContentSize {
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
	if err := fileops.WriteFileContentAtomic(access.RealPath, []byte(input.Content), info.ModTime()); err != nil {
		if errors.Is(err, fileops.ErrFileChanged) {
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
func (s *Handler) CreateFileContent(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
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
	if len(input.Content) > fileops.MaxFileContentSize || strings.ContainsRune(input.Content, 0) || !utf8.ValidString(input.Content) {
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
	if err := fileops.CreateFileContentAtomic(realPath, []byte(input.Content)); err != nil {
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
