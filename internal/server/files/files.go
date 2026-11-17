package files

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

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
func (s *Handler) ListFiles(c *gin.Context) {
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
	infos, hiddenCount, err := fileops.ListDirectory(access.RealPath, showHidden)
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
	if mount, err := fileops.MountInfo(access.RealPath); err == nil {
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
func (s *Handler) GetFileStat(c *gin.Context) {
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
	info, err := fileops.ReadFileEntry(access.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	entry := fileEntryFromInfo(info, access.ReadOnly)
	entry.Path = access.Path
	stat := types.FileStat{FileEntry: entry}
	if info.Type == "dir" {
		files, dirs, total, sizeErr := fileops.DirectorySummary(access.RealPath)
		stat.FileCount = files
		stat.DirCount = dirs
		stat.TotalSize = total
		stat.Truncated = errors.Is(sizeErr, fileops.ErrFileDirSizeLimit)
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
func (s *Handler) DownloadFile(c *gin.Context) {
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
