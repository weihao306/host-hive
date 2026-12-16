package files

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

type fileAgentRegistry struct {
	sync.Mutex
	nodes map[string]*fileAgentConnection
}
type fileAgentConnection struct {
	credential string
	conn       *websocket.Conn
	operation  sync.Mutex
	responses  chan types.FileChannelResponse
	done       chan struct{}
}

func (s *Handler) CloseNode(nodeID string) {
	if s.fileAgents == nil {
		return
	}
	s.fileAgents.Lock()
	peer := s.fileAgents.nodes[nodeID]
	delete(s.fileAgents.nodes, nodeID)
	s.fileAgents.Unlock()
	if peer != nil {
		peer.conn.Close()
	}
}

// agentFiles accepts the Agent-initiated, transient upload channel.
// @Summary Agent 文件通道
// @Description Agent 主动建立 WebSocket，顺序处理目录浏览、路径属性查询、新建、重命名、权限与属主修改、删除预检、永久删除、分块上传和单文件分块下载请求；每次请求携带最新文件白名单，文件内容不落库。
// @Description 分块下载每块最多 1 MiB，控制中心与 Agent 对每块重新校验凭据、白名单和文件身份，文件不整体载入控制中心内存。断线清理未完成上传，重连不恢复旧会话。默认要求 WSS；开发环境可显式允许 WS。
// @Tags Agent
// @Success 101 "连接升级为 WebSocket"
// @Failure 401 {object} apiError
// @Failure 403 {object} apiError
// @Security AgentBearer
// @Router /api/agent/files [get]
func (s *Handler) AgentFiles(c *gin.Context) {
	if !httpguard.Secure(c) && !s.allowInsecure() {
		respond.Error(c, 403, "insecure agent WebSocket connections are disabled")
		return
	}
	credential := httpguard.Bearer(c)
	nodeID, err := s.store.AgentNode(c.Request.Context(), credential)
	if err != nil {
		respond.Error(c, 401, "invalid agent credential")
		return
	}
	conn, err := fileUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	peer := &fileAgentConnection{credential: credential, conn: conn, responses: make(chan types.FileChannelResponse, 1), done: make(chan struct{})}
	s.fileAgents.Lock()
	old := s.fileAgents.nodes[nodeID]
	s.fileAgents.nodes[nodeID] = peer
	s.fileAgents.Unlock()
	if old != nil {
		old.conn.Close()
	}
	defer func() {
		conn.Close()
		close(peer.done)
		s.fileAgents.Lock()
		if s.fileAgents.nodes[nodeID] == peer {
			delete(s.fileAgents.nodes, nodeID)
		}
		s.fileAgents.Unlock()
	}()
	conn.SetReadLimit(types.AgentFileChannelReadLimit)
	conn.SetReadDeadline(time.Now().Add(60 * time.Second))
	conn.SetPongHandler(func(string) error { return conn.SetReadDeadline(time.Now().Add(60 * time.Second)) })
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-peer.done:
				return
			case <-ticker.C:
				if _, err := s.store.AgentNode(context.Background(), credential); err != nil {
					conn.Close()
					return
				}
				if conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
					conn.Close()
					return
				}
			}
		}
	}()
	for {
		var response types.FileChannelResponse
		if conn.ReadJSON(&response) != nil {
			return
		}
		select {
		case peer.responses <- response:
		default:
			return
		}
	}
}

// forwardAgentFiles runs after administrator authentication and before file handlers.
// Supported operations share one synchronous channel; unrelated features remain unavailable.
func (s *Handler) ForwardAgentFiles(c *gin.Context) {
	route := c.FullPath()
	if !strings.HasPrefix(route, "/api/nodes/:id/files") {
		return
	}
	node, err := s.store.GetNode(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.AbortWithStatusJSON(404, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		c.AbortWithStatusJSON(500, gin.H{"error": "无法读取节点数据"})
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		return
	}
	if node.Disabled || node.Status == types.NodeStatusPending {
		c.AbortWithStatusJSON(403, gin.H{"error": "节点已停用或尚未接纳"})
		return
	}
	if strings.HasSuffix(route, "/settings") {
		return
	}
	downloadRoute := route == "/api/nodes/:id/files/download"
	archiveRoute := strings.HasPrefix(route, "/api/nodes/:id/files/archives")
	transferRoute := strings.HasPrefix(route, "/api/nodes/:id/files/transfers")
	if route != "/api/nodes/:id/files" && route != "/api/nodes/:id/files/stat" && !strings.HasSuffix(route, "/directories") && !strings.Contains(route, "/uploads") && !strings.HasSuffix(route, "/delete/preflight") && !strings.HasSuffix(route, "/permissions") && !downloadRoute && !archiveRoute && !transferRoute {
		return
	}
	deleteRoute := route == "/api/nodes/:id/files" && c.Request.Method == http.MethodDelete
	if c.Request.Method != http.MethodGet && !httpguard.RequireSameOrigin(c) {
		return
	}
	s.fileAgents.Lock()
	peer := s.fileAgents.nodes[node.ID]
	s.fileAgents.Unlock()
	if peer == nil {
		c.AbortWithStatusJSON(503, gin.H{"error": "Agent 文件通道未连接，请升级并启动 Agent"})
		return
	}
	limit := int64(16 << 10)
	if c.Request.Method == http.MethodPut {
		limit = uploadChunkSize
	}
	if deleteRoute || strings.HasSuffix(route, "/delete/preflight") || transferRoute {
		limit = 64 << 10
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if err != nil {
		var large *http.MaxBytesError
		status := 400
		if errors.As(err, &large) {
			status = 413
		}
		c.AbortWithStatusJSON(status, gin.H{"error": "请求体读取失败或超过上限"})
		return
	}
	// Reference and system-path confirmation is enforced by the control center
	// before forwarding; the destination Agent cannot inspect this database.
	if deleteRoute || strings.HasSuffix(route, "/delete/preflight") {
		var deleteInput types.FileDeleteInput
		if json.Unmarshal(data, &deleteInput) == nil && deleteRoute && s.remoteFileDeleteNeedsConfirmation(c.Request.Context(), node.ID, deleteInput) && deleteInput.Confirm != fileDeleteConfirmation {
			c.AbortWithStatusJSON(400, gin.H{"error": "包含敏感路径，请输入 DELETE 完成二次确认"})
			return
		}
	}
	if transferRoute && route == "/api/nodes/:id/files/transfers" && c.Request.Method == http.MethodPost {
		var transfer types.FileTransferInput
		if json.Unmarshal(data, &transfer) == nil && remoteFileTransferNeedsConfirmation(transfer) {
			required := fileTransferConfirmMove
			if strings.EqualFold(strings.TrimSpace(transfer.Action), "copy") {
				required = fileTransferConfirmCopy
			}
			if transfer.Confirm != required {
				c.AbortWithStatusJSON(400, gin.H{"error": "包含敏感路径，请输入对应的大写 COPY 或 MOVE 完成二次确认"})
				return
			}
		}
	}
	peer.operation.Lock()
	defer peer.operation.Unlock()
	if c.Request.Context().Err() != nil {
		c.Abort()
		return
	}
	// Recheck credentials for every operation, including after waiting for the channel.
	// AgentNode also rejects revoked credentials and disabled/pending nodes.
	// The credential itself never leaves the authenticated connection handler.
	authenticatedNode, err := s.store.AgentNode(c.Request.Context(), peer.credential)
	if err != nil || authenticatedNode != node.ID {
		peer.conn.Close()
		c.AbortWithStatusJSON(403, gin.H{"error": "节点不可用"})
		return
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.AbortWithStatusJSON(500, gin.H{"error": "无法读取文件设置"})
		return
	}
	if downloadRoute {
		// One browser download becomes many bounded request/response pairs;
		// the generic single-shot path below cannot carry the stream. The
		// operation lock, credential recheck and settings load above already
		// applied to this whole transfer. check=1 answers fileDownloadCheck
		// after the same first-chunk validation and reads at most one byte.
		s.streamAgentDownload(c, node.ID, peer, c.Query("path"), c.Query("check") == "1")
		// streamAgentDownload finishes the response itself, including the
		// error cases; never fall through to the local DownloadFile handler.
		c.Abort()
		return
	}
	if archiveRoute && strings.HasSuffix(route, "/download") {
		// Archive chunks reuse the same bounded streaming path; the Agent
		// serves the temporary archive by ID after its own status check.
		s.streamAgentArchiveDownload(c, node.ID, peer, c.Param("archiveID"))
		c.Abort()
		return
	}
	path := "/api/nodes/local/files" + strings.TrimPrefix(c.Request.URL.EscapedPath(), "/api/nodes/"+c.Param("id")+"/files")
	if c.Request.URL.RawQuery != "" {
		path += "?" + c.Request.URL.RawQuery
	}
	request := types.FileChannelRequest{Method: c.Request.Method, Path: path, Settings: settings, Data: data}
	peer.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if peer.conn.WriteJSON(request) != nil {
		peer.conn.Close()
		c.AbortWithStatusJSON(503, gin.H{"error": "Agent 文件通道已断开"})
		return
	}
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	select {
	case response := <-peer.responses:
		if response.Status < 200 || response.Status > 599 {
			peer.conn.Close()
			c.AbortWithStatusJSON(502, gin.H{"error": "Agent 响应无效"})
			return
		}
		// The destination Agent has no control-center database. Add persisted
		// old-path references after a successful remote rename, without changing them.
		if route == "/api/nodes/:id/files" && c.Request.Method == http.MethodPut && response.Status == http.StatusOK {
			var rename types.FileRenameInput
			var mutation types.FileMutation
			if json.Unmarshal(data, &rename) == nil && json.Unmarshal(response.Data, &mutation) == nil {
				mutation.AffectedWebsites, mutation.AffectedCertificates = s.affectedFileReferences(c.Request.Context(), node.ID, strings.TrimSpace(rename.Path))
				if encoded, marshalErr := json.Marshal(mutation); marshalErr == nil {
					response.Data = encoded
				}
			}
		}
		if response.Status == http.StatusOK && (strings.HasSuffix(route, "/delete/preflight") || deleteRoute) {
			s.enrichRemoteFileDeleteResponse(c.Request.Context(), node.ID, strings.HasSuffix(route, "/delete/preflight"), data, &response)
		}
		if transferRoute && response.Status >= 200 && response.Status < 300 {
			s.enrichRemoteFileTransferResponse(c.Request.Context(), node.ID, route, data, &response)
		}
		c.Data(response.Status, "application/json; charset=utf-8", response.Data)
		c.Abort()
	case <-peer.done:
		c.AbortWithStatusJSON(503, gin.H{"error": "Agent 文件通道已断开"})
	case <-c.Request.Context().Done():
		// Pausing aborts the browser request. Drain this operation's response
		// before releasing the channel so a subsequent progress query can resume.
		select {
		case <-peer.responses:
		case <-peer.done:
		case <-timer.C:
			peer.conn.Close()
		}
		c.Abort()
	case <-timer.C:
		peer.conn.Close()
		c.AbortWithStatusJSON(504, gin.H{"error": "Agent 文件操作超时，请重试"})
	}
}
