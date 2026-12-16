// 本文件拥有终端功能的共用部分：连接与会话模型、节点注册表、消息与限额常量、
// 节点守卫和会话结束/清理流程。Agent 端与浏览器端的 WebSocket 处理器分别在
// terminal_agent.go 与 terminal_browser.go。
package terminal

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

const (
	terminalMaxSessions = 10
	terminalMaxMessage  = types.AgentTerminalMaxMessageBytes
	terminalMaxDuration = 30 * time.Minute
	terminalIdleTimeout = 10 * time.Minute
	terminalHeartbeat   = 20 * time.Second
	terminalDisconnect  = 60 * time.Second
	terminalOutputLimit = 1 << 20
)

type terminalUser = schema.TerminalUser // @name server.terminalUser
type terminalMessage struct {
	Type      string         `json:"type"`
	SessionID string         `json:"session_id,omitempty"`
	UserID    string         `json:"user_id,omitempty"`
	Data      string         `json:"data,omitempty"`
	Columns   uint16         `json:"columns,omitempty"`
	Rows      uint16         `json:"rows,omitempty"`
	Users     []terminalUser `json:"users,omitempty"`
	Reason    string         `json:"reason,omitempty"`
}
type terminalPeer struct {
	conn  *websocket.Conn
	write sync.Mutex
}

func writeTerminal(p *terminalPeer, m terminalMessage) error {
	p.write.Lock()
	defer p.write.Unlock()
	_ = p.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return p.conn.WriteJSON(m)
}

type liveTerminal struct {
	metadata  storage.TerminalSession
	browser   *terminalPeer
	agent     *terminalConnection
	local     *localTerminal
	lastInput time.Time
	window    time.Time
	output    int
	reason    string
}
type terminalConnection struct {
	agent    *terminalPeer
	users    []terminalUser
	sessions map[string]*liveTerminal
}
type terminalRegistry struct {
	sync.Mutex
	nodes map[string]*terminalConnection
}

func newTerminalRegistry() *terminalRegistry {
	return &terminalRegistry{nodes: make(map[string]*terminalConnection)}
}

var terminalUpgrader = websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 16 * 1024}
var terminalUsernamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}\$?$`)

func (s *Handler) RegisterSockets(r *gin.Engine) {
	if s.terminal == nil {
		s.terminal = newTerminalRegistry()
	}
	r.GET("/api/agent/terminal", s.agentTerminal)
	r.GET("/api/nodes/:id/terminal/ws", s.browserTerminal)
}

// Only trust TLS termination headers from a loopback reverse proxy. The proxy
// must overwrite these headers, and its upstream listener must remain private.
func terminalOrigin(c *gin.Context) bool {
	u, err := url.Parse(c.GetHeader("Origin"))
	if err != nil || u.Host == "" {
		return false
	}
	scheme := "http"
	if httpguard.Secure(c) {
		scheme = "https"
	}
	return u.Scheme == scheme && strings.EqualFold(u.Host, c.Request.Host)
}
func (s *Handler) terminalNode(c *gin.Context) bool {
	node, err := s.store.GetNode(c.Request.Context(), c.Param("id"))
	if err != nil {
		respond.Error(c, 404, "node not found")
		return false
	}
	if (node.ID != localNodeID || node.ConnectionType != types.NodeConnectionLocal) && (node.ConnectionType != types.NodeConnectionAgent || node.Disabled || node.Status == types.NodeStatusPending) {
		respond.Error(c, 403, "terminal requires the local node or an active Agent node")
		return false
	}
	if node.ID == localNodeID && node.ConnectionType == types.NodeConnectionLocal {
		s.terminal.Lock()
		if s.terminal.nodes[node.ID] == nil {
			s.terminal.nodes[node.ID] = &terminalConnection{sessions: make(map[string]*liveTerminal)}
		}
		s.terminal.nodes[node.ID].users = localTerminalUsers()
		s.terminal.Unlock()
	}
	return true
}

// listTerminalUsers 返回本机或已连接 Agent 的可交互系统用户列表。
//
// @Summary 获取终端可选用户
// @Description 返回本机账号数据库或已连接 Agent 声明的、具有可交互 shell 的固定用户列表。
// @Description 本机以非 root 运行时仅提供当前账号，以 root 运行时提供 root 和 UID 不小于 1000 的交互账号。
// @Description 浏览器只能从中选择。非本机且不是活跃 Agent 时返回 403，Agent 终端尚未连接时返回 503。需要管理员会话。
// @Tags 终端
// @Produce json
// @Param id path string true "节点 ID，本机或活跃的 Agent 节点"
// @Success 200 {object} terminalUsersResponse
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "终端要求本机或活跃的 Agent 节点"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 503 {object} apiError "Agent 终端尚未连接"
// @Router /api/nodes/{id}/terminal/users [get]
func (s *Handler) ListUsers(c *gin.Context) {
	if !s.terminalNode(c) {
		return
	}
	s.terminal.Lock()
	defer s.terminal.Unlock()
	connection := s.terminal.nodes[c.Param("id")]
	if connection == nil {
		respond.Error(c, 503, "agent terminal is not connected")
		return
	}
	c.JSON(200, gin.H{"users": connection.users})
}
func (s *Handler) endTerminal(t *liveTerminal, reason string) {
	s.terminal.Lock()
	if t.reason != "" {
		s.terminal.Unlock()
		return
	}
	t.reason = reason
	delete(t.agent.sessions, t.metadata.ID)
	metadata := t.metadata
	s.terminal.Unlock()
	if t.local != nil {
		t.local.stop()
	} else {
		_ = writeTerminal(t.agent.agent, terminalMessage{Type: "close", SessionID: metadata.ID, Reason: reason})
	}
	_ = writeTerminal(t.browser, terminalMessage{Type: "exit", Reason: reason})
	_ = t.browser.conn.Close()
	if err := s.store.FinishTerminalSession(context.Background(), metadata.ID, reason, metadata.InputBytes, metadata.OutputBytes, metadata.Columns, metadata.Rows); err != nil {
		s.logger.Error("finish terminal metadata", "error", err)
	}
}
func (s *Handler) disconnectTerminalAgent(node string, connection *terminalConnection, reason string) {
	s.terminal.Lock()
	if s.terminal.nodes[node] == connection {
		delete(s.terminal.nodes, node)
	}
	sessions := make([]*liveTerminal, 0, len(connection.sessions))
	for _, t := range connection.sessions {
		sessions = append(sessions, t)
	}
	s.terminal.Unlock()
	for _, t := range sessions {
		s.endTerminal(t, reason)
	}
	if connection.agent != nil {
		_ = connection.agent.conn.Close()
	}
}
func (s *Handler) CloseNode(node, reason string) {
	if s.terminal == nil {
		return
	}
	s.terminal.Lock()
	connection := s.terminal.nodes[node]
	s.terminal.Unlock()
	if connection != nil {
		s.disconnectTerminalAgent(node, connection, reason)
	}
}

// watchTerminal 每秒检查一次会话时限：超过最长时长或空闲超时、管理员会话已失效时结束会话。
func (s *Handler) watchTerminal(t *liveTerminal, cookie string) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for now := range ticker.C {
		s.terminal.Lock()
		closed := t.reason != ""
		reason := ""
		if now.Sub(t.metadata.StartedAt) >= terminalMaxDuration {
			reason = "maximum_duration"
		} else if now.Sub(t.lastInput) >= terminalIdleTimeout {
			reason = "idle_timeout"
		}
		s.terminal.Unlock()
		if closed {
			return
		}
		if _, ok := s.store.SessionUsername(context.Background(), cookie); !ok {
			reason = "administrator_session_expired"
		}
		if reason != "" {
			s.endTerminal(t, reason)
			return
		}
	}
}
