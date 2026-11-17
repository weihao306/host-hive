package nginx

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"host-hive/internal/server/auth"
	"host-hive/pkg/types"
)

func TestQueueAgentNginxStartRequiresInstalledNginx(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "agent-nginx", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{Installed: true}}
	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	response := postJSONAuthenticated(router, "/api/nodes/agent-nginx/nginx/start", `{"confirmed":true}`, "127.0.0.1:12345", &http.Cookie{Name: auth.CookieName, Value: "test-session"})
	if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"nginx.start"`) {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	latest, err := s.store.LatestAgentTask(t.Context(), node.ID)
	if err != nil || latest.Type != "nginx.start" || latest.Method != "" {
		t.Fatalf("task=%#v err=%v", latest, err)
	}
}
