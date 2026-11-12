package server

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"host-hive/internal/storage"
)

const (
	terminalMaxSessions = 10
	terminalMaxMessage  = 64 * 1024
	terminalMaxDuration = 30 * time.Minute
	terminalIdleTimeout = 10 * time.Minute
	terminalHeartbeat   = 20 * time.Second
	terminalDisconnect  = 60 * time.Second
	terminalOutputLimit = 1 << 20
)

type terminalUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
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

func registerTerminalRoutes(r *gin.Engine, s *Server) {
	if s.terminal == nil {
		s.terminal = newTerminalRegistry()
	}
	r.GET("/api/agent/terminal", s.agentTerminal)
	r.GET("/api/nodes/:id/terminal/ws", s.browserTerminal)
}

// Only trust TLS termination headers from a loopback reverse proxy. The proxy
// must overwrite these headers, and its upstream listener must remain private.
func terminalSecure(c *gin.Context) bool {
	return c.Request.TLS != nil || isLoopbackRequest(c.Request.RemoteAddr) && strings.EqualFold(c.GetHeader("X-Forwarded-Proto"), "https")
}
func terminalOrigin(c *gin.Context) bool {
	u, err := url.Parse(c.GetHeader("Origin"))
	if err != nil || u.Host == "" {
		return false
	}
	scheme := "http"
	if terminalSecure(c) {
		scheme = "https"
	}
	return u.Scheme == scheme && strings.EqualFold(u.Host, c.Request.Host)
}
func (s *Server) terminalNode(c *gin.Context) bool {
	node, err := s.store.GetNode(c.Request.Context(), c.Param("id"))
	if err != nil {
		c.JSON(404, gin.H{"error": "node not found"})
		return false
	}
	if (node.ID != localNodeID || node.ConnectionType != "local") && (node.ConnectionType != "agent" || node.Disabled || node.Status == "pending") {
		c.JSON(403, gin.H{"error": "terminal requires the local node or an active Agent node"})
		return false
	}
	if node.ID == localNodeID && node.ConnectionType == "local" {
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
func (s *Server) listTerminalUsers(c *gin.Context) {
	if !s.terminalNode(c) {
		return
	}
	s.terminal.Lock()
	defer s.terminal.Unlock()
	connection := s.terminal.nodes[c.Param("id")]
	if connection == nil {
		c.JSON(503, gin.H{"error": "agent terminal is not connected"})
		return
	}
	c.JSON(200, gin.H{"users": connection.users})
}
func (s *Server) endTerminal(t *liveTerminal, reason string) {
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
func (s *Server) disconnectTerminalAgent(node string, connection *terminalConnection, reason string) {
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
func (s *Server) closeNodeTerminal(node, reason string) {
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

// agentTerminal 接受 Agent 主动建立的终端 WebSocket 连接。
//
// @Summary Agent 终端连接（WebSocket）
// @Description Agent 使用节点凭据主动建立 WebSocket，用于转发浏览器终端的输入输出。
// @Description 消息为 JSON，字段包括 type（open/close/data/resize/ping/pong/users/exit 等）、
// @Description session_id、user_id、data、columns、rows、users 和 reason。
// @Description 每节点只保留一条 Agent 连接，新连接建立时旧连接及其会话被关闭；每节点最多 10 个并行会话，
// @Description 单会话最长 30 分钟、10 分钟无输入结束，单消息上限 64 KiB，输出超过每秒 1 MiB 时结束会话。
// @Description 默认只允许 WSS；仅在显式设置 allow_insecure_agent_connections 时允许开发环境 WS。
// @Description 终端内容只在内存中转发，不写入日志或数据库。
// @Tags 终端
// @Produce json
// @Success 101 "连接已升级为 WebSocket"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 403 {object} apiError "未启用不安全连接且当前不是 WSS"
// @Security AgentBearer
// @Router /api/agent/terminal [get]
func (s *Server) agentTerminal(c *gin.Context) {
	if !terminalSecure(c) && !s.allowInsecureAgentConnections {
		c.JSON(403, gin.H{"error": "insecure agent WebSocket connections are disabled"})
		return
	}
	credential := bearer(c)
	node, err := s.store.AgentNode(c.Request.Context(), credential)
	if err != nil {
		c.JSON(401, gin.H{"error": "invalid agent credential"})
		return
	}
	conn, err := terminalUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	connection := &terminalConnection{agent: &terminalPeer{conn: conn}, sessions: make(map[string]*liveTerminal)}
	s.terminal.Lock()
	old := s.terminal.nodes[node]
	s.terminal.nodes[node] = connection
	s.terminal.Unlock()
	if old != nil {
		s.disconnectTerminalAgent(node, old, "agent_replaced")
	}
	defer s.disconnectTerminalAgent(node, connection, "agent_disconnected")
	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(terminalHeartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if _, err := s.store.AgentNode(context.Background(), credential); err != nil {
					s.disconnectTerminalAgent(node, connection, "credential_revoked")
					return
				}
				if writeTerminal(connection.agent, terminalMessage{Type: "ping"}) != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	conn.SetReadLimit(terminalMaxMessage)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(terminalDisconnect))
		var m terminalMessage
		if conn.ReadJSON(&m) != nil {
			return
		}
		s.terminal.Lock()
		if s.terminal.nodes[node] != connection {
			s.terminal.Unlock()
			return
		}
		if m.Type == "hello" {
			connection.users = []terminalUser{}
			seen := make(map[string]bool)
			for _, u := range m.Users {
				if terminalUsernamePattern.MatchString(u.ID) && !seen[u.ID] {
					seen[u.ID] = true
					connection.users = append(connection.users, terminalUser{ID: u.ID, Name: u.ID})
				}
			}
			s.terminal.Unlock()
			continue
		}
		t := connection.sessions[m.SessionID]
		if t == nil {
			s.terminal.Unlock()
			continue
		}
		if m.Type == "output" {
			data, err := base64.StdEncoding.DecodeString(m.Data)
			if err != nil {
				s.terminal.Unlock()
				s.endTerminal(t, "invalid_output")
				continue
			}
			now := time.Now()
			if now.Sub(t.window) >= time.Second {
				t.window = now
				t.output = 0
			}
			t.output += len(data)
			t.metadata.OutputBytes += uint64(len(data))
			exceeded := t.output > terminalOutputLimit
			s.terminal.Unlock()
			if exceeded {
				s.endTerminal(t, "output_limit")
				continue
			}
			if writeTerminal(t.browser, m) != nil {
				s.endTerminal(t, "browser_disconnected")
			}
		} else {
			s.terminal.Unlock()
			if m.Type == "exit" || m.Type == "error" {
				s.endTerminal(t, "pty_exit")
			}
		}
	}
}

// browserTerminal 接受管理员浏览器建立的终端 WebSocket 连接。
//
// @Summary 浏览器终端连接（WebSocket）
// @Description 管理员会话建立浏览器终端 WebSocket。浏览器只持有会话 Cookie，不会收到 Agent 地址或凭据；
// @Description 连接要求 Origin 与 Host 一致，默认要求 HTTPS/WSS，仅在显式设置
// @Description allow_insecure_agent_connections 时允许开发环境 HTTP/WS。
// @Description 消息为 JSON：浏览器发送 open（附 user_id、columns、rows）、data、resize、ping 和 close，
// @Description 服务端返回 data、users、pong、exit 和 close（附 reason）。
// @Description 每管理员最多 10 个活动会话，单会话最长 30 分钟、10 分钟无输入结束，单消息上限 64 KiB。
// @Description 终端内容只在内存中转发，数据库只记录会话元数据。
// @Description 本机节点由控制中心直接启动 PTY，无需 Agent 或 SSH 服务；权限受控制中心运行账号限制。
// @Tags 终端
// @Produce json
// @Param id path string true "节点 ID，本机或活跃的 Agent 节点"
// @Success 101 "连接已升级为 WebSocket"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin 被拒绝、要求 HTTPS，或节点不支持终端"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/terminal/ws [get]
func (s *Server) browserTerminal(c *gin.Context) {
	if !s.validRequestSession(c) {
		c.JSON(401, gin.H{"error": "authentication required"})
		return
	}
	if !terminalOrigin(c) {
		c.JSON(403, gin.H{"error": "request origin rejected"})
		return
	}
	if !terminalSecure(c) && !s.allowInsecureAgentConnections {
		c.JSON(403, gin.H{"error": "HTTPS is required"})
		return
	}
	if !s.terminalNode(c) {
		return
	}
	conn, err := terminalUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	browser := &terminalPeer{conn: conn}
	defer conn.Close()
	var active *liveTerminal
	defer func() {
		if active != nil {
			s.endTerminal(active, "browser_disconnected")
		}
	}()
	conn.SetReadLimit(terminalMaxMessage)
	_ = conn.SetReadDeadline(time.Now().Add(terminalDisconnect))
	for {
		var m terminalMessage
		if conn.ReadJSON(&m) != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(terminalDisconnect))
		if m.Type == "ping" {
			if writeTerminal(browser, terminalMessage{Type: "pong"}) != nil {
				return
			}
			continue
		}
		if m.Type == "open" && active == nil {
			s.terminal.Lock()
			agent := s.terminal.nodes[c.Param("id")]
			reason := ""
			if agent == nil {
				reason = "agent terminal is not connected"
			} else if len(agent.sessions) >= terminalMaxSessions {
				reason = "node session limit reached"
			} else {
				valid := false
				for _, u := range agent.users {
					if u.ID == m.UserID {
						valid = true
					}
				}
				if !valid {
					reason = "invalid user"
				}
			}
			count := 0
			for _, a := range s.terminal.nodes {
				for _, t := range a.sessions {
					if t.metadata.Owner == c.GetString("username") {
						count++
					}
				}
			}
			if count >= terminalMaxSessions {
				reason = "administrator session limit reached"
			}
			if reason != "" {
				s.terminal.Unlock()
				_ = writeTerminal(browser, terminalMessage{Type: "error", Reason: reason})
				return
			}
			raw := make([]byte, 16)
			if _, err := rand.Read(raw); err != nil {
				s.terminal.Unlock()
				return
			}
			if m.Columns == 0 {
				m.Columns = 80
			}
			if m.Rows == 0 {
				m.Rows = 24
			}
			active = &liveTerminal{metadata: storage.TerminalSession{ID: hex.EncodeToString(raw), NodeID: c.Param("id"), Owner: c.GetString("username"), UserID: m.UserID, Status: "running", StartedAt: time.Now().UTC(), Columns: m.Columns, Rows: m.Rows}, browser: browser, agent: agent, lastInput: time.Now()}
			if agent.agent == nil {
				active.local, err = startLocalTerminal(m.UserID, m.Columns, m.Rows)
				if err != nil {
					active = nil
					s.terminal.Unlock()
					_ = writeTerminal(browser, terminalMessage{Type: "error", Reason: "local PTY could not start"})
					return
				}
			}
			err := s.store.CreateTerminalSession(c.Request.Context(), active.metadata)
			if err != nil {
				if active.local != nil {
					active.local.stop()
					_ = active.local.command.Wait()
				}
				active = nil
				s.terminal.Unlock()
				return
			}
			agent.sessions[active.metadata.ID] = active
			s.terminal.Unlock()
			m.SessionID = active.metadata.ID
			if active.local == nil && writeTerminal(agent.agent, m) != nil {
				return
			}
			_ = writeTerminal(browser, terminalMessage{Type: "opened", SessionID: active.metadata.ID})
			if active.local != nil {
				go s.readLocalTerminal(active)
			}
			cookie, _ := c.Cookie(authCookieName)
			go s.watchTerminal(active, cookie)
			continue
		}
		if active == nil {
			continue
		}
		s.terminal.Lock()
		closed := active.reason != ""
		if m.Type == "input" {
			active.metadata.InputBytes += uint64(len(m.Data))
			active.lastInput = time.Now()
		}
		if m.Type == "resize" && m.Columns > 0 && m.Rows > 0 {
			active.metadata.Columns = m.Columns
			active.metadata.Rows = m.Rows
		}
		s.terminal.Unlock()
		if closed {
			return
		}
		switch m.Type {
		case "input", "resize":
			m.SessionID = active.metadata.ID
			if active.local != nil {
				if active.local.send(m) != nil {
					return
				}
			} else if writeTerminal(active.agent.agent, m) != nil {
				return
			}
		case "close":
			s.endTerminal(active, "user_closed")
			return
		}
	}
}
func (s *Server) watchTerminal(t *liveTerminal, cookie string) {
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
