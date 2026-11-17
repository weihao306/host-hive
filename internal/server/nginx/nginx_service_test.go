package nginx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/pkg/types"
)

// newNginxServiceTestServer 返回本机已安装 Nginx、支持包管理器的测试服务器，
// serviceNginx 记录收到的操作类型。
func newNginxServiceTestServer(t *testing.T) (*testServer, *gin.Engine, *http.Cookie, *[]string) {
	t.Helper()
	s := newTestServer(t)
	calls := &[]string{}
	s.collect = func() (types.Node, error) {
		node := localTestNode()
		node.Nginx.Installed = true
		node.Nginx.Running = true
		node.Nginx.Enabled = true
		node.Nginx.Version = "1.26.2"
		node.Nginx.InstallMethods = []string{types.NginxInstallMethodPackageManager}
		return node, nil
	}
	s.Service = func(_ context.Context, operation string) error {
		*calls = append(*calls, operation)
		return nil
	}
	router := gin.New()
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	registerAPIRoutes(router.Group("/api", s.auth.RequireAPI()), s)
	return s, router, &http.Cookie{Name: auth.CookieName, Value: "test-session"}, calls
}

func TestLocalNginxServiceOperations(t *testing.T) {
	s, router, cookie, calls := newNginxServiceTestServer(t)

	t.Run("non-loopback request is rejected", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/stop", `{"confirmed":true}`, "192.0.2.10:12345", cookie)
		if response.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusForbidden, response.Body)
		}
	})

	t.Run("confirmation is required", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/stop", `{}`, "127.0.0.1:12345", cookie)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusBadRequest, response.Body)
		}
	})

	t.Run("stop restart reload uninstall run locally", func(t *testing.T) {
		want := map[string]string{
			"stop":      "Nginx 已停止",
			"restart":   "Nginx 已重启",
			"reload":    "Nginx 配置已重载",
			"uninstall": "Nginx 已卸载",
		}
		for _, op := range []string{"stop", "restart", "reload", "uninstall"} {
			response := postJSONAuthenticated(router, "/api/nodes/local/nginx/"+op, `{"confirmed":true}`, "127.0.0.1:12345", cookie)
			if response.Code != http.StatusOK {
				t.Fatalf("%s status = %d, want %d; body: %s", op, response.Code, http.StatusOK, response.Body)
			}
			var body struct {
				Message string      `json:"message"`
				Nginx   types.Nginx `json:"nginx"`
			}
			if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode %s response: %v", op, err)
			}
			if body.Message != want[op] || !body.Nginx.Installed {
				t.Fatalf("%s response = %#v", op, body)
			}
		}
		wantCalls := []string{"nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall"}
		if strings.Join(*calls, ",") != strings.Join(wantCalls, ",") {
			t.Fatalf("service calls = %v, want %v", *calls, wantCalls)
		}
	})

	t.Run("service error is reported", func(t *testing.T) {
		s.Service = func(context.Context, string) error { return errors.New("systemctl failed") }
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/reload", `{"confirmed":true}`, "127.0.0.1:12345", cookie)
		if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "重载 Nginx 失败") {
			t.Fatalf("response = %d %s, want service error", response.Code, response.Body)
		}
	})

	t.Run("missing nginx is rejected", func(t *testing.T) {
		s.collect = func() (types.Node, error) { return localTestNode(), nil }
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/reload", `{"confirmed":true}`, "127.0.0.1:12345", cookie)
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusUnprocessableEntity, response.Body)
		}
	})

	t.Run("uninstall requires package manager support", func(t *testing.T) {
		s.collect = func() (types.Node, error) {
			node := localTestNode()
			node.Nginx.Installed = true
			node.Nginx.InstallMethods = []string{}
			return node, nil
		}
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/uninstall", `{"confirmed":true}`, "127.0.0.1:12345", cookie)
		if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "包管理器卸载") {
			t.Fatalf("response = %d %s, want unsupported uninstall", response.Code, response.Body)
		}
	})
}

func TestQueueAgentNginxServiceOperations(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "agent-nginx", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{Installed: true, InstallMethods: []string{types.NginxInstallMethodPackageManager}}}
	seedNode(t, s, node)
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	cookie := &http.Cookie{Name: auth.CookieName, Value: "test-session"}

	for _, op := range []struct {
		path     string
		taskType string
	}{
		{"stop", "nginx.stop"},
		{"restart", "nginx.restart"},
		{"reload", "nginx.reload"},
		{"uninstall", "nginx.uninstall"},
	} {
		response := postJSONAuthenticated(router, "/api/nodes/agent-nginx/nginx/"+op.path, `{"confirmed":true}`, "127.0.0.1:12345", cookie)
		if response.Code != http.StatusAccepted || !strings.Contains(response.Body.String(), `"`+op.taskType+`"`) {
			t.Fatalf("%s status=%d body=%s", op.path, response.Code, response.Body)
		}
		// 完成已排队任务，避免与下一个操作冲突。
		tasks, err := s.store.ListAgentTasks(t.Context(), node.ID)
		if err != nil || len(tasks) == 0 {
			t.Fatalf("list tasks: %v", err)
		}
		if tasks[0].Type != op.taskType || tasks[0].Status != "queued" {
			t.Fatalf("latest task = %#v", tasks[0])
		}
		// 走正常的 Agent 认领与上报流程结束任务，避免与下一个操作冲突。
		claimed, err := s.store.ClaimAgentTask(t.Context(), node.ID)
		if err != nil || claimed == nil {
			t.Fatalf("claim task: %v", err)
		}
		if err := s.store.UpdateAgentTask(t.Context(), node.ID, claimed.ID, "succeeded", ""); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("uninstalled agent is rejected", func(t *testing.T) {
		missing := types.Node{ID: "agent-no-nginx", Name: "edge2", Hostname: "edge2", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{}}
		seedNode(t, s, missing)
		response := postJSONAuthenticated(router, "/api/nodes/agent-no-nginx/nginx/stop", `{"confirmed":true}`, "127.0.0.1:12345", cookie)
		if response.Code != http.StatusConflict {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusConflict, response.Body)
		}
	})
}
