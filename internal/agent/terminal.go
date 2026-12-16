package agent

import (
	"context"
	"encoding/base64"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"

	"host-hive/pkg/types"
)

type agentTerminalUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type terminalWireMessage struct {
	Type      string              `json:"type"`
	SessionID string              `json:"session_id,omitempty"`
	UserID    string              `json:"user_id,omitempty"`
	Data      string              `json:"data,omitempty"`
	Columns   uint16              `json:"columns,omitempty"`
	Rows      uint16              `json:"rows,omitempty"`
	Users     []agentTerminalUser `json:"users,omitempty"`
	Reason    string              `json:"reason,omitempty"`
}

func runAgentTerminal(ctx context.Context, base, credential, nodeID string, logger *slog.Logger) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Second):
	}
	wsURL := strings.Replace(base, "https://", "wss://", 1)
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1) + "/api/agent/terminal"
	backoff := time.Second
	for ctx.Err() == nil {
		headers := http.Header{"Authorization": []string{"Bearer " + credential}}
		conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, headers)
		if err != nil {
			logger.Warn("agent terminal connection failed", "error", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		users := agentTerminalUsers()
		_ = conn.WriteJSON(terminalWireMessage{Type: "hello", Users: users})
		runAgentTerminalConnection(ctx, conn, logger)
		_ = conn.Close()
	}
}

func agentTerminalUsers() []agentTerminalUser {
	if os.Geteuid() != 0 {
		return nil
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return nil
	}
	users := make([]agentTerminalUser, 0)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) != 7 || fields[0] == "" || strings.ContainsAny(fields[0], ";\x00\r\n") {
			continue
		}
		uid, err := strconv.Atoi(fields[2])
		if err != nil || (uid != 0 && uid < 1000) {
			continue
		}
		shell := fields[6]
		if shell == "" || strings.HasSuffix(shell, "/nologin") || strings.HasSuffix(shell, "/false") {
			continue
		}
		if _, err := user.Lookup(fields[0]); err != nil {
			continue
		}
		users = append(users, agentTerminalUser{ID: fields[0], Name: fields[0]})
	}
	return users
}

func agentTerminalUserAllowed(username string) bool {
	for _, candidate := range agentTerminalUsers() {
		if candidate.ID == username {
			return true
		}
	}
	return false
}

func runAgentTerminalConnection(ctx context.Context, conn *websocket.Conn, logger *slog.Logger) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	type running struct {
		session string
		file    *os.File
		command *exec.Cmd
	}
	active := make(map[string]*running)
	var mu sync.Mutex
	var writer sync.Mutex
	send := func(m terminalWireMessage) error {
		writer.Lock()
		defer writer.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteJSON(m)
	}
	stop := func(r *running) {
		// The shell is a session/process-group leader created by pty.Start.
		_ = syscall.Kill(-r.command.Process.Pid, syscall.SIGKILL)
		_ = r.file.Close()
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range active {
			stop(r)
		}
	}()
	go func() { <-ctx.Done(); _ = conn.Close() }()
	conn.SetReadLimit(types.AgentTerminalMaxMessageBytes)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		var m terminalWireMessage
		if err := conn.ReadJSON(&m); err != nil {
			return
		}
		switch m.Type {
		case "ping":
			if send(terminalWireMessage{Type: "pong"}) != nil {
				return
			}
		case "open":
			mu.Lock()
			if len(active) >= 10 || active[m.SessionID] != nil || os.Geteuid() != 0 || m.SessionID == "" {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			account, err := user.Lookup(m.UserID)
			if err != nil || !agentTerminalUserAllowed(m.UserID) {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			uid, uidErr := strconv.ParseUint(account.Uid, 10, 32)
			gid, gidErr := strconv.ParseUint(account.Gid, 10, 32)
			if uidErr != nil || gidErr != nil {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			command := exec.Command("/bin/sh", "-l")
			command.Env = []string{"HOME=" + account.HomeDir, "USER=" + account.Username, "LOGNAME=" + account.Username, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color"}
			groups, groupErr := account.GroupIds()
			if groupErr != nil {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			extraGroups := make([]uint32, 0, len(groups))
			for _, group := range groups {
				value, parseErr := strconv.ParseUint(group, 10, 32)
				if parseErr == nil {
					extraGroups = append(extraGroups, uint32(value))
				}
			}
			command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: extraGroups}}
			file, err := pty.Start(command)
			if err != nil {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "PTY could not start"})
				continue
			}
			current := &running{session: m.SessionID, file: file, command: command}
			active[m.SessionID] = current
			mu.Unlock()
			if m.Columns > 0 && m.Rows > 0 {
				_ = pty.Setsize(file, &pty.Winsize{Cols: m.Columns, Rows: m.Rows})
			}
			go func(session string, output *os.File) {
				defer func() {
					mu.Lock()
					if active[session] == current {
						stop(current)
						delete(active, session)
					}
					mu.Unlock()
					_ = command.Wait()
					_ = send(terminalWireMessage{Type: "exit", SessionID: session, Reason: "pty_exit"})
				}()
				// JSON escaping can expand a byte to six characters.
				buf := make([]byte, 8*1024)
				for {
					n, err := output.Read(buf)
					if n > 0 {
						if send(terminalWireMessage{Type: "output", SessionID: session, Data: base64.StdEncoding.EncodeToString(buf[:n])}) != nil {
							_ = conn.Close()
							return
						}
					}
					if err != nil {
						return
					}
				}
			}(m.SessionID, file)
		case "input":
			mu.Lock()
			if r := active[m.SessionID]; r != nil {
				_, _ = r.file.Write([]byte(m.Data))
			}
			mu.Unlock()
		case "resize":
			mu.Lock()
			if r := active[m.SessionID]; r != nil {
				_ = pty.Setsize(r.file, &pty.Winsize{Cols: m.Columns, Rows: m.Rows})
			}
			mu.Unlock()
		case "close":
			mu.Lock()
			if r := active[m.SessionID]; r != nil {
				stop(r)
				delete(active, m.SessionID)
			}
			mu.Unlock()
		}
	}
}
