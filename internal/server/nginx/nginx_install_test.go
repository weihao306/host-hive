package nginx

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/pkg/types"
)

func TestInstallNginx(t *testing.T) {
	s := newTestServer(t)
	installCalls := 0
	s.collect = func() (types.Node, error) {
		node := localTestNode()
		node.Nginx.InstallMethods = []string{types.NginxInstallMethodPackageManager}
		node.Nginx.Installed = installCalls > 0
		if node.Nginx.Installed {
			node.Nginx.Version = "1.26.2"
		}
		return node, nil
	}
	s.Install = func(_ context.Context, method string) error {
		if method != types.NginxInstallMethodPackageManager {
			t.Errorf("install method = %q, want package_manager", method)
		}
		installCalls++
		return nil
	}
	router := gin.New()
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	api := router.Group("/api", s.auth.RequireAPI())
	registerAPIRoutes(api, s)
	apiCookie := &http.Cookie{Name: auth.CookieName, Value: "test-session"}

	t.Run("remote node is rejected", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/remote-01/nginx/install", `{"method":"package_manager","confirmed":true}`, "127.0.0.1:12345", apiCookie)
		if response.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d", response.Code, http.StatusNotFound)
		}
	})

	t.Run("non-loopback request is rejected", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/install", `{"method":"package_manager","confirmed":true}`, "192.0.2.10:12345", apiCookie)
		if response.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusForbidden, response.Body)
		}
		if installCalls != 0 {
			t.Fatalf("install calls = %d, want 0", installCalls)
		}
	})

	t.Run("confirmation is required", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/install", `{"method":"package_manager"}`, "127.0.0.1:12345", apiCookie)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusBadRequest, response.Body)
		}
		if installCalls != 0 {
			t.Fatalf("install calls = %d, want 0", installCalls)
		}
	})

	t.Run("unsupported methods are rejected", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/install", `{"method":"docker","confirmed":true}`, "127.0.0.1:12345", apiCookie)
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d", response.Code, http.StatusUnprocessableEntity)
		}
		if installCalls != 0 {
			t.Fatalf("install calls = %d, want 0", installCalls)
		}
	})

	t.Run("unsupported systems are rejected", func(t *testing.T) {
		unsupportedServer := newTestServer(t)
		unsupportedServer.collect = func() (types.Node, error) { return localTestNode(), nil }
		unsupportedServer.Install = func(context.Context, string) error {
			t.Fatal("installer should not run on an unsupported system")
			return nil
		}
		unsupportedRouter := gin.New()
		if err := unsupportedServer.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		unsupportedRouter.Group("/api", unsupportedServer.auth.RequireAPI())
		registerAPIRoutes(unsupportedRouter.Group("/api"), unsupportedServer)
		response := postJSON(unsupportedRouter, "/api/nodes/local/nginx/install", `{"method":"package_manager","confirmed":true}`)
		if response.Code != http.StatusUnprocessableEntity {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusUnprocessableEntity, response.Body)
		}
	})

	t.Run("installs and returns refreshed state", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/install", `{"method":"package_manager","confirmed":true}`, "127.0.0.1:12345", apiCookie)
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
		}
		var body struct {
			Message string      `json:"message"`
			Nginx   types.Nginx `json:"nginx"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		if !body.Nginx.Installed || body.Nginx.Version != "1.26.2" || !strings.Contains(body.Message, "未主动启用或启动") {
			t.Fatalf("response = %#v, want installed state and service note", body)
		}
		if installCalls != 1 {
			t.Fatalf("install calls = %d, want 1", installCalls)
		}
	})

	t.Run("does not reinstall installed Nginx", func(t *testing.T) {
		response := postJSONAuthenticated(router, "/api/nodes/local/nginx/install", `{"method":"package_manager","confirmed":true}`, "127.0.0.1:12345", apiCookie)
		if response.Code != http.StatusConflict {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusConflict, response.Body)
		}
		if installCalls != 1 {
			t.Fatalf("install calls = %d, want 1", installCalls)
		}
	})

	t.Run("reports installer error", func(t *testing.T) {
		failedServer := newTestServer(t)
		failedServer.collect = func() (types.Node, error) {
			node := localTestNode()
			node.Nginx.InstallMethods = []string{types.NginxInstallMethodPackageManager}
			return node, nil
		}
		failedServer.Install = func(context.Context, string) error { return errors.New("package manager failed") }
		failedRouter := gin.New()
		if err := failedServer.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		registerAPIRoutes(failedRouter.Group("/api"), failedServer)
		response := postJSON(failedRouter, "/api/nodes/local/nginx/install", `{"method":"package_manager","confirmed":true}`)
		if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "package manager failed") {
			t.Fatalf("response = %d %s, want installer error", response.Code, response.Body)
		}
	})
}

func postJSONAuthenticated(handler http.Handler, path, body, remote string, cookie *http.Cookie) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = remote
	request.AddCookie(cookie)
	handler.ServeHTTP(response, request)
	return response
}

func postJSON(handler http.Handler, path, body string) *httptest.ResponseRecorder {
	return postJSONFrom(handler, path, body, "127.0.0.1:12345")
}

func postJSONFrom(handler http.Handler, path, body, remoteAddr string) *httptest.ResponseRecorder {
	response := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.RemoteAddr = remoteAddr
	handler.ServeHTTP(response, request)
	return response
}
