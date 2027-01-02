package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"

	"host-hive/docs"
)

// uiOnlyRoutes 是只提供页面和静态资源、不属于 HTTP API 的路由，因此不写入 OpenAPI 规范。
// 新增这类路由时必须同步登记在这里，否则 TestAPIDocCoversRoutes 会失败，
// 从而强制在「补写文档」和「明确排除」之间做出选择，避免注解与路由悄悄漂移。
var uiOnlyRoutes = map[string]bool{
	"GET /":                   true,
	"GET /login":              true,
	"GET /settings":           true,
	"GET /nodes":              true,
	"GET /nodes/:id":          true,
	"GET /nodes/:id/websites": true,
	"GET /nodes/:id/websites/:websiteID/edit": true,
	"GET /nodes/:id/tasks":                    true,
	"GET /nodes/:id/files":                    true,
	"GET /nodes/:id/terminal":                 true,
	"GET /nodes/:id/monitoring":               true,
	"GET /nodes/:id/alert-emails":             true,
	"GET /nodes/:id/firewall":                 true,
	"GET /nodes/:id/ssh":                      true,
	"GET /nodes/:id/ssl":                      true,
	"GET /nodes/:id/ssl/:certID":              true,
	"GET /assets/*filepath":                   true,
	"GET /favicon.ico":                        true,
	"GET /swagger/*any":                       true,
}

// httpMethods 是 OpenAPI 路径项中表示操作方法的可识别字段；
// 其余字段（例如路径级 parameters）不是操作，解析时跳过。
var httpMethods = map[string]bool{
	http.MethodGet: true, http.MethodPost: true, http.MethodPut: true,
	http.MethodDelete: true, http.MethodPatch: true, http.MethodHead: true,
	http.MethodOptions: true,
}

type swaggerOperation struct {
	Tags        []string                   `json:"tags"`
	Summary     string                     `json:"summary"`
	Description string                     `json:"description"`
	Responses   map[string]json.RawMessage `json:"responses"`
}

var ginPathParam = regexp.MustCompile(`:([A-Za-z0-9_]+)`)

// decodeSwaggerSpec 解析 swag 生成并注册到运行时的 OpenAPI 规范。
func decodeSwaggerSpec(t *testing.T) map[string]map[string]swaggerOperation {
	t.Helper()

	raw := docs.SwaggerInfo.ReadDoc()
	if strings.TrimSpace(raw) == "" {
		t.Fatal("generated swagger spec is empty")
	}
	var spec struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal([]byte(raw), &spec); err != nil {
		t.Fatalf("decode swagger spec: %v", err)
	}
	paths := make(map[string]map[string]swaggerOperation, len(spec.Paths))
	for path, item := range spec.Paths {
		operations := make(map[string]swaggerOperation, len(item))
		for method, body := range item {
			if !httpMethods[strings.ToUpper(method)] {
				continue
			}
			var operation swaggerOperation
			if err := json.Unmarshal(body, &operation); err != nil {
				t.Fatalf("decode operation %s %s: %v", strings.ToUpper(method), path, err)
			}
			operations[strings.ToUpper(method)] = operation
		}
		paths[path] = operations
	}
	return paths
}

// TestAPIDocCoversRoutes 双向校验路由与文档：每个 HTTP API 路由都必须出现在规范中，
// 规范中的每个操作也都必须是当前真实注册的路由，防止注解残留已删除的接口。
func TestAPIDocCoversRoutes(t *testing.T) {
	router := newTestRouter(t)
	spec := decodeSwaggerSpec(t)

	registered := make(map[string]bool)
	var missingDoc []string
	for _, route := range router.Routes() {
		key := route.Method + " " + route.Path
		openAPIPath := ginPathParam.ReplaceAllString(route.Path, "{$1}")
		registered[route.Method+" "+openAPIPath] = true
		if uiOnlyRoutes[key] {
			continue
		}
		if operations, ok := spec[openAPIPath]; !ok {
			missingDoc = append(missingDoc, key)
			continue
		} else if _, ok := operations[route.Method]; !ok {
			missingDoc = append(missingDoc, key)
		}
	}
	if len(registered) == 0 {
		t.Fatal("router registered no routes")
	}

	var stale []string
	for path, operations := range spec {
		for method := range operations {
			if !registered[method+" "+path] {
				stale = append(stale, method+" "+path)
			}
		}
	}

	sort.Strings(missingDoc)
	sort.Strings(stale)
	if len(missingDoc) > 0 {
		t.Errorf("routes without API documentation (add swag annotations and run make swagger, or list them in uiOnlyRoutes): %s", strings.Join(missingDoc, ", "))
	}
	if len(stale) > 0 {
		t.Errorf("documented operations that are no longer registered: %s", strings.Join(stale, ", "))
	}
}

// TestAPIDocOperationsDescribed 要求每个操作都有摘要、分组和至少一个成功响应，
// 避免注解只写了 @Router 就通过覆盖检查，产出空壳文档。
func TestAPIDocOperationsDescribed(t *testing.T) {
	spec := decodeSwaggerSpec(t)
	if len(spec) == 0 {
		t.Fatal("swagger spec contains no paths")
	}
	for path, operations := range spec {
		for method, operation := range operations {
			if strings.TrimSpace(operation.Summary) == "" {
				t.Errorf("%s %s has no summary", method, path)
			}
			if len(operation.Tags) == 0 {
				t.Errorf("%s %s has no tags", method, path)
			}
			found := false
			for code := range operation.Responses {
				if code == "default" || strings.HasPrefix(code, "2") || code == "101" {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s %s documents no success response", method, path)
			}
		}
	}
}

// TestSwaggerDocsRequireSession 校验文档页与规范数据都要求管理员会话：
// 文档完整枚举了控制台接口，未登录时不应可读；HTML 入口跳转登录页，
// 其余资源返回 401 JSON，避免 XHR 跟随重定向拿到 HTML 而报出难以理解的解析错误。
func TestSwaggerDocsRequireSession(t *testing.T) {
	router := newTestRouter(t)

	// 不带斜杠的 /swagger 由 gin 的 RedirectTrailingSlash 先补斜杠，再进入认证中间件。
	redirect := httptest.NewRecorder()
	router.ServeHTTP(redirect, httptest.NewRequest(http.MethodGet, "/swagger", nil))
	if redirect.Code != http.StatusMovedPermanently || redirect.Header().Get("Location") != "/swagger/" {
		t.Errorf("GET /swagger without session = %d %q, want %d /swagger/",
			redirect.Code, redirect.Header().Get("Location"), http.StatusMovedPermanently)
	}

	for _, path := range []string{"/swagger/", "/swagger/index.html"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusSeeOther {
			t.Errorf("GET %s without session = %d, want %d", path, response.Code, http.StatusSeeOther)
		}
		if location := response.Header().Get("Location"); location != "/login" {
			t.Errorf("GET %s without session redirects to %q, want /login", path, location)
		}
	}

	for _, path := range []string{"/swagger/doc.json", "/swagger/swagger-ui.css"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusUnauthorized {
			t.Errorf("GET %s without session = %d, want %d", path, response.Code, http.StatusUnauthorized)
		}
		var body struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &body); err != nil || body.Error == "" {
			t.Errorf("GET %s without session returned non-JSON error body: %s", path, response.Body.String())
		}
	}
}

// TestSwaggerDocsServedWithSession 校验登录后文档页和规范数据可访问，
// 且规范内容与生成的 swagger.json 一致。
func TestSwaggerDocsServedWithSession(t *testing.T) {
	router := newTestRouter(t)

	page := serveGet(t, router, "/swagger/index.html")
	if page.Code != http.StatusOK {
		t.Fatalf("GET /swagger/index.html with session = %d, want %d; body: %s", page.Code, http.StatusOK, page.Body.String())
	}
	if contentType := page.Header().Get("Content-Type"); !strings.Contains(contentType, "text/html") {
		t.Errorf("GET /swagger/index.html content type = %q, want text/html", contentType)
	}

	spec := serveGet(t, router, "/swagger/doc.json")
	if spec.Code != http.StatusOK {
		t.Fatalf("GET /swagger/doc.json with session = %d, want %d; body: %s", spec.Code, http.StatusOK, spec.Body.String())
	}
	var served struct {
		Swagger string                    `json:"swagger"`
		Info    map[string]any            `json:"info"`
		Paths   map[string]map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(spec.Body.Bytes(), &served); err != nil {
		t.Fatalf("decode served spec: %v", err)
	}
	if served.Swagger != "2.0" {
		t.Errorf("served spec version = %q, want 2.0", served.Swagger)
	}
	if title, _ := served.Info["title"].(string); title == "" {
		t.Error("served spec has no title")
	}
	generated := decodeSwaggerSpec(t)
	if len(served.Paths) != len(generated) {
		t.Errorf("served spec has %d paths, generated spec has %d", len(served.Paths), len(generated))
	}
	if _, ok := served.Paths["/healthz"]; !ok {
		t.Error("served spec is missing /healthz")
	}
}
