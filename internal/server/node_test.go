package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

func localTestNode() types.Node {
	return types.Node{
		ID:             "local",
		Name:           "local-test",
		Hostname:       "local-test",
		ConnectionType: "local",
		Status:         "online",
		OS:             "Linux",
		Arch:           "amd64",
		Capabilities:   []string{"metrics"},
		Nginx:          types.Nginx{InstallMethods: []string{}},
		Metrics: types.Metrics{
			CPUCount:      4,
			CPUModel:      "Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz",
			CPUMHz:        3000,
			LoadAverage:   []float64{0.1, 0.2, 0.3},
			UptimeSeconds: 120,
			MemoryTotal:   1024,
			MemoryUsed:    512,
			DiskTotal:     2048,
			DiskUsed:      1024,
		},
	}
}

func seedNode(t *testing.T, s *Server, node types.Node) {
	t.Helper()

	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatalf("seed node: %v", err)
	}
}

func TestMetricsReturnsNodeArray(t *testing.T) {
	s := newTestServer(t)
	router := gin.New()
	router.GET("/api/node/metrics", s.Metrics)

	response := serveGet(t, router, "/api/node/metrics")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
	}
	var nodes []types.Node
	if err := json.Unmarshal(response.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("response is not a JSON node array: %v; body: %s", err, response.Body)
	}
	if len(nodes) == 0 {
		t.Fatal("response contains no nodes")
	}
	if nodes[0].ID != "local" {
		t.Errorf("node id = %q, want %q", nodes[0].ID, "local")
	}
	if nodes[0].Metrics.CPUCount <= 0 {
		t.Errorf("cpu_count = %d, want a positive value", nodes[0].Metrics.CPUCount)
	}

	// The metrics endpoint should persist the sample, not just render it.
	stored, err := s.store.GetNode(t.Context(), "local")
	if err != nil {
		t.Fatalf("read persisted local node: %v", err)
	}
	if stored.Metrics.CPUCount != nodes[0].Metrics.CPUCount {
		t.Errorf("persisted cpu_count = %d, want %d", stored.Metrics.CPUCount, nodes[0].Metrics.CPUCount)
	}
	if stored.Metrics.CPUModel != nodes[0].Metrics.CPUModel {
		t.Errorf("persisted cpu_model = %q, want %q", stored.Metrics.CPUModel, nodes[0].Metrics.CPUModel)
	}
	if stored.Metrics.CPUMHz != nodes[0].Metrics.CPUMHz {
		t.Errorf("persisted cpu_mhz = %v, want %v", stored.Metrics.CPUMHz, nodes[0].Metrics.CPUMHz)
	}
}

func TestListNodesReturnsPersistedNodes(t *testing.T) {
	s := newTestServer(t)
	want := localTestNode()
	seedNode(t, s, want)

	router := gin.New()
	router.GET("/api/nodes", s.ListNodes)

	response := serveGet(t, router, "/api/nodes")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
	}
	var nodes []types.Node
	if err := json.Unmarshal(response.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("decode nodes: %v", err)
	}
	if !reflect.DeepEqual(nodes, []types.Node{want}) {
		t.Fatalf("nodes = %#v, want %#v", nodes, []types.Node{want})
	}
}

func TestGetNode(t *testing.T) {
	s := newTestServer(t)
	want := localTestNode()
	seedNode(t, s, want)

	router := gin.New()
	router.GET("/api/nodes/:id", s.GetNode)

	t.Run("returns persisted node", func(t *testing.T) {
		response := serveGet(t, router, "/api/nodes/local")
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
		}
		var node types.Node
		if err := json.Unmarshal(response.Body.Bytes(), &node); err != nil {
			t.Fatalf("decode node: %v", err)
		}
		if !reflect.DeepEqual(node, want) {
			t.Fatalf("node = %#v, want %#v", node, want)
		}
	})

	t.Run("returns not found for unknown node", func(t *testing.T) {
		response := serveGet(t, router, "/api/nodes/remote-01")
		if response.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusNotFound, response.Body)
		}
	})
}

func TestInstallNginx(t *testing.T) {
	s := newTestServer(t)
	installCalls := 0
	s.localNode = func() (types.Node, error) {
		node := localTestNode()
		node.Nginx.InstallMethods = []string{types.NginxInstallMethodPackageManager}
		node.Nginx.Installed = installCalls > 0
		if node.Nginx.Installed {
			node.Nginx.Version = "1.26.2"
		}
		return node, nil
	}
	s.installNginx = func(_ context.Context, method string) error {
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
	api := router.Group("/api", s.requireAPIAuth())
	registerAPIRoutes(api, s)
	apiCookie := &http.Cookie{Name: authCookieName, Value: "test-session"}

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
		unsupportedServer.localNode = func() (types.Node, error) { return localTestNode(), nil }
		unsupportedServer.installNginx = func(context.Context, string) error {
			t.Fatal("installer should not run on an unsupported system")
			return nil
		}
		unsupportedRouter := gin.New()
		if err := unsupportedServer.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		unsupportedRouter.Group("/api", unsupportedServer.requireAPIAuth())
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
		failedServer.localNode = func() (types.Node, error) {
			node := localTestNode()
			node.Nginx.InstallMethods = []string{types.NginxInstallMethodPackageManager}
			return node, nil
		}
		failedServer.installNginx = func(context.Context, string) error { return errors.New("package manager failed") }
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
