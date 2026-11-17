package terminal

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func TestTerminalPolicy(t *testing.T) {
	s := newTestServer(t)
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateSession(t.Context(), "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		path, origin, cookie string
		status               int
	}{
		{"/api/agent/terminal", "", "", 403},
		{"/api/nodes/local/terminal/ws", "", "", 401},
		{"/api/nodes/local/terminal/ws", "http://evil.example", "session", 403},
	} {
		req := httptest.NewRequest("GET", test.path, nil)
		req.Header.Set("Origin", test.origin)
		if test.cookie != "" {
			req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: test.cookie})
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != test.status {
			t.Fatalf("%s status=%d body=%s", test.path, response.Code, response.Body)
		}
	}
}

func TestListTerminalSessionsMetadata(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "audit-node", Name: "audit-node", Hostname: "audit-node", ConnectionType: "agent", Status: "online"}
	if err := s.store.(*storage.Store).SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateTerminalSession(t.Context(), storage.TerminalSession{
		ID: "audit-session", NodeID: node.ID, Owner: "admin", UserID: "apps", Status: "running", StartedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateSession(t.Context(), "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/nodes/"+node.ID+"/terminal/sessions", nil)
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "session"})
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"user_id":"apps"`) || strings.Contains(response.Body.String(), `"log"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
}

func TestTerminalForwardLimitsAndCleanup(t *testing.T) {
	s := newTestServer(t)
	s.allowInsecure = func() bool { return true }
	if err := s.store.(*storage.Store).CreateEnrollment(t.Context(), "token", "single", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	node, credential, err := s.store.(*storage.Store).EnrollAgent(t.Context(), "token", types.Node{Name: "terminal", Hostname: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.(*storage.Store).CreateSession(t.Context(), "session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(router)
	defer server.Close()
	base := "ws" + strings.TrimPrefix(server.URL, "http")
	agent, _, err := websocket.DefaultDialer.Dial(base+"/api/agent/terminal", http.Header{"Authorization": {"Bearer " + credential}})
	if err != nil {
		t.Fatal(err)
	}
	defer agent.Close()
	if err := agent.WriteJSON(terminalMessage{Type: "hello", Users: []terminalUser{{ID: "root", Name: "root"}, {ID: "apps", Name: "apps"}, {ID: "bad user", Name: "bad user"}}}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		s.terminal.Lock()
		connection := s.terminal.nodes[node]
		ready := connection != nil && len(connection.users) == 2
		s.terminal.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("hello timeout")
		}
		time.Sleep(time.Millisecond)
	}
	s.terminal.Lock()
	if got := s.terminal.nodes[node].users; len(got) != 2 || got[1].ID != "apps" {
		s.terminal.Unlock()
		t.Fatalf("advertised users=%+v", got)
	}
	s.terminal.Unlock()
	headers := http.Header{"Origin": {server.URL}, "Cookie": {auth.CookieName + "=session"}}
	dial := func() *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial(base+"/api/nodes/"+node+"/terminal/ws", headers)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		return c
	}
	browser := dial()
	additional := make([]*websocket.Conn, 0, terminalMaxSessions-1)
	read := func(c *websocket.Conn) terminalMessage {
		t.Helper()
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		var m terminalMessage
		if err := c.ReadJSON(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	_ = browser.WriteJSON(terminalMessage{Type: "open", UserID: "root", Columns: 80, Rows: 24})
	opened := read(agent)
	if opened.Type != "open" || opened.SessionID == "" {
		t.Fatalf("open=%+v", opened)
	}
	if m := read(browser); m.Type != "opened" {
		t.Fatalf("opened=%+v", m)
	}
	for i := 1; i < terminalMaxSessions; i++ {
		other := dial()
		additional = append(additional, other)
		_ = other.WriteJSON(terminalMessage{Type: "open", UserID: "root"})
		if openedOther := read(agent); openedOther.Type != "open" || openedOther.SessionID == "" {
			t.Fatalf("open session %d=%+v", i+1, openedOther)
		}
		if m := read(other); m.Type != "opened" {
			t.Fatalf("opened session %d=%+v", i+1, m)
		}
	}
	other := dial()
	_ = other.WriteJSON(terminalMessage{Type: "open", UserID: "root"})
	if m := read(other); m.Type != "error" || (m.Reason != "node session limit reached" && m.Reason != "administrator session limit reached") {
		t.Fatalf("limit=%+v", m)
	}
	for _, c := range additional {
		_ = c.Close()
	}
	for range additional {
		if m := read(agent); m.Type != "close" {
			t.Fatalf("closed extra session=%+v", m)
		}
	}
	_ = browser.WriteJSON(terminalMessage{Type: "input", Data: "hello\r"})
	if m := read(agent); m.Data != "hello\r" {
		t.Fatalf("input=%+v", m)
	}
	_ = agent.WriteJSON(terminalMessage{Type: "output", SessionID: opened.SessionID, Data: "aGVsbG8="})
	if m := read(browser); m.Data != "aGVsbG8=" {
		t.Fatalf("output=%+v", m)
	}
	_ = browser.Close()
	if m := read(agent); m.Type != "close" {
		t.Fatalf("cleanup=%+v", m)
	}
	for _, reason := range []string{"maximum_duration", "idle_timeout"} {
		browser = dial()
		_ = browser.WriteJSON(terminalMessage{Type: "open", UserID: "root"})
		opened = read(agent)
		if m := read(browser); m.Type != "opened" {
			t.Fatalf("reopen=%+v", m)
		}
		s.terminal.Lock()
		session := s.terminal.nodes[node].sessions[opened.SessionID]
		if reason == "maximum_duration" {
			session.metadata.StartedAt = time.Now().Add(-terminalMaxDuration)
		} else {
			session.lastInput = time.Now().Add(-terminalIdleTimeout)
		}
		s.terminal.Unlock()
		if m := read(agent); m.Type != "close" || m.Reason != reason {
			t.Fatalf("timeout close=%+v", m)
		}
		if m := read(browser); m.Type != "exit" || m.Reason != reason {
			t.Fatalf("timeout exit=%+v", m)
		}
	}
	browser = dial()
	_ = browser.WriteJSON(terminalMessage{Type: "open", UserID: "root"})
	_ = read(agent)
	_ = read(browser)
	s.CloseNode(node, "node_disabled")
	if m := read(browser); m.Type != "exit" || m.Reason != "node_disabled" {
		t.Fatalf("disable reason=%+v", m)
	}
}
