package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/internal/system"
	"host-hive/pkg/types"
)

// savedAPR1Hash 是一个固定盐值的 $apr1$ 哈希，用于测试「沿用已保存密码」的分支。
const savedAPR1Hash = "$apr1$abcdefgh$0123456789012345678901"

// TestNormalizeWebsiteSettingsInput 验证「代理配置」提交值的清理：字符串去空白、
// 列表去空白去重、忽略响应头规范化为 Nginx 写法、明文密码就地哈希、
// 未重新输入密码的账号按用户名沿用已保存的哈希，密码文件路径一律丢弃。
func TestNormalizeWebsiteSettingsInput(t *testing.T) {
	settings, err := normalizeWebsiteSettings(nil, nil)
	if err != nil || settings != nil {
		t.Fatalf("nil input = %#v, %v", settings, err)
	}

	current := &types.WebsiteSettings{Auth: types.WebsiteAuthSettings{Enabled: true, Users: []types.WebsiteAuthUser{
		{Username: "ops", Hash: savedAPR1Hash},
		{Username: "gone", Hash: "$apr1$zzzzzzzz$9999999999999999999999"},
	}}}
	input := &types.WebsiteSettings{
		Cache: types.WebsiteCacheSettings{
			Enabled: true, Key: "  $scheme$request_uri  ", ZoneSize: " 20m ", MaxSize: "2g ",
			Inactive: "30m", Valid: " 1h ", Path: " /srv/cache/app ",
			IgnoreHeaders:    []string{" set-cookie ", "Set-Cookie", "CACHE-CONTROL", ""},
			StaticExtensions: []string{" CSS ", "css", "js", ""},
			StaticExpires:    "30d",
		},
		Gzip:   types.WebsiteGzipSettings{Enabled: true, Level: 6, MinLength: " 2k ", Types: []string{" TEXT/CSS ", "text/css", ""}},
		Access: types.WebsiteAccessSettings{Deny: []string{" 203.0.113.7 ", "203.0.113.7"}, Allow: []string{" 192.0.2.0/24 "}},
		Auth: types.WebsiteAuthSettings{
			Enabled: true, Realm: "  Ops  ", FilePath: "/etc/nginx/conf.d/evil.htpasswd",
			Users: []types.WebsiteAuthUser{
				{Username: " dev ", Password: "secret-1"},
				{Username: "ops"},
				{Username: "  ", Password: "ignored"},
			},
		},
		WebSocket: types.WebsiteWebSocketSettings{Enabled: true, ReadTimeout: 120, SendTimeout: 90},
	}
	got, err := normalizeWebsiteSettings(input, current)
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if got.Cache.Key != "$scheme$request_uri" || got.Cache.ZoneSize != "20m" || got.Cache.MaxSize != "2g" ||
		got.Cache.Valid != "1h" || got.Cache.Path != "/srv/cache/app" || got.Gzip.MinLength != "2k" || got.Auth.Realm != "Ops" {
		t.Fatalf("cache/gzip/auth strings = %#v", got)
	}
	if strings.Join(got.Cache.IgnoreHeaders, ",") != "Set-Cookie,Cache-Control" {
		t.Fatalf("ignore headers = %#v", got.Cache.IgnoreHeaders)
	}
	if strings.Join(got.Cache.StaticExtensions, ",") != "css,js" {
		t.Fatalf("static extensions = %#v", got.Cache.StaticExtensions)
	}
	if strings.Join(got.Gzip.Types, ",") != "text/css" {
		t.Fatalf("gzip types = %#v", got.Gzip.Types)
	}
	if strings.Join(got.Access.Deny, ",") != "203.0.113.7" || strings.Join(got.Access.Allow, ",") != "192.0.2.0/24" {
		t.Fatalf("access = %#v", got.Access)
	}
	// 密码文件路径由节点解析，调用方指定的值一律丢弃。
	if got.Auth.FilePath != "" {
		t.Fatalf("auth file path = %q", got.Auth.FilePath)
	}
	if len(got.Auth.Users) != 2 {
		t.Fatalf("auth users = %#v", got.Auth.Users)
	}
	dev, ops := got.Auth.Users[0], got.Auth.Users[1]
	if dev.Username != "dev" || dev.Password != "" || !strings.HasPrefix(dev.Hash, "$apr1$") || dev.Hash == savedAPR1Hash {
		t.Fatalf("dev user = %#v", dev)
	}
	// 未重新输入密码的账号沿用已保存的哈希。
	if ops.Username != "ops" || ops.Hash != savedAPR1Hash || ops.Password != "" {
		t.Fatalf("ops user = %#v", ops)
	}
	// 明文密码哈希后与原口令一致。
	if system.HashAPR1("secret-1", dev.Hash[len("$apr1$"):len("$apr1$")+8]) != dev.Hash {
		t.Fatalf("dev hash does not verify: %q", dev.Hash)
	}

	// 提交对象表示整体替换：current 中不再出现的账号被丢弃。
	if len(got.Auth.Users) != 2 || got.Auth.Users[0].Username != "dev" {
		t.Fatalf("users after replace = %#v", got.Auth.Users)
	}

	// 新建站点没有 current，既无明文密码又无哈希时留空，由校验环节报错。
	fresh, err := normalizeWebsiteSettings(&types.WebsiteSettings{Auth: types.WebsiteAuthSettings{
		Enabled: true, Users: []types.WebsiteAuthUser{{Username: "ops"}},
	}}, nil)
	if err != nil {
		t.Fatalf("normalize fresh: %v", err)
	}
	if fresh.Auth.Users[0].Hash != "" {
		t.Fatalf("fresh hash = %q", fresh.Auth.Users[0].Hash)
	}
	// 外来的无效哈希不被接受，回落到沿用已保存的哈希（找不到则留空）。
	stale, err := normalizeWebsiteSettings(&types.WebsiteSettings{Auth: types.WebsiteAuthSettings{
		Enabled: true, Users: []types.WebsiteAuthUser{{Username: "ops", Hash: "not-a-hash"}},
	}}, current)
	if err != nil {
		t.Fatalf("normalize stale: %v", err)
	}
	if stale.Auth.Users[0].Hash != savedAPR1Hash {
		t.Fatalf("stale hash = %q", stale.Auth.Users[0].Hash)
	}
}

// newLocalWebsiteTestServer 准备一个已安装 Nginx 的本机节点，配置文件写入临时目录。
func newLocalWebsiteTestServer(t *testing.T) (*Server, http.Handler, string) {
	t.Helper()
	s, router := newWebsiteTestRouter(t)
	confDir := filepath.Join(t.TempDir(), "conf.d")
	s.websites = system.WebsiteManager{
		ConfigDir: confDir,
		Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) == 1 && args[0] == "-V" {
				return []byte("nginx version: nginx/1.26.3\nconfigure arguments: --prefix=" + confDir), nil
			}
			return nil, nil
		},
	}
	node := types.Node{
		ID: localNodeID, Name: "local", Hostname: "local-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
		Capabilities: []string{"metrics"},
		Nginx:        types.Nginx{Installed: true, Running: true, Enabled: true, InstallMethods: []string{}},
	}
	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	return s, router, confDir
}

// TestLocalWebsiteSettingsAuthAppliedAndRedacted 验证本机节点的 HTTP 认证设置：
// 密码哈希写入节点上的密码文件，API 响应只返回 has_password，明文与哈希都不外泄。
func TestLocalWebsiteSettingsAuthAppliedAndRedacted(t *testing.T) {
	_, router, confDir := newLocalWebsiteTestServer(t)

	response := consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"auth":{"enabled":true,"realm":"Ops","users":[{"username":"ops","password":"secret-1"}]}}}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if len(website.Settings.Auth.Users) != 1 {
		t.Fatalf("auth users = %#v", website.Settings.Auth.Users)
	}
	user := website.Settings.Auth.Users[0]
	if !user.HasPassword || user.Hash != "" || user.Password != "" {
		t.Fatalf("auth user in response = %#v", user)
	}
	if website.Settings.Auth.FilePath != "" {
		t.Fatalf("auth file path in response = %q", website.Settings.Auth.FilePath)
	}

	name := system.WebsiteAuthFileName("local.test")
	content, err := os.ReadFile(filepath.Join(confDir, name))
	if err != nil {
		t.Fatalf("read htpasswd: %v", err)
	}
	if !strings.HasPrefix(string(content), "ops:$apr1$") || strings.Contains(string(content), "secret-1") {
		t.Fatalf("htpasswd = %q", content)
	}
	hash := strings.TrimSpace(strings.TrimPrefix(string(content), "ops:"))
	config, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(config), `auth_basic "Ops";`) ||
		!strings.Contains(string(config), "auth_basic_user_file "+filepath.Join(confDir, name)+";") ||
		strings.Contains(string(config), "$apr1$") {
		t.Fatalf("config = %q", config)
	}

	// 读取单个网站和列表同样不返回哈希。
	for _, path := range []string{
		"/api/nodes/local/websites/" + website.ID,
		"/api/nodes/local/websites",
	} {
		response = consoleRequest(t, router, http.MethodGet, path, "")
		if response.Code != http.StatusOK {
			t.Fatalf("get %s status=%d body=%s", path, response.Code, response.Body)
		}
		if strings.Contains(response.Body.String(), "$apr1$") || strings.Contains(response.Body.String(), "secret-1") {
			t.Fatalf("%s leaked credentials: %s", path, response.Body)
		}
		if !strings.Contains(response.Body.String(), `"has_password":true`) {
			t.Fatalf("%s missing has_password: %s", path, response.Body)
		}
	}

	// 省略 settings 字段表示不修改站点能力：密码保持不变。
	response = consoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","note":"保留设置"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", response.Code, response.Body)
	}
	preserved, err := os.ReadFile(filepath.Join(confDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if string(preserved) != string(content) {
		t.Fatalf("htpasswd changed when settings omitted: %q", preserved)
	}

	// 提交账号但不带密码表示沿用已保存的密码。
	response = consoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"auth":{"enabled":true,"realm":"Ops","users":[{"username":"ops"}]}}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("reuse password status=%d body=%s", response.Code, response.Body)
	}
	reused, err := os.ReadFile(filepath.Join(confDir, name))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(strings.TrimPrefix(string(reused), "ops:")) != hash {
		t.Fatalf("hash not reused: %q", reused)
	}

	// 启用认证但账号没有密码时返回 400，已生效的配置保持不变。
	response = consoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"auth":{"enabled":true,"users":[{"username":"guest"}]}}}`)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "尚未设置密码") {
		t.Fatalf("missing password status=%d body=%s", response.Code, response.Body)
	}

	// 提交空的 settings 对象表示整体替换为「全部关闭」，密码文件随之删除。
	response = consoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{}}`)
	if response.Code != http.StatusOK {
		t.Fatalf("clear settings status=%d body=%s", response.Code, response.Body)
	}
	if _, err := os.Stat(filepath.Join(confDir, name)); !os.IsNotExist(err) {
		t.Fatalf("htpasswd still present: %v", err)
	}
}

// TestLocalWebsiteSettingsAppliedToConfig 验证本机节点的缓存、压缩、访问控制与 WebSocket
// 设置写入配置文件；非法取值返回 400 且已生效的配置保持不变。
func TestLocalWebsiteSettingsAppliedToConfig(t *testing.T) {
	_, router, confDir := newLocalWebsiteTestServer(t)

	body := `{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{` +
		`"cache":{"enabled":true,"zone_size":"20m","max_size":"2g","inactive":"30m","valid":"1h",` +
		`"ignore_headers":["set-cookie"],"static_extensions":["css","js"],"static_expires":"30d"},` +
		`"gzip":{"enabled":true,"level":6,"min_length":"2k","types":["text/html","text/css"]},` +
		`"access":{"deny":["203.0.113.7"],"allow":["192.0.2.0/24"]},` +
		`"websocket":{"enabled":true,"read_timeout":120,"send_timeout":90}}}`
	response := consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites", body)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	zone := system.WebsiteCacheZone("local.test")
	variable := system.WebsiteWebSocketVar("local.test")
	for _, want := range []string{
		// 默认缓存目录是相对路径，由 Nginx 按自己的 prefix 解析为绝对路径。
		"proxy_cache_path " + types.WebsiteCacheDefaultDir + "/local.test",
		"keys_zone=" + zone + ":20m max_size=2g inactive=30m",
		"proxy_cache " + zone + ";",
		"proxy_cache_valid 200 301 302 1h;",
		"proxy_ignore_headers Set-Cookie;",
		"gzip_proxied any;",
		"gzip_comp_level 6;",
		"gzip_types text/css;",
		"deny 203.0.113.7;",
		"allow 192.0.2.0/24;",
		"deny all;",
		"map $http_upgrade $" + variable + " {",
		"proxy_set_header Connection $" + variable + ";",
		"proxy_read_timeout 120s;",
		`location ~* \.(css|js)$ {`,
		"expires 30d;",
	} {
		if !strings.Contains(string(config), want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	// text/html 由 Nginx 始终压缩，必须从 gzip_types 中过滤。
	if strings.Contains(string(config), "gzip_types text/html") {
		t.Fatalf("gzip_types contains text/html:\n%s", config)
	}
	// 默认缓存目录的父目录在 nginx -t 之前创建。
	if info, err := os.Stat(filepath.Join(confDir, types.WebsiteCacheDefaultDir)); err != nil || !info.IsDir() {
		t.Fatalf("cache parent dir not created: %v", err)
	}

	// 非法取值返回 400，已生效的配置保持不变。
	invalid := `{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"cache":{"enabled":true,"zone_size":"10mb"}}}`
	response = consoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID, invalid)
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "共享内存大小") {
		t.Fatalf("invalid status=%d body=%s", response.Code, response.Body)
	}
	after, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(config) {
		t.Fatalf("config changed after invalid update:\n%s", after)
	}
}

// TestAgentWebsiteSettingsUpdate 验证 Agent 节点的设置变更进入 website.apply 载荷，
// 且载荷保留密码哈希（Agent 需要它生成节点上的密码文件），而管理端响应不带哈希。
func TestAgentWebsiteSettingsUpdate(t *testing.T) {
	s, router := newWebsiteTestRouter(t)
	if err := s.store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := enrollWebsiteAgent(t, router, true)

	create := consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"cache":{"enabled":true},"auth":{"enabled":true,"users":[{"username":"ops","password":"secret-1"}]}}}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	if strings.Contains(create.Body.String(), "$apr1$") {
		t.Fatalf("create response leaked hash: %s", create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if !website.Settings.Cache.Enabled || len(website.Settings.Auth.Users) != 1 ||
		!website.Settings.Auth.Users[0].HasPassword {
		t.Fatalf("created website = %#v", website.Settings)
	}

	claim := agentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	var claimed struct {
		Task *struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Method  string `json:"method"`
			Payload string `json:"payload"`
		} `json:"task"`
	}
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("claim = %s err=%v", claim.Body, err)
	}
	if claimed.Task.Type != types.AgentTaskWebsiteApply {
		t.Fatalf("task type = %q", claimed.Task.Type)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(claimed.Task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", claimed.Task.Payload, err)
	}
	if !payload[0].Settings.Cache.Enabled || len(payload[0].Settings.Auth.Users) != 1 ||
		!strings.HasPrefix(payload[0].Settings.Auth.Users[0].Hash, "$apr1$") {
		t.Fatalf("payload settings = %#v", payload[0].Settings)
	}
	if payload[0].Settings.Auth.FilePath != "" {
		t.Fatalf("payload auth file path = %q", payload[0].Settings.Auth.FilePath)
	}

	// 省略 settings 字段的更新保留现有设置。
	update := consoleRequest(t, router, http.MethodPut, "/api/nodes/"+nodeID+"/websites/"+website.ID,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","note":"仅备注"}`)
	if update.Code != http.StatusAccepted {
		t.Fatalf("update status=%d body=%s", update.Code, update.Body)
	}
	stored, err := s.store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !stored.Settings.Cache.Enabled || len(stored.Settings.Auth.Users) != 1 ||
		stored.Settings.Auth.Users[0].Hash == "" {
		t.Fatalf("settings after omitted update = %#v", stored.Settings)
	}
}

// TestPurgeWebsiteCacheLocal 验证本机节点的清除缓存：直接删除缓存目录内容并返回删除的文件数，
// 未启用缓存返回 422，网站不存在返回 404，节点未安装 Nginx 返回 422，操作写入任务日志。
func TestPurgeWebsiteCacheLocal(t *testing.T) {
	s, router, _ := newLocalWebsiteTestServer(t)
	cacheDir := filepath.Join(t.TempDir(), "cache", "local.test")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"entry-1", "nested/entry-2", "nested/deep/entry-3"} {
		path := filepath.Join(cacheDir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("cached"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	response := consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"cache":{"enabled":true,"path":"`+cacheDir+`"}}}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}

	// 未登录时要求会话。
	request := httptest.NewRequest(http.MethodPost, "/api/nodes/local/websites/"+website.ID+"/cache/purge", nil)
	unauthorized := httptest.NewRecorder()
	router.ServeHTTP(unauthorized, request)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized status=%d", unauthorized.Code)
	}

	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites/"+website.ID+"/cache/purge", "")
	if response.Code != http.StatusOK {
		t.Fatalf("purge status=%d body=%s", response.Code, response.Body)
	}
	var result types.WebsiteCachePurgeResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Removed != 3 || result.TaskID != "" {
		t.Fatalf("purge result = %#v", result)
	}
	// 目录本身保留，内容清空；再次清除是幂等的。
	if info, err := os.Stat(cacheDir); err != nil || !info.IsDir() {
		t.Fatalf("cache dir removed: %v", err)
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("cache dir not empty: %v %v", entries, err)
	}
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites/"+website.ID+"/cache/purge", "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), `"removed":0`) {
		t.Fatalf("second purge status=%d body=%s", response.Code, response.Body)
	}

	// 本机操作也写入任务日志：一条 website.cache_purge 成功记录。
	tasks, err := s.store.ListAgentTasks(t.Context(), localNodeID)
	if err != nil {
		t.Fatal(err)
	}
	purges := 0
	for _, task := range tasks {
		if task.Type != types.AgentTaskWebsiteCachePurge {
			continue
		}
		purges++
		if task.Status != "succeeded" || task.Method != types.WebsiteTaskMethod(types.WebsiteOpCachePurge, "local.test") {
			t.Fatalf("purge task = %#v", task)
		}
	}
	if purges != 2 {
		t.Fatalf("purge tasks = %d, want 2", purges)
	}

	// 网站不存在返回 404。
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites/site_missing/cache/purge", "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("missing website status=%d body=%s", response.Code, response.Body)
	}

	// 未启用代理缓存的站点返回 422。
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"plain.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create plain status=%d body=%s", response.Code, response.Body)
	}
	var plain types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &plain); err != nil {
		t.Fatal(err)
	}
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites/"+plain.ID+"/cache/purge", "")
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "未启用代理缓存") {
		t.Fatalf("cache disabled status=%d body=%s", response.Code, response.Body)
	}

	// 节点未安装 Nginx 返回 422。
	node, err := s.store.GetNode(t.Context(), localNodeID)
	if err != nil {
		t.Fatal(err)
	}
	node.Nginx = types.Nginx{InstallMethods: []string{}}
	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites/"+website.ID+"/cache/purge", "")
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "请先安装 Nginx") {
		t.Fatalf("nginx missing status=%d body=%s", response.Code, response.Body)
	}
}

// TestPurgeWebsiteCacheAgent 验证 Agent 节点的清除缓存：排队 website.cache_purge 即时任务
// 并返回 202 与 task_id，Agent 领取到的载荷携带域名和缓存目录；清除缓存不改变网站状态。
func TestPurgeWebsiteCacheAgent(t *testing.T) {
	s, router := newWebsiteTestRouter(t)
	if err := s.store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := enrollWebsiteAgent(t, router, true)

	create := consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","settings":{"cache":{"enabled":true,"path":"/srv/cache/edge.test"}}}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	// 先取走 website.apply，避免与清除缓存任务混淆。
	if claim := agentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, ""); claim.Code != http.StatusOK {
		t.Fatalf("claim apply status=%d body=%s", claim.Code, claim.Body)
	}

	response := consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites/"+website.ID+"/cache/purge", "")
	if response.Code != http.StatusAccepted {
		t.Fatalf("purge status=%d body=%s", response.Code, response.Body)
	}
	var result types.WebsiteCachePurgeResult
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.TaskID == "" || result.Removed != 0 {
		t.Fatalf("purge result = %#v", result)
	}

	claim := agentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	if claim.Code != http.StatusOK {
		t.Fatalf("claim purge status=%d body=%s", claim.Code, claim.Body)
	}
	var claimed struct {
		Task *struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Method  string `json:"method"`
			Payload string `json:"payload"`
		} `json:"task"`
	}
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("claim = %s err=%v", claim.Body, err)
	}
	if claimed.Task.ID != result.TaskID || claimed.Task.Type != types.AgentTaskWebsiteCachePurge {
		t.Fatalf("claimed task = %#v", claimed.Task)
	}
	if want := types.WebsiteTaskMethod(types.WebsiteOpCachePurge, "edge.test"); claimed.Task.Method != want {
		t.Fatalf("task method = %q, want %q", claimed.Task.Method, want)
	}
	var payload types.WebsiteCachePurge
	if err := json.Unmarshal([]byte(claimed.Task.Payload), &payload); err != nil {
		t.Fatalf("payload = %q err=%v", claimed.Task.Payload, err)
	}
	if payload.Domain != "edge.test" || payload.Path != "/srv/cache/edge.test" {
		t.Fatalf("payload = %#v", payload)
	}

	// 清除缓存不改变站点配置：网站状态与探测结果保持排队时的样子。
	stored, err := s.store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != types.WebsiteStatePending {
		t.Fatalf("website state = %q", stored.State)
	}

	// 未启用缓存的站点返回 422，不排队任务。
	plain := consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"plain.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if plain.Code != http.StatusAccepted {
		t.Fatalf("create plain status=%d body=%s", plain.Code, plain.Body)
	}
	var plainWebsite types.Website
	if err := json.Unmarshal(plain.Body.Bytes(), &plainWebsite); err != nil {
		t.Fatal(err)
	}
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites/"+plainWebsite.ID+"/cache/purge", "")
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("cache disabled status=%d body=%s", response.Code, response.Body)
	}

	// 节点未安装 Nginx 时返回 422，不排队任务。
	node, err := s.store.GetNode(t.Context(), nodeID)
	if err != nil {
		t.Fatal(err)
	}
	node.Nginx = types.Nginx{InstallMethods: []string{}}
	if err := s.store.SaveAgentNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	response = consoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites/"+website.ID+"/cache/purge", "")
	if response.Code != http.StatusUnprocessableEntity || !strings.Contains(response.Body.String(), "请先安装 Nginx") {
		t.Fatalf("nginx missing status=%d body=%s", response.Code, response.Body)
	}
}
