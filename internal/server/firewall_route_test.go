package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestFirewallRoutesRequireSession 确认防火墙控制台路由挂在会话认证组下：
// 未登录时返回 401 JSON，不会进入防火墙处理器（也就不会触达 firewall-cmd）。
func TestFirewallRoutesRequireSession(t *testing.T) {
	router, err := newRouter(newTestServer(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, "/api/nodes/local/firewall", nil))
		if response.Code != http.StatusUnauthorized {
			t.Errorf("%s /api/nodes/local/firewall without session = %d, want 401", method, response.Code)
		}
	}
}

// TestFirewallPageRouteIsRegistered 确认防火墙设置页路由已登记（页面由前端
// Svelte 应用渲染，服务端只提供 shell）。
func TestFirewallPageRouteIsRegistered(t *testing.T) {
	router := newTestRouter(t)
	for _, route := range router.Routes() {
		if route.Method == http.MethodGet && route.Path == "/nodes/:id/firewall" {
			return
		}
	}
	t.Error("GET /nodes/:id/firewall is not registered")
}
