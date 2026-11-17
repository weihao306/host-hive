package terminal

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/user"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func TestLocalTerminalAccountIdentity(t *testing.T) {
	for _, account := range localTerminalUsers() {
		t.Run(account.ID, func(t *testing.T) {
			identity, err := user.Lookup(account.ID)
			if err != nil {
				t.Fatal(err)
			}
			if os.Geteuid() != 0 && identity.Uid != fmt.Sprint(os.Geteuid()) {
				t.Fatalf("non-root server advertised another account: %s", identity.Uid)
			}
			terminal, err := startLocalTerminal(account.ID, 80, 24)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { terminal.stop(); _ = terminal.command.Wait() }()
			_ = terminal.file.SetReadDeadline(time.Now().Add(5 * time.Second))
			if err := terminal.send(terminalMessage{Type: "input", Data: "printf 'IDENTITY_%s\\n' \"$(id -u)\"; pwd; exit\r"}); err != nil {
				t.Fatal(err)
			}
			output, _ := io.ReadAll(terminal.file)
			if !strings.Contains(string(output), "IDENTITY_"+identity.Uid+"\r\n") || !strings.Contains(string(output), identity.HomeDir+"\r\n") {
				t.Fatalf("unexpected identity or working directory: %q", output)
			}
		})
	}
}

func TestLocalTerminalRejectsUnlistedUser(t *testing.T) {
	for _, username := range []string{"root; id", "", "nonexistent-host-hive-user"} {
		if session, err := startLocalTerminal(username, 80, 24); err == nil {
			session.stop()
			_ = session.command.Wait()
			t.Fatalf("accepted user %q", username)
		}
	}
}

func TestLocalTerminalLifecycle(t *testing.T) {
	s := newTestServer(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).SaveNode(t.Context(), types.Node{ID: localNodeID, Name: "local", Hostname: "local", ConnectionType: "local", Status: "online"}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateSession(t.Context(), "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	requestUsers := func(cookie string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/nodes/local/terminal/users", nil)
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: cookie})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		return response
	}
	if response := requestUsers(""); response.Code != 401 {
		t.Fatalf("unauthenticated status=%d", response.Code)
	}
	response := requestUsers("session")
	if response.Code != 200 {
		t.Fatalf("users status=%d body=%s", response.Code, response.Body)
	}
	var result terminalUsersResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if len(result.Users) == 0 {
		t.Skip("test process has no interactive system account")
	}
	server := httptest.NewServer(router)
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/nodes/local/terminal/ws"
	headers := http.Header{"Origin": {server.URL}, "Cookie": {auth.CookieName + "=session"}}
	dial := func() *websocket.Conn {
		t.Helper()
		conn, _, err := websocket.DefaultDialer.Dial(endpoint, headers)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	read := func(conn *websocket.Conn) terminalMessage {
		t.Helper()
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		var message terminalMessage
		if err := conn.ReadJSON(&message); err != nil {
			t.Fatal(err)
		}
		return message
	}
	invalid := dial()
	_ = invalid.WriteJSON(terminalMessage{Type: "open", UserID: "root; id"})
	if message := read(invalid); message.Type != "error" || message.Reason != "invalid user" {
		t.Fatalf("invalid user response=%+v", message)
	}
	conn := dial()
	_ = conn.WriteJSON(terminalMessage{Type: "open", UserID: result.Users[0].ID, Columns: 80, Rows: 24})
	opened := read(conn)
	if opened.Type != "opened" || opened.SessionID == "" {
		t.Fatalf("open=%+v", opened)
	}
	_ = conn.WriteJSON(terminalMessage{Type: "resize", Columns: 101, Rows: 37})
	// Build the marker in the shell so terminal input echo cannot satisfy the check.
	_ = conn.WriteJSON(terminalMessage{Type: "input", Data: "printf 'LOCAL_%s_OK\\n' PTY; id -u; stty size\r"})
	output := ""
	for !strings.Contains(output, "LOCAL_PTY_OK\r\n") || !strings.Contains(output, "37 101\r\n") {
		message := read(conn)
		if message.Type != "output" {
			t.Fatalf("unexpected message=%+v", message)
		}
		data, err := base64.StdEncoding.DecodeString(message.Data)
		if err != nil {
			t.Fatal(err)
		}
		output += string(data)
	}
	if os.Geteuid() != 0 && !strings.Contains(output, fmt.Sprintf("\r\n%d\r\n", os.Geteuid())) {
		t.Fatalf("unexpected execution identity: %q", output)
	}
	s.terminal.Lock()
	process := s.terminal.nodes[localNodeID].sessions[opened.SessionID].local.command.Process
	s.terminal.Unlock()
	_ = conn.WriteJSON(terminalMessage{Type: "close"})
	for message := read(conn); message.Type != "exit"; message = read(conn) {
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		records, err := s.store.(*storage.Store).ListTerminalSessions(t.Context(), localNodeID, 200)
		if err != nil {
			t.Fatal(err)
		}
		if len(records) == 1 && records[0].Status != "running" {
			record := records[0]
			if record.TerminationReason != "user_closed" || record.InputBytes == 0 || record.OutputBytes == 0 || record.Columns != 101 || record.Rows != 37 {
				t.Fatalf("metadata=%+v", record)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("terminal metadata not finalized")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for process.Signal(syscall.Signal(0)) == nil {
		if time.Now().After(deadline) {
			t.Fatal("local shell was not cleaned up")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, reason := range []string{"browser_disconnected", "idle_timeout", "pty_exit"} {
		t.Run(reason, func(t *testing.T) {
			other := dial()
			_ = other.WriteJSON(terminalMessage{Type: "open", UserID: result.Users[0].ID})
			opened := read(other)
			if opened.Type != "opened" {
				t.Fatalf("open=%+v", opened)
			}
			switch reason {
			case "browser_disconnected":
				_ = other.Close()
			case "idle_timeout":
				s.terminal.Lock()
				s.terminal.nodes[localNodeID].sessions[opened.SessionID].lastInput = time.Now().Add(-terminalIdleTimeout)
				s.terminal.Unlock()
			case "pty_exit":
				_ = other.WriteJSON(terminalMessage{Type: "input", Data: "exit\r"})
			}
			deadline := time.Now().Add(5 * time.Second)
			for {
				records, err := s.store.(*storage.Store).ListTerminalSessions(t.Context(), localNodeID, 200)
				if err != nil {
					t.Fatal(err)
				}
				for _, record := range records {
					if record.ID == opened.SessionID && record.Status != "running" {
						if record.TerminationReason != reason {
							t.Fatalf("reason=%s, want %s", record.TerminationReason, reason)
						}
						return
					}
				}
				if time.Now().After(deadline) {
					t.Fatal("session not finalized")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
