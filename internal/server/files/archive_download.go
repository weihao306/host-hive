// 本文件提供打包状态、下载与取消接口，并在每次访问前复核文件访问策略是否仍然有效。
package files

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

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
		respond.Error(c, http.StatusNotFound, "打包任务不存在或已过期")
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
// @Failure 403 {object} apiError "文件功能已停用或打包后文件访问设置已变化"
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
	viaAgentSettings, viaAgent := c.Request.Context().Value(agentFileSettingsKey{}).(types.FileSettings)
	var transfer string
	if viaAgent {
		transfer = c.GetHeader("X-Host-Hive-Archive-Transfer")
	}
	record := s.findArchive(node.ID, c.Param("archiveID"))
	if record == nil {
		respond.Error(c, http.StatusNotFound, "压缩包不存在或已过期")
		return
	}
	if viaAgent && transfer != "" && c.GetHeader("X-Host-Hive-Archive-Release") == "1" {
		record.mu.Lock()
		if record.transfer == transfer {
			record.transfer = ""
			if c.GetHeader("X-Host-Hive-Archive-Keep") == "1" {
				record.keep = true
				record.expiresAt = time.Now().Add(archiveTTL)
			}
		}
		expired := record.transfer == "" && record.expired(time.Now())
		record.mu.Unlock()
		if expired || !record.keep {
			s.removeArchive(record)
		}
		c.Status(http.StatusNoContent)
		return
	}
	if viaAgent && transfer == "" && c.GetHeader("X-Host-Hive-Archive-Release") == "1" {
		record.mu.Lock()
		if c.GetHeader("X-Host-Hive-Archive-Keep") == "true" {
			record.keep = true
			record.expiresAt = time.Now().Add(archiveTTL)
		}
		record.mu.Unlock()
		c.Status(http.StatusNoContent)
		return
	}
	record.mu.Lock()
	active := transfer != "" && record.transfer == transfer
	expired := record.expired(time.Now())
	removable := expired && record.transfer == ""
	record.mu.Unlock()
	if expired && !active {
		if removable {
			s.removeArchive(record)
		}
		respond.Error(c, http.StatusNotFound, "压缩包不存在或已过期")
		return
	}
	snapshot := record.snapshot()
	if snapshot.Status != archiveStatusReady {
		if snapshot.Status == archiveStatusPacking || snapshot.Status == archiveStatusCanceling {
			respond.Error(c, http.StatusConflict, "压缩包尚未就绪")
		} else {
			respond.Error(c, http.StatusGone, "压缩包不可用")
		}
		return
	}
	var policyErr error
	if viaAgent {
		if !viaAgentSettings.Enabled {
			policyErr = errFileDisabled
		} else if _, policy := archivePolicy(viaAgentSettings); policy != record.policy {
			policyErr = errArchivePolicyChanged
		}
	} else {
		policyErr = s.checkArchivePolicy(c, record)
	}
	if policyErr != nil {
		if errors.Is(policyErr, errFileDisabled) || errors.Is(policyErr, errArchivePolicyChanged) {
			s.removeArchive(record)
			respond.Error(c, http.StatusForbidden, "文件功能已停用或文件访问设置已变化，请重新打包")
		} else {
			respond.Error(c, http.StatusInternalServerError, "无法读取文件设置")
		}
		return
	}
	record.mu.Lock()
	filePath := record.file
	name := record.name
	keep := record.keep
	record.mu.Unlock()
	if viaAgent {
		download := downloadChunkRequest(c)
		if download == nil {
			respond.Error(c, http.StatusBadRequest, "下载范围无效")
			return
		}
		if transfer != "" && !active {
			record.mu.Lock()
			accepted := download.Offset == 0 && record.transfer == "" && !record.expired(time.Now())
			if accepted {
				record.transfer = transfer
			}
			record.mu.Unlock()
			if !accepted {
				respond.Error(c, http.StatusNotFound, "压缩包不存在或已过期")
				return
			}
			record.mu.Lock()
			if c.GetHeader("X-Host-Hive-Archive-Keep") == "1" {
				record.keep = true
			}
			record.mu.Unlock()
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
			respond.Error(c, http.StatusNotFound, "压缩包不存在或已清理")
			return
		}
		respond.Error(c, http.StatusInternalServerError, "无法读取压缩包")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取压缩包")
		return
	}
	c.Header("Content-Type", "application/octet-stream")
	c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	c.Header("Content-Length", strconv.FormatInt(info.Size(), 10))
	c.Header("X-Content-Type-Options", "nosniff")
	c.Status(http.StatusOK)
	for remaining := info.Size(); remaining > 0; {
		if err := s.checkArchivePolicy(c, record); err != nil {
			if errors.Is(err, errFileDisabled) || errors.Is(err, errArchivePolicyChanged) {
				s.removeArchive(record)
			}
			return
		}
		written, err := io.CopyN(c.Writer, file, min(remaining, int64(agentDownloadChunkSize)))
		if err != nil {
			return
		}
		remaining -= written
	}
	if !keep && record.transfer == "" {
		s.removeArchive(record)
	}
}

var errArchivePolicyChanged = errors.New("archive file access settings changed")

func (s *Handler) checkArchivePolicy(c *gin.Context, record *fileArchive) error {
	settings, err := s.fileSettingsFor(c, record.nodeID)
	if err != nil {
		return err
	}
	if !settings.Enabled {
		return errFileDisabled
	}
	_, policy := archivePolicy(settings)
	if policy != record.policy {
		return errArchivePolicyChanged
	}
	return nil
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
		respond.Error(c, http.StatusNotFound, "打包任务不存在或已过期")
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
