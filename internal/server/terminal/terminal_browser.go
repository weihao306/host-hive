// 本文件拥有浏览器端终端连接：会话认证与 Origin 校验、打开会话的配额与用户校验、
// 输入/resize 转发到本机 PTY 或 Agent，以及关闭。
package terminal

import (
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
)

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
func (s *Handler) browserTerminal(c *gin.Context) {
	if !s.auth.ValidSession(c) {
		respond.Error(c, 401, "authentication required")
		return
	}
	if !terminalOrigin(c) {
		respond.Error(c, 403, "request origin rejected")
		return
	}
	if !httpguard.Secure(c) && !s.allowInsecure() {
		respond.Error(c, 403, "HTTPS is required")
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
			cookie, _ := c.Cookie(auth.CookieName)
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
