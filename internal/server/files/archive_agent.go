// 本文件把打包状态、下载与删除请求转发到 Agent 文件通道，并按分块流式回传压缩包。
package files

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/pkg/types"
)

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
	transfer, err := newFileID()
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法开始下载"})
		return
	}
	var requested atomic.Bool
	defer func() {
		if !requested.Load() {
			return
		}
		// The browser may have disconnected. Release while still holding the
		// channel operation lock, independently of the browser request.
		latest, settingsErr := s.store.GetFileSetting(context.WithoutCancel(c.Request.Context()), nodeID)
		if settingsErr != nil || latest.UpdatedAt == "" {
			latest = defaultFileSettings(nodeID)
		}
		_, err := s.agentArchiveRequest(context.WithoutCancel(c.Request.Context()), peer, latest, http.MethodGet,
			requestPath, nil, &types.FileChannelDownload{ArchiveTransfer: transfer, ReleaseArchive: true, KeepArchive: keep})
		if err != nil {
			peer.conn.Close()
		}
	}()
	initialSettings, err := s.store.GetFileSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	if initialSettings.UpdatedAt == "" {
		initialSettings = defaultFileSettings(nodeID)
	}
	if !initialSettings.Enabled {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "文件功能已停用"})
		return
	}
	for {
		download := &types.FileChannelDownload{Offset: offset, Limit: agentDownloadChunkSize, ArchiveTransfer: transfer, KeepArchive: keep}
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
		latestSettings, settingsErr := s.store.GetFileSetting(c.Request.Context(), nodeID)
		if settingsErr == nil && latestSettings.UpdatedAt == "" {
			latestSettings = defaultFileSettings(nodeID)
		}
		if settingsErr != nil || !latestSettings.Enabled || latestSettings.UpdatedAt != initialSettings.UpdatedAt {
			if settingsErr != nil {
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
			} else {
				if started {
					s.logger.Warn("agent archive download stopped after file settings changed", "node", nodeID, "archive", archiveID)
				} else {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "文件功能已停用或文件访问设置已变化，请重新打包"})
				}
			}
			return
		}
		settings = latestSettings
		requested.Store(true)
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
		latestSettings, settingsErr = s.store.GetFileSetting(c.Request.Context(), nodeID)
		if settingsErr == nil && latestSettings.UpdatedAt == "" {
			latestSettings = defaultFileSettings(nodeID)
		}
		if settingsErr != nil || !latestSettings.Enabled || latestSettings.UpdatedAt != initialSettings.UpdatedAt {
			if !started {
				if settingsErr == nil {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "文件功能已停用或文件访问设置已变化，请重新打包"})
				} else {
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
				}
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
			latestSettings, settingsErr = s.store.GetFileSetting(c.Request.Context(), nodeID)
			if settingsErr == nil && latestSettings.UpdatedAt == "" {
				latestSettings = defaultFileSettings(nodeID)
			}
			if settingsErr != nil || !latestSettings.Enabled || latestSettings.UpdatedAt != initialSettings.UpdatedAt {
				if settingsErr != nil {
					c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
				} else {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "文件功能已停用或文件访问设置已变化，请重新打包"})
				}
				return
			}
			settings = latestSettings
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
			return
		}
	}
}

// agentArchiveStatus 通过文件通道读取 Agent 上的打包状态。
func (s *Handler) agentArchiveStatus(c *gin.Context, peer *fileAgentConnection, settings types.FileSettings, archiveID string) (types.FileArchive, error) {
	response, err := s.agentArchiveRequest(c.Request.Context(), peer, settings, http.MethodGet,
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
	response, err := s.agentArchiveRequest(c.Request.Context(), peer, settings, http.MethodDelete,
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
	return s.agentArchiveRequest(c.Request.Context(), peer, settings, http.MethodGet, requestPath, nil, download)
}

func (s *Handler) agentArchiveRequest(ctx context.Context, peer *fileAgentConnection, settings types.FileSettings, method, requestPath string, data []byte, download *types.FileChannelDownload) (types.FileChannelResponse, error) {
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
	case <-ctx.Done():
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
