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
	if node.ConnectionType != "agent" || node.Disabled || node.Status == "pending" {
		c.JSON(403, gin.H{"error": "terminal requires an active Agent node"})
		return false
	}
	return true
}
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
	_ = writeTerminal(t.agent.agent, terminalMessage{Type: "close", SessionID: metadata.ID, Reason: reason})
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
	_ = connection.agent.conn.Close()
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
			err := s.store.CreateTerminalSession(c.Request.Context(), active.metadata)
			if err != nil {
				active = nil
				s.terminal.Unlock()
				return
			}
			agent.sessions[active.metadata.ID] = active
			s.terminal.Unlock()
			m.SessionID = active.metadata.ID
			if writeTerminal(agent.agent, m) != nil {
				return
			}
			_ = writeTerminal(browser, terminalMessage{Type: "opened", SessionID: active.metadata.ID})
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
			if writeTerminal(active.agent.agent, m) != nil {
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
