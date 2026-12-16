// 本文件拥有 Agent 端终端连接：握手与替换旧连接、心跳与凭据复核、
// 以及 PTY 输出回传到浏览器。
package terminal

import (
	"context"
	"encoding/base64"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
)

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
func (s *Handler) agentTerminal(c *gin.Context) {
	if !httpguard.Secure(c) && !s.allowInsecure() {
		respond.Error(c, 403, "insecure agent WebSocket connections are disabled")
		return
	}
	credential := httpguard.Bearer(c)
	node, err := s.store.AgentNode(c.Request.Context(), credential)
	if err != nil {
		respond.Error(c, 401, "invalid agent credential")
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
