package files

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// agentDownloadChunkSize bounds one WSS round trip: after JSON/base64
// framing a 1 MiB fragment stays well below the 8 MiB WebSocket read limit.
const agentDownloadChunkSize = 1 << 20

// agentDownloadChunkTimeout bounds one chunk round trip; a long download is
// a sequence of such windows and is not limited as a whole.
var agentDownloadChunkTimeout = 30 * time.Second

// fileDownloadChunk is one Agent download reply: file identity metadata plus
// a bounded binary fragment. It is framed inside the JSON envelope of the
// file channel and never accumulates across chunks.
type fileDownloadChunk struct {
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	ModifiedNs string `json:"modified_ns"`
	Data       []byte `json:"data,omitempty"`
}

// fileDownloadCheck is the check-mode reply for a downloadable file: the
// visible name and current size of a regular file that is readable right
// now. It carries no content, no session and no promise that a later
// transfer will succeed.
type fileDownloadCheck struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

var (
	errAgentChannelGone     = errors.New("agent file channel disconnected")
	errAgentChannelTimeout  = errors.New("agent file operation timed out")
	errAgentInvalidResponse = errors.New("agent file response invalid")
)

// downloadAttachmentName derives the browser attachment name from the
// requested path; the Agent reply is validated but never used for the header,
// so a hostile Agent cannot rename the downloaded file.
func downloadAttachmentName(path string) string {
	name := filepath.Base(strings.TrimSpace(path))
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, 0) {
		return "download"
	}
	return name
}

// validDownloadName accepts one plain file name in the chunk metadata; it
// anchors the identity checks of every subsequent chunk.
func validDownloadName(name string) bool {
	return name != "" && name != "." && name != ".." &&
		!strings.ContainsRune(name, 0) && !strings.Contains(name, "/")
}

// validModifiedNs accepts the nanosecond mtime reported by the Agent; an empty
// or unparseable value would poison the identity check of later chunks.
func validModifiedNs(value string) bool {
	_, err := strconv.ParseInt(value, 10, 64)
	return err == nil
}

// downloadChunkRequest parses the internal chunk metadata attached by the
// control center over the file channel. Browsers must never drive it; the
// callers gate it on the Agent channel context.
func downloadChunkRequest(c *gin.Context) *types.FileChannelDownload {
	offset, offsetErr := strconv.ParseInt(c.GetHeader("X-Host-Hive-Download-Offset"), 10, 64)
	limit, limitErr := strconv.ParseInt(c.GetHeader("X-Host-Hive-Download-Limit"), 10, 64)
	expectSize, expectErr := strconv.ParseInt(c.GetHeader("X-Host-Hive-Download-Expect-Size"), 10, 64)
	if offsetErr != nil || limitErr != nil || expectErr != nil {
		return nil
	}
	return &types.FileChannelDownload{
		Offset:           offset,
		Limit:            limit,
		ExpectSize:       expectSize,
		ExpectModifiedNs: c.GetHeader("X-Host-Hive-Download-Expect-Modified"),
	}
}

// serveDownloadChunk answers one chunk of a whitelisted file on the Agent
// host. The whitelist, symbolic-link resolution and file identity are all
// revalidated against the local file system for every chunk; the file is
// opened for real (even when empty), checked with os.SameFile and re-statted
// after the read, so a file that changes during the transfer answers 409 and
// the control center stops the stream instead of shipping stale bytes.
func (s *Handler) serveDownloadChunk(c *gin.Context, realPath, name string, info fs.FileInfo, download *types.FileChannelDownload) {
	size := info.Size()
	modifiedNs := strconv.FormatInt(info.ModTime().UnixNano(), 10)
	if download.Offset < 0 || download.Limit <= 0 || download.Offset > size || (size > 0 && download.Offset == size) {
		respond.Error(c, http.StatusBadRequest, "下载范围无效")
		return
	}
	// ExpectSize is zero on the first chunk and must identify the same file
	// for every chunk after it.
	if download.ExpectSize > 0 && (size != download.ExpectSize || modifiedNs != download.ExpectModifiedNs) {
		respond.Error(c, http.StatusConflict, "文件在下载过程中发生变化")
		return
	}
	// The file is opened for every chunk, including the single empty chunk
	// of a zero-byte file, so read permission is verified either way.
	file, err := os.Open(realPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) ||
		opened.Size() != size || opened.ModTime().UnixNano() != info.ModTime().UnixNano() {
		respond.
			// The path now resolves to a different file than the one the
			// request was validated against.
			Error(c, http.StatusConflict, "文件在下载过程中发生变化")
		return
	}
	if size == 0 {
		c.JSON(http.StatusOK, fileDownloadChunk{Name: name, Size: 0, ModifiedNs: modifiedNs})
		return
	}
	limit := download.Limit
	if remaining := size - download.Offset; limit > remaining {
		limit = remaining
	}
	if limit > agentDownloadChunkSize {
		limit = agentDownloadChunkSize
	}
	if _, err := file.Seek(download.Offset, io.SeekStart); err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取文件")
		return
	}
	data := make([]byte, limit)
	read, err := io.ReadFull(file, data)
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		respond.
			// The file shrank below the requested range while reading.
			Error(c, http.StatusConflict, "文件在下载过程中发生变化")
	case err != nil && !errors.Is(err, io.EOF):
		respond.Error(c, http.StatusInternalServerError, "无法读取文件")
	default:
		// Re-stat through the same handle after the read: identity, mtime
		// and size must still match the chunk header or the fragment is
		// stale.
		after, statErr := file.Stat()
		if statErr != nil || !os.SameFile(opened, after) ||
			after.Size() != opened.Size() || after.ModTime().UnixNano() != opened.ModTime().UnixNano() {
			respond.Error(c, http.StatusConflict, "文件在下载过程中发生变化")
			return
		}
		c.JSON(http.StatusOK, fileDownloadChunk{Name: name, Size: size, ModifiedNs: modifiedNs, Data: data[:read]})
	}
}

// streamAgentDownload streams one browser download through the file channel.
// Each round trip transfers at most agentDownloadChunkSize; the credential,
// the latest whitelist and the file identity are revalidated before every
// chunk, and the browser receives an attachment named after the requested
// path while the full file never accumulates in control-center memory. In
// checkOnly mode the first chunk request reads at most one byte and, once its
// strict validation passes, answers fileDownloadCheck and releases the
// operation lock without starting a body. The caller must hold
// peer.operation; once the response headers are sent an error can only be
// logged and drop the connection.
func (s *Handler) streamAgentDownload(c *gin.Context, nodeID string, peer *fileAgentConnection, path string, checkOnly bool) {
	meta := fileDownloadChunk{}
	started := false
	offset := int64(0)
	fail := func(err error) {
		s.logger.Error("agent file download failed", "node", nodeID, "path", path, "started", started, "offset", offset, "error", err)
		if !started {
			switch {
			case errors.Is(err, errAgentChannelGone):
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "Agent 文件通道未连接，请升级并启动 Agent"})
			case errors.Is(err, errAgentChannelTimeout):
				c.AbortWithStatusJSON(http.StatusGatewayTimeout, gin.H{"error": "Agent 文件操作超时，请重试"})
			case errors.Is(err, errAgentInvalidResponse):
				c.AbortWithStatusJSON(http.StatusBadGateway, gin.H{"error": "Agent 响应无效"})
			default:
				// The browser request was cancelled.
				c.Abort()
			}
		}
	}
	for {
		limit := int64(agentDownloadChunkSize)
		if checkOnly {
			// The check only proves readability; one byte is enough.
			limit = 1
		}
		download := &types.FileChannelDownload{Offset: offset, Limit: limit}
		if started {
			download.ExpectSize = meta.Size
			download.ExpectModifiedNs = meta.ModifiedNs
		}
		// Credentials can be revoked while a large transfer is in flight;
		// every chunk rechecks the node and a revoked credential closes the
		// channel instead of shipping further bytes to it.
		authenticatedNode, authErr := s.store.AgentNode(c.Request.Context(), peer.credential)
		if c.Request.Context().Err() != nil {
			fail(context.Canceled)
			return
		}
		if authErr != nil || authenticatedNode != nodeID {
			peer.conn.Close()
			if started {
				s.logger.Error("agent file download stopped", "node", nodeID, "path", path, "started", true, "offset", offset, "reason", "agent node unavailable")
			} else {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "节点不可用"})
			}
			return
		}
		// The whitelist can change while a large transfer is in flight;
		// every chunk is revalidated with the latest settings.
		settings, err := s.fileSettingsFor(c, nodeID)
		if err != nil {
			if started {
				// The response already began; only the connection can be
				// terminated now, never a JSON error body.
				s.logger.Error("agent file download failed", "node", nodeID, "path", path, "started", true, "offset", offset, "error", err)
			} else {
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
			}
			return
		}
		response, err := s.agentDownloadChunk(c, peer, settings, path, download)
		if err != nil {
			fail(err)
			return
		}
		if response.Status != http.StatusOK {
			if !started {
				c.Data(response.Status, "application/json; charset=utf-8", response.Data)
			} else {
				// For example 409: the file changed mid-transfer. The
				// response already began, so only the connection can be
				// terminated now.
				s.logger.Error("agent file download failed", "node", nodeID, "path", path, "started", true, "offset", offset, "status", response.Status)
			}
			return
		}
		var payload fileDownloadChunk
		invalid := func() {
			peer.conn.Close()
			fail(errAgentInvalidResponse)
		}
		if err := json.Unmarshal(response.Data, &payload); err != nil {
			invalid()
			return
		}
		if int64(len(payload.Data)) > download.Limit {
			invalid()
			return
		}
		if !started {
			// The first chunk names the file for the whole transfer; reject a
			// reply whose metadata cannot anchor the identity checks of the
			// later chunks.
			if payload.Size < 0 || !validDownloadName(payload.Name) || !validModifiedNs(payload.ModifiedNs) ||
				int64(len(payload.Data)) > payload.Size {
				invalid()
				return
			}
			if checkOnly {
				// Preparation check: the file is readable and regular right
				// now; report the name and size of the requested path and
				// stop before any response body starts, so the operation
				// lock releases with the JSON answer.
				c.JSON(http.StatusOK, fileDownloadCheck{Name: downloadAttachmentName(path), Size: payload.Size})
				return
			}
			meta = payload
			// The attachment name comes from the browser request, never from
			// the Agent reply; FormatMediaType quotes and RFC 5987-encodes it
			// for names that carry quotes or non-ASCII characters.
			c.Header("Content-Type", "application/octet-stream")
			c.Header("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": downloadAttachmentName(path)}))
			c.Header("Content-Length", strconv.FormatInt(payload.Size, 10))
			c.Header("X-Content-Type-Options", "nosniff")
			c.Status(http.StatusOK)
			started = true
		} else {
			// Every later chunk must still describe the very same file and
			// stay within the bytes that remain.
			if payload.Size != meta.Size || payload.ModifiedNs != meta.ModifiedNs || payload.Name != meta.Name ||
				payload.Size < offset || int64(len(payload.Data)) > meta.Size-offset {
				invalid()
				return
			}
		}
		if len(payload.Data) == 0 && offset < meta.Size {
			// The Agent made no progress; stop instead of looping forever.
			s.logger.Error("agent file download stalled", "node", nodeID, "path", path, "started", started, "offset", offset, "size", meta.Size)
			return
		}
		if len(payload.Data) > 0 {
			if _, err := c.Writer.Write(payload.Data); err != nil {
				// The browser went away or the write failed; the response
				// can only be terminated, never replaced by JSON.
				s.logger.Error("agent file download write failed", "node", nodeID, "path", path, "started", started, "offset", offset, "error", err)
				return
			}
		}
		offset += int64(len(payload.Data))
		if offset >= meta.Size {
			return
		}
	}
}

// agentDownloadChunk sends one chunk request over the file channel and waits
// for its reply. The caller must hold peer.operation.
func (s *Handler) agentDownloadChunk(c *gin.Context, peer *fileAgentConnection, settings types.FileSettings, path string, download *types.FileChannelDownload) (types.FileChannelResponse, error) {
	request := types.FileChannelRequest{
		Method:   http.MethodGet,
		Path:     "/api/nodes/local/files/download?path=" + url.QueryEscape(path),
		Settings: settings,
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
	case <-c.Request.Context().Done():
		// The browser request went away. Drain this operation's reply before
		// releasing the channel so the next operation can proceed.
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
