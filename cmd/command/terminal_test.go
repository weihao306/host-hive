package command

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestAgentTerminalRejectsArbitraryUsers(t *testing.T) {
	done := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(done)
		upgrader := websocket.Upgrader{}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		runAgentTerminalConnection(context.Background(), conn, slog.Default())
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := conn.WriteJSON(terminalWireMessage{Type: "open", SessionID: "test", UserID: "root; id"}); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(time.Second))
	var message terminalWireMessage
	if err := conn.ReadJSON(&message); err != nil {
		t.Fatal(err)
	}
	if message.Type != "error" || message.SessionID != "test" {
		t.Fatalf("response=%+v", message)
	}
	_ = conn.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Agent connection did not exit")
	}
}

func TestAgentTerminalUsersIncludesInteractiveAccounts(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("account enumeration requires root")
	}
	users := agentTerminalUsers()
	for _, entry := range users {
		if entry.ID == "" || entry.ID != entry.Name {
			t.Fatalf("invalid advertised user: %+v", entry)
		}
	}
}
