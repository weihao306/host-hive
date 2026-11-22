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
// @Description 返回本机或 Agent 节点单个文件或目录的权限、所有者、修改时间和大小。目录会递归统计
// @Description 文件数、子目录数与合计大小；统计达到 20 万条目时 truncated 为 true，
// @Description 语义与本机节点一致。path 必须是绝对路径且位于白名单内，解析符号链接后仍须位于白名单内。
// @Description Agent 通过文件通道读取；未连接返回 503，操作超时返回 504。
// @Description 尚未升级的文件通道 Agent 没有该路由，属性查询会返回 404。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param path query string true "文件或目录绝对路径"
// @Success 200 {object} types.FileStat "路径属性"
// @Failure 400 {object} apiError "路径格式无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或路径不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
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
// @Description 以附件形式下载本机或 Agent 节点白名单内的普通文件，响应带 Content-Disposition 和原文件名。
// @Description 路径必须是绝对路径且位于白名单内；目录和设备等特殊文件不可下载。
// @Description check=1 时只做可下载检查：确认为此刻可读的普通文件后返回文件名与当前大小，
// @Description 不返回内容、不创建会话或任务；检查结果不代表后续下载必然成功，实际下载仍会重新完整校验。
// @Description Agent 节点经 WSS 文件通道按 1 MiB 分块流式传输，控制中心与 Agent 对每个分块重新校验白名单和文件身份，
// @Description 文件不整体载入控制中心内存；通道未连接返回 503，分块读取超时返回 504，
// @Description 传输中文件变化、通道断开或客户端中断时连接提前结束，不再返回 JSON 错误体。
// @Tags 文件
// @Produce json
// @Produce octet-stream
// @Param id path string true "节点 ID"
// @Param path query string true "文件绝对路径"
// @Param check query string false "传 1 时仅检查文件此刻是否可下载，返回文件名与大小，不返回内容"
// @Success 200 {object} fileDownloadCheck "check=1 检查通过时返回文件名与大小；省略 check 时以附件形式返回文件内容"
// @Failure 400 {object} apiError "路径格式无效、目标是目录或不是普通文件"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "文件功能已停用或路径不在白名单内"
// @Failure 404 {object} apiError "节点或文件不存在"
// @Failure 502 {object} apiError "Agent 响应无效"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件分块读取超时"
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
	// 内部分块元数据只在 Agent 文件通道有效；本机控制台路由不接收浏览器携带的
	// 同名头，外部 API 行为保持不变。
	if _, viaAgent := c.Request.Context().Value(agentFileSettingsKey{}).(types.FileSettings); viaAgent {
		download := downloadChunkRequest(c)
		if download == nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "下载范围无效"})
			return
		}
		s.serveDownloadChunk(c, access.RealPath, info.Name(), info, download)
		return
	}
	// check=1 只做可下载检查：真实打开确认此刻可读，复核仍是普通文件后返回
	// 可见路径的文件名与大小，不读取内容、不创建会话或任务。
	if c.Query("check") == "1" {
		file, err := os.Open(access.RealPath)
		if err != nil {
			writeFileAccessFSError(c, err)
			return
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil {
			writeFileAccessFSError(c, err)
			return
		}
		if !opened.Mode().IsRegular() {
			c.JSON(http.StatusBadRequest, gin.H{"error": "只能下载普通文件"})
			return
		}
		c.JSON(http.StatusOK, fileDownloadCheck{Name: downloadAttachmentName(access.Path), Size: opened.Size()})
		return
	}
	c.Header("X-Content-Type-Options", "nosniff")
	c.FileAttachment(access.RealPath, info.Name())
}
