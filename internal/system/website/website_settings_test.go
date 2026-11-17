//go:build linux

package website

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

// prefixRunner 返回一个只在 nginx -V 时输出 --prefix 的 Runner，用于测试缓存目录解析。
func prefixRunner(prefix string) func(context.Context, string, ...string) ([]byte, error) {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) == 1 && args[0] == "-V" {
			return []byte("nginx version: nginx/1.26.3\nconfigure arguments: --prefix=" + prefix), nil
		}
		return nil, nil
	}
}

func TestWebsiteSettingsNames(t *testing.T) {
	zone := WebsiteCacheZone("App.Example-1.com")
	if !strings.HasPrefix(zone, "hh_app_example_1_com_") || len(zone) != len("hh_app_example_1_com_")+8 {
		t.Fatalf("WebsiteCacheZone = %q", zone)
	}
	// Nginx 标识符只接受字母、数字和下划线：变量名里出现 . 或 - 会以
	// invalid variable name 校验失败，因此域名里的分隔符必须被替换掉。
	for _, domain := range []string{"App.Example-1.com", "a.b", "sub.*.example.test", "*.wildcard.test"} {
		for _, name := range []string{WebsiteCacheZone(domain), WebsiteWebSocketVar(domain)} {
			if !validWebsiteDirectiveName(name) {
				t.Fatalf("directive name %q for %q contains invalid characters", name, domain)
			}
		}
	}
	// 不同域名即使前 24 个字符相同，哈希部分也必须区分开。
	long := strings.Repeat("a", 40)
	if WebsiteCacheZone(long+".test") == WebsiteCacheZone(long+".other") {
		t.Fatal("cache zone collides for different domains")
	}
	// 替换分隔符后同名的域名（a.b-c / a-b.c / a_b_c）同样由哈希区分。
	if WebsiteCacheZone("a.b-c") == WebsiteCacheZone("a-b.c") || WebsiteCacheZone("a.b-c") == WebsiteCacheZone("a_b_c") {
		t.Fatal("cache zone collides for domains differing only by separators")
	}
	if got := WebsiteWebSocketVar("a.test"); got != WebsiteCacheZone("a.test")+"_upgrade" {
		t.Fatalf("WebsiteWebSocketVar = %q", got)
	}
	if got := WebsiteAuthFileName("Sub.Example-1.TEST"); got != "host-hive-sub.example-1.test.htpasswd" {
		t.Fatalf("WebsiteAuthFileName = %q", got)
	}
	if got := WebsiteCachePath(types.WebsiteCacheSettings{}, "a.test"); got != types.WebsiteCacheDefaultDir+"/a.test" {
		t.Fatalf("default WebsiteCachePath = %q", got)
	}
	if got := WebsiteCachePath(types.WebsiteCacheSettings{Path: "/srv/cache/a"}, "a.test"); got != "/srv/cache/a" {
		t.Fatalf("explicit WebsiteCachePath = %q", got)
	}
}

// validWebsiteDirectiveName 判断名字是否只含 Nginx 标识符允许的字符：小写字母、数字和下划线。
func validWebsiteDirectiveName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			continue
		}
		return false
	}
	return true
}

func TestWebsiteAuthFileContent(t *testing.T) {
	content := WebsiteAuthFileContent([]types.WebsiteAuthUser{
		{Username: "ops", Hash: "$apr1$abcdefgh$0123456789012345678901"},
		{Username: "dev", Hash: "$apr1$ijklmnop$ABCDEFGHIJKLMNOPQRST01"},
	})
	want := "ops:$apr1$abcdefgh$0123456789012345678901\n" +
		"dev:$apr1$ijklmnop$ABCDEFGHIJKLMNOPQRST01\n"
	if content != want {
		t.Fatalf("WebsiteAuthFileContent = %q, want %q", content, want)
	}
	if got := WebsiteAuthFileContent(nil); got != "" {
		t.Fatalf("WebsiteAuthFileContent(nil) = %q", got)
	}
}

func TestCanonicalWebsiteIgnoreHeader(t *testing.T) {
	if got, ok := CanonicalWebsiteIgnoreHeader(" set-cookie "); !ok || got != "Set-Cookie" {
		t.Fatalf("CanonicalWebsiteIgnoreHeader = %q, %v", got, ok)
	}
	if _, ok := CanonicalWebsiteIgnoreHeader("X-Forwarded-For"); ok {
		t.Fatal("expected unknown header to be rejected")
	}
}

// TestRenderWebsiteSettingsZeroValue 确认关闭的能力不产生任何指令：
// 带零值设置的站点渲染结果与完全不带设置时逐字节一致。
// 访问控制没有开关，列表为空即不生效，因此单独在 TestRenderWebsiteSettingsAccess 中覆盖。
func TestRenderWebsiteSettingsZeroValue(t *testing.T) {
	plain := testSite("app.example.com")
	want, err := RenderWebsite(plain)
	if err != nil {
		t.Fatalf("render plain: %v", err)
	}
	configured := testSite("app.example.com")
	configured.Settings = types.WebsiteSettings{
		Cache:     types.WebsiteCacheSettings{Key: "$uri", ZoneSize: "20m", Valid: "1h"},
		Gzip:      types.WebsiteGzipSettings{Level: 9, Types: []string{"text/css"}},
		Auth:      types.WebsiteAuthSettings{Realm: "Ops", Users: []types.WebsiteAuthUser{{Username: "ops"}}},
		WebSocket: types.WebsiteWebSocketSettings{ReadTimeout: 120, SendTimeout: 120},
	}
	got, err := RenderWebsite(configured)
	if err != nil {
		t.Fatalf("render configured: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("disabled settings changed config:\n%s\n---\n%s", got, want)
	}
	for _, directive := range []string{"proxy_cache", "gzip", "auth_basic", "map $http_upgrade", "expires"} {
		if strings.Contains(string(got), directive) {
			t.Fatalf("config contains %q: %s", directive, got)
		}
	}

	// 空的访问控制列表同样不渲染任何指令。
	access := testSite("app.example.com")
	access.Settings.Access = types.WebsiteAccessSettings{Deny: []string{}, Allow: []string{}}
	got, err = RenderWebsite(access)
	if err != nil {
		t.Fatalf("render access: %v", err)
	}
	if string(got) != string(want) {
		t.Fatalf("empty access lists changed config:\n%s", got)
	}
}

func TestRenderWebsiteSettingsCache(t *testing.T) {
	site := testSite("app.example.com")
	site.Proxies = []types.WebsiteProxy{{Path: "/api", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:4000"}}
	site.Settings.Cache = types.WebsiteCacheSettings{
		Enabled:          true,
		Key:              "$scheme$request_uri",
		ZoneSize:         "20m",
		MaxSize:          "2g",
		Inactive:         "30m",
		Valid:            "1h",
		IgnoreHeaders:    []string{"Set-Cookie", "Cache-Control"},
		StaticExtensions: []string{"css", "js"},
		StaticExpires:    "30d",
	}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	zone := WebsiteCacheZone("app.example.com")
	config := string(content)
	for _, want := range []string{
		"proxy_cache_path " + types.WebsiteCacheDefaultDir + "/app.example.com levels=1:2 keys_zone=" + zone +
			":20m max_size=2g inactive=30m use_temp_path=off;",
		"proxy_cache " + zone + ";",
		"proxy_cache_key $scheme$request_uri;",
		"proxy_ignore_headers Set-Cookie Cache-Control;",
		"proxy_cache_valid 200 301 302 1h;",
		"add_header X-Cache-Status $upstream_cache_status;",
		`location ~* \.(css|js)$ {`,
		"expires 30d;",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing %q:\n%s", want, config)
		}
	}
	// proxy_cache_path 属于 http 上下文，必须写在 server 块之前。
	if strings.Index(config, "proxy_cache_path") > strings.Index(config, "server {") {
		t.Fatalf("proxy_cache_path not in prelude:\n%s", config)
	}
	// 静态资源 location 排在根路径之后、路径级代理规则之前。
	root := strings.Index(config, "location / {")
	static := strings.Index(config, `location ~* \.(css|js)$ {`)
	api := strings.Index(config, "location /api {")
	if !(root < static && static < api) {
		t.Fatalf("location order root=%d static=%d api=%d", root, static, api)
	}

	// 全部字段留空时不写 proxy_cache_valid（只缓存上游明确允许缓存的响应），
	// 其余指令使用默认值。
	site.Settings.Cache = types.WebsiteCacheSettings{Enabled: true}
	defaults, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render defaults: %v", err)
	}
	config = string(defaults)
	if strings.Contains(config, "proxy_cache_valid") || strings.Contains(config, "proxy_ignore_headers") ||
		strings.Contains(config, "location ~*") {
		t.Fatalf("unexpected cache directives:\n%s", config)
	}
	for _, want := range []string{
		"keys_zone=" + zone + ":" + types.WebsiteCacheDefaultZoneSize,
		"max_size=" + types.WebsiteCacheDefaultMaxSize,
		"inactive=" + types.WebsiteCacheDefaultInactive,
		"proxy_cache_key " + types.WebsiteCacheDefaultKey + ";",
	} {
		if !strings.Contains(config, want) {
			t.Fatalf("config missing default %q:\n%s", want, config)
		}
	}
}

func TestRenderWebsiteSettingsGzip(t *testing.T) {
	site := testSite("app.example.com")
	site.Settings.Gzip = types.WebsiteGzipSettings{Enabled: true, Level: 6, MinLength: "2k",
		Types: []string{"text/css", "application/json"}}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{
		"gzip on;", "gzip_vary on;", "gzip_proxied any;",
		"gzip_comp_level 6;", "gzip_min_length 2k;",
		"gzip_types text/css application/json;",
	} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("config missing %q:\n%s", want, content)
		}
	}

	// text/html 由 Nginx 始终压缩，必须从列表中过滤；列表被过滤空时回落到默认类型。
	site.Settings.Gzip = types.WebsiteGzipSettings{Enabled: true, Types: []string{"text/html"}}
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render html only: %v", err)
	}
	want := "gzip_types " + strings.Join(types.WebsiteGzipDefaultTypes(), " ") + ";"
	if !strings.Contains(string(content), want) {
		t.Fatalf("config missing %q:\n%s", want, content)
	}
	if !strings.Contains(string(content), "gzip_comp_level "+strconv.Itoa(types.WebsiteGzipDefaultLevel)+";") ||
		!strings.Contains(string(content), "gzip_min_length "+types.WebsiteGzipDefaultMinLength+";") {
		t.Fatalf("gzip defaults missing:\n%s", content)
	}
}

func TestRenderWebsiteSettingsAccess(t *testing.T) {
	site := testSite("app.example.com")
	site.Settings.Access = types.WebsiteAccessSettings{
		Deny:  []string{"203.0.113.7", "198.51.100.0/24"},
		Allow: []string{"192.0.2.0/24"},
	}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	config := string(content)
	deny := strings.Index(config, "deny 203.0.113.7;")
	allow := strings.Index(config, "allow 192.0.2.0/24;")
	denyAll := strings.Index(config, "deny all;")
	if deny < 0 || allow < 0 || denyAll < 0 {
		t.Fatalf("access directives missing:\n%s", config)
	}
	if !(deny < allow && allow < denyAll) {
		t.Fatalf("access order deny=%d allow=%d denyAll=%d", deny, allow, denyAll)
	}
	// 访问控制写在 server 级，因此排在所有 location 之前。
	if denyAll > strings.Index(config, "location / {") {
		t.Fatalf("access directives not at server level:\n%s", config)
	}

	// 只有黑名单时不追加 deny all，站点对其余地址仍然开放。
	site.Settings.Access.Allow = nil
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render deny only: %v", err)
	}
	if strings.Contains(string(content), "deny all;") || strings.Contains(string(content), "allow ") {
		t.Fatalf("unexpected allow directives:\n%s", content)
	}
}

func TestRenderWebsiteSettingsAuth(t *testing.T) {
	site := testSite("app.example.com")
	site.Settings.Auth = types.WebsiteAuthSettings{Enabled: true, Realm: "Ops Area",
		Users: []types.WebsiteAuthUser{{Username: "ops", Hash: "$apr1$abcdefgh$0123456789012345678901"}}}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{
		`auth_basic "Ops Area";`,
		"auth_basic_user_file " + WebsiteAuthFileName("app.example.com") + ";",
	} {
		if !strings.Contains(string(content), want) {
			t.Fatalf("config missing %q:\n%s", want, content)
		}
	}
	// 密码哈希只写入密码文件，绝不出现在 Nginx 配置里。
	if strings.Contains(string(content), "$apr1$") {
		t.Fatalf("password hash leaked into config:\n%s", content)
	}

	// Apply 解析出的绝对路径优先于文件名；留空领域名使用默认值。
	site.Settings.Auth.FilePath = "/etc/nginx/conf.d/host-hive-app.example.com.htpasswd"
	site.Settings.Auth.Realm = ""
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render resolved: %v", err)
	}
	if !strings.Contains(string(content), "auth_basic_user_file "+site.Settings.Auth.FilePath+";") ||
		!strings.Contains(string(content), `auth_basic "`+types.WebsiteAuthDefaultRealm+`";`) {
		t.Fatalf("config = %s", content)
	}
}

func TestRenderWebsiteSettingsWebSocket(t *testing.T) {
	site := testSite("app.example.com")
	site.Proxies = []types.WebsiteProxy{{Path: "/api", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:4000"}}
	site.Settings.WebSocket = types.WebsiteWebSocketSettings{Enabled: true}
	content, err := RenderWebsite(site)
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	variable := "$" + WebsiteWebSocketVar("app.example.com")
	config := string(content)
	want := "map $http_upgrade " + variable + " {\n    default upgrade;\n    ''      close;\n}"
	if !strings.Contains(config, want) {
		t.Fatalf("config missing map:\n%s", config)
	}
	if strings.Index(config, "map $http_upgrade") > strings.Index(config, "server {") {
		t.Fatalf("map not in prelude:\n%s", config)
	}
	// 升级头和超时要出现在每个代理 location 中。
	timeout := strconv.Itoa(types.WebsiteWebSocketDefaultTimeout) + "s"
	for _, directive := range []string{
		"proxy_http_version 1.1;",
		"proxy_set_header Upgrade $http_upgrade;",
		"proxy_set_header Connection " + variable + ";",
		"proxy_read_timeout " + timeout + ";",
		"proxy_send_timeout " + timeout + ";",
	} {
		if got := strings.Count(config, directive); got != 2 {
			t.Fatalf("directive %q appears %d times, want 2:\n%s", directive, got, config)
		}
	}

	site.Settings.WebSocket = types.WebsiteWebSocketSettings{Enabled: true, ReadTimeout: 120, SendTimeout: 90}
	content, err = RenderWebsite(site)
	if err != nil {
		t.Fatalf("render timeouts: %v", err)
	}
	if !strings.Contains(string(content), "proxy_read_timeout 120s;") ||
		!strings.Contains(string(content), "proxy_send_timeout 90s;") {
		t.Fatalf("config = %s", content)
	}
}

func TestValidateWebsiteSettings(t *testing.T) {
	hash, err := GenerateAPR1("secret")
	if err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	valid := types.WebsiteSettings{
		Cache: types.WebsiteCacheSettings{Enabled: true, Key: "$scheme$host${request_uri}", ZoneSize: "10m",
			MaxSize: "1g", Inactive: "10m", Valid: "1h", Path: "/srv/cache/app",
			IgnoreHeaders: []string{"Set-Cookie"}, StaticExtensions: []string{"css", "js"}, StaticExpires: "7d"},
		Gzip:      types.WebsiteGzipSettings{Enabled: true, Level: 9, MinLength: "1k", Types: []string{"text/css"}},
		Access:    types.WebsiteAccessSettings{Deny: []string{"203.0.113.7"}, Allow: []string{"2001:db8::/32"}},
		Auth:      types.WebsiteAuthSettings{Enabled: true, Realm: "Ops", Users: []types.WebsiteAuthUser{{Username: "ops-1", Hash: hash}}},
		WebSocket: types.WebsiteWebSocketSettings{Enabled: true, ReadTimeout: 3600, SendTimeout: 3600},
	}
	if err := validateWebsiteSettings(valid); err != nil {
		t.Fatalf("valid settings rejected: %v", err)
	}
	if err := validateWebsiteSettings(types.WebsiteSettings{}); err != nil {
		t.Fatalf("zero settings rejected: %v", err)
	}

	mutate := func(fn func(*types.WebsiteSettings)) types.WebsiteSettings {
		settings := valid
		settings.Cache.IgnoreHeaders = append([]string{}, valid.Cache.IgnoreHeaders...)
		settings.Gzip.Types = append([]string{}, valid.Gzip.Types...)
		settings.Access.Deny = append([]string{}, valid.Access.Deny...)
		settings.Auth.Users = append([]types.WebsiteAuthUser{}, valid.Auth.Users...)
		fn(&settings)
		return settings
	}
	tests := []struct {
		name     string
		settings types.WebsiteSettings
		want     string
	}{
		{"缓存键含分号", mutate(func(s *types.WebsiteSettings) { s.Cache.Key = "$uri;return 500" }), "缓存键"},
		{"缓存键过长", mutate(func(s *types.WebsiteSettings) { s.Cache.Key = strings.Repeat("a", 201) }), "缓存键"},
		{"共享内存写法非法", mutate(func(s *types.WebsiteSettings) { s.Cache.ZoneSize = "10mb" }), "共享内存大小"},
		{"容量上限写法非法", mutate(func(s *types.WebsiteSettings) { s.Cache.MaxSize = "1 g" }), "容量上限"},
		{"闲置时间写法非法", mutate(func(s *types.WebsiteSettings) { s.Cache.Inactive = "ten" }), "闲置过期时间"},
		{"缓存时长写法非法", mutate(func(s *types.WebsiteSettings) { s.Cache.Valid = "1h;}" }), "缓存时长"},
		{"忽略响应头不在白名单", mutate(func(s *types.WebsiteSettings) { s.Cache.IgnoreHeaders = []string{"X-Forwarded-For"} }), "不支持忽略响应头"},
		{"静态后缀含点", mutate(func(s *types.WebsiteSettings) { s.Cache.StaticExtensions = []string{".css"} }), "静态资源后缀"},
		{"缓存目录是相对路径", mutate(func(s *types.WebsiteSettings) { s.Cache.Path = "cache/app" }), "绝对路径"},
		{"缓存目录含上跳", mutate(func(s *types.WebsiteSettings) { s.Cache.Path = "/srv/../etc" }), "绝对路径"},
		{"缓存目录以斜杠结尾", mutate(func(s *types.WebsiteSettings) { s.Cache.Path = "/srv/cache/" }), "绝对路径"},
		{"压缩档位越界", mutate(func(s *types.WebsiteSettings) { s.Gzip.Level = 10 }), "压缩档位"},
		{"最小长度写法非法", mutate(func(s *types.WebsiteSettings) { s.Gzip.MinLength = "1 k" }), "最小压缩长度"},
		{"MIME 类型非法", mutate(func(s *types.WebsiteSettings) { s.Gzip.Types = []string{"text/html;"} }), "MIME 类型"},
		{"黑名单条目非法", mutate(func(s *types.WebsiteSettings) { s.Access.Deny = []string{"evil.test"} }), "不是有效的 IP 地址或网段"},
		{"白名单网段非法", mutate(func(s *types.WebsiteSettings) { s.Access.Allow = []string{"10.0.0.0/33"} }), "不是有效的 IP 地址或网段"},
		{"启用认证但没有账号", mutate(func(s *types.WebsiteSettings) { s.Auth.Users = nil }), "至少需要一个账号"},
		{"认证用户名含冒号", mutate(func(s *types.WebsiteSettings) {
			s.Auth.Users = []types.WebsiteAuthUser{{Username: "ops:1", Hash: hash}}
		}), "用户名"},
		{"认证用户名重复", mutate(func(s *types.WebsiteSettings) {
			s.Auth.Users = []types.WebsiteAuthUser{{Username: "ops", Hash: hash}, {Username: "ops", Hash: hash}}
		}), "重复"},
		{"认证账号缺少密码", mutate(func(s *types.WebsiteSettings) { s.Auth.Users = []types.WebsiteAuthUser{{Username: "ops"}} }), "尚未设置密码"},
		{"认证领域名含引号", mutate(func(s *types.WebsiteSettings) { s.Auth.Realm = `a"b` }), "领域名"},
		{"WebSocket 超时越界", mutate(func(s *types.WebsiteSettings) { s.WebSocket.ReadTimeout = 86401 }), "超时"},
		{"WebSocket 超时为负", mutate(func(s *types.WebsiteSettings) { s.WebSocket.SendTimeout = -1 }), "超时"},
	}
	for _, tt := range tests {
		err := validateWebsiteSettings(tt.settings)
		if err == nil {
			t.Errorf("%s: expected error", tt.name)
			continue
		}
		if !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: error = %q, want it to contain %q", tt.name, err, tt.want)
		}
	}

	// 关闭的能力不校验其余字段，因此历史数据里的非法取值不会阻塞其他分区的保存。
	disabled := types.WebsiteSettings{
		Cache:     types.WebsiteCacheSettings{ZoneSize: "bad"},
		Gzip:      types.WebsiteGzipSettings{Level: 99, Types: []string{"bad"}},
		Auth:      types.WebsiteAuthSettings{Realm: `a"b`, Users: []types.WebsiteAuthUser{{Username: "a b"}}},
		WebSocket: types.WebsiteWebSocketSettings{ReadTimeout: -5},
	}
	if err := validateWebsiteSettings(disabled); err != nil {
		t.Fatalf("disabled capabilities should not be validated: %v", err)
	}

	// 数量上限同样生效。
	over := types.WebsiteSettings{Cache: types.WebsiteCacheSettings{Enabled: true,
		StaticExtensions: repeat("css", maxWebsiteStaticExtensions+1)}}
	if err := validateWebsiteSettings(over); err == nil || !strings.Contains(err.Error(), "静态资源后缀最多") {
		t.Fatalf("static extension limit error = %v", err)
	}
	over = types.WebsiteSettings{Cache: types.WebsiteCacheSettings{Enabled: true,
		IgnoreHeaders: repeat("Set-Cookie", maxWebsiteIgnoreHeaders+1)}}
	if err := validateWebsiteSettings(over); err == nil || !strings.Contains(err.Error(), "忽略响应头最多") {
		t.Fatalf("ignore header limit error = %v", err)
	}
	over = types.WebsiteSettings{Access: types.WebsiteAccessSettings{Deny: repeat("203.0.113.7", maxWebsiteAccessEntries+1)}}
	if err := validateWebsiteSettings(over); err == nil || !strings.Contains(err.Error(), "黑名单：最多") {
		t.Fatalf("deny limit error = %v", err)
	}
	over = types.WebsiteSettings{Auth: types.WebsiteAuthSettings{Enabled: true,
		Users: authUsers(maxWebsiteAuthUsers + 1)}}
	if err := validateWebsiteSettings(over); err == nil || !strings.Contains(err.Error(), "账号最多") {
		t.Fatalf("auth user limit error = %v", err)
	}
	over = types.WebsiteSettings{Gzip: types.WebsiteGzipSettings{Enabled: true,
		Types: mimeTypes(maxWebsiteGzipTypes + 1)}}
	if err := validateWebsiteSettings(over); err == nil || !strings.Contains(err.Error(), "MIME 类型最多") {
		t.Fatalf("gzip type limit error = %v", err)
	}
}

// repeat 返回 count 个相同字符串，用于构造超出数量上限的列表。
func repeat(value string, count int) []string {
	values := make([]string, count)
	for index := range values {
		values[index] = value
	}
	return values
}

func mimeTypes(count int) []string {
	values := make([]string, count)
	for index := range values {
		values[index] = "text/t" + strconv.Itoa(index)
	}
	return values
}

func authUsers(count int) []types.WebsiteAuthUser {
	hash, err := GenerateAPR1("secret")
	if err != nil {
		panic(err)
	}
	users := make([]types.WebsiteAuthUser, count)
	for index := range users {
		users[index] = types.WebsiteAuthUser{Username: "user" + strconv.Itoa(index), Hash: hash}
	}
	return users
}

func TestWebsiteCacheParentDir(t *testing.T) {
	// 相对路径按 prefix 解析，取缓存目录的父目录（叶子目录由 Nginx 自己创建）。
	got, err := websiteCacheParentDir("/usr/share/nginx", types.WebsiteCacheSettings{}, "a.test")
	if err != nil || got != "/usr/share/nginx/"+types.WebsiteCacheDefaultDir {
		t.Fatalf("websiteCacheParentDir = %q, %v", got, err)
	}
	got, err = websiteCacheParentDir("", types.WebsiteCacheSettings{Path: "/srv/cache/app"}, "a.test")
	if err != nil || got != "/srv/cache" {
		t.Fatalf("explicit path parent = %q, %v", got, err)
	}
	// 默认相对路径在没有 prefix 时无法解析。
	if _, err := websiteCacheParentDir("", types.WebsiteCacheSettings{}, "a.test"); err == nil {
		t.Fatal("expected error without prefix")
	}
}

func TestPurgeWebsiteCache(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "cache", "host-hive", "a.test")
	for _, name := range []string{"0/1a/file1", "0/1b/file2", "loose"} {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("cached"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	m := WebsiteManager{Runner: okRunner}
	removed, err := m.PurgeWebsiteCache(context.Background(), "a.test", dir)
	if err != nil || removed != 3 {
		t.Fatalf("PurgeWebsiteCache = %d, %v", removed, err)
	}
	// 只清空内容，目录本身保留：Nginx 的缓存管理进程持有该目录。
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("cache dir removed: %v", err)
	}
	if names := readDirNames(t, dir); len(names) != 0 {
		t.Fatalf("cache dir not empty: %v", names)
	}
	// 再次清除是幂等的，目录不存在时返回 0。
	if removed, err = m.PurgeWebsiteCache(context.Background(), "a.test", dir); err != nil || removed != 0 {
		t.Fatalf("second purge = %d, %v", removed, err)
	}
	if removed, err = m.PurgeWebsiteCache(context.Background(), "a.test", filepath.Join(root, "missing", "cache", "a.test")); err != nil || removed != 0 {
		t.Fatalf("missing dir purge = %d, %v", removed, err)
	}

	// path 留空时按 nginx -V 的 prefix 解析默认缓存目录。
	prefix := t.TempDir()
	defaults := filepath.Join(prefix, types.WebsiteCacheDefaultDir, "a.test", "0")
	if err := os.MkdirAll(defaults, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defaults, "entry"), []byte("cached"), 0o600); err != nil {
		t.Fatal(err)
	}
	withPrefix := WebsiteManager{Runner: prefixRunner(prefix)}
	if removed, err = withPrefix.PurgeWebsiteCache(context.Background(), "a.test", ""); err != nil || removed != 1 {
		t.Fatalf("default dir purge = %d, %v", removed, err)
	}
	if names := readDirNames(t, filepath.Join(prefix, types.WebsiteCacheDefaultDir, "a.test")); len(names) != 0 {
		t.Fatalf("default cache dir not empty: %v", names)
	}

	// 层级过浅的目录一律拒绝，避免把 /var、/etc 这类系统目录当作缓存目录清空。
	// 这里只用不存在的路径验证：深度检查在读取目录之前完成。
	for _, shallow := range []string{"/host-hive-missing", "/host-hive/missing"} {
		if _, err := m.PurgeWebsiteCache(context.Background(), "a.test", shallow); err == nil ||
			!strings.Contains(err.Error(), "过浅") {
			t.Fatalf("purge %q error = %v", shallow, err)
		}
	}
	// 没有 prefix 时无法解析默认目录。
	if _, err := (WebsiteManager{Runner: okRunner}).PurgeWebsiteCache(context.Background(), "a.test", ""); err == nil {
		t.Fatal("expected error resolving default cache dir")
	}
}

// TestApplyWritesWebsiteAuthFile 确认启用认证时密码文件与站点配置一起写入，
// 关闭认证或站点停用后密码文件被清理。
func TestApplyWritesWebsiteAuthFile(t *testing.T) {
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	hash, err := GenerateAPR1("secret")
	if err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	site := testSite("a.test")
	site.Settings.Auth = types.WebsiteAuthSettings{Enabled: true, Realm: "Ops",
		Users: []types.WebsiteAuthUser{{Username: "ops", Hash: hash}}}
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	name := WebsiteAuthFileName("a.test")
	content, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(content) != "ops:"+hash+"\n" {
		t.Fatalf("htpasswd = %q, %v", content, err)
	}
	info, err := os.Stat(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	// Nginx worker 用户需要读取密码文件，权限比配置文件更宽。
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("htpasswd mode = %o, want 644", info.Mode().Perm())
	}
	config, err := os.ReadFile(filepath.Join(dir, WebsiteConfigName("a.test")))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(config), "auth_basic_user_file "+filepath.Join(dir, name)+";") {
		t.Fatalf("config = %s", config)
	}

	// 关闭认证后密码文件被移除，回滚快照也覆盖它。
	site.Settings.Auth = types.WebsiteSettings{}.Auth
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply without auth: %v", err)
	}
	if names := readDirNames(t, dir); len(names) != 1 || names[0] != WebsiteConfigName("a.test") {
		t.Fatalf("files after disabling auth = %v", names)
	}
}

// TestApplyCreatesCacheParentDir 确认应用配置前补上缓存目录的父目录：
// Nginx 只创建缓存目录本身，父目录缺失会让 nginx -t 以 mkdir() failed 结束。
func TestApplyCreatesCacheParentDir(t *testing.T) {
	prefix := t.TempDir()
	dir := t.TempDir()
	m := WebsiteManager{ConfigDir: dir, Runner: prefixRunner(prefix)}
	site := testSite("a.test")
	site.Settings.Cache = types.WebsiteCacheSettings{Enabled: true}
	if err := m.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	parent := filepath.Join(prefix, types.WebsiteCacheDefaultDir)
	if info, err := os.Stat(parent); err != nil || !info.IsDir() {
		t.Fatalf("cache parent %s not created: %v", parent, err)
	}
	// 叶子目录由 Nginx 创建并 chown 给 worker 用户，Apply 不越权创建。
	if _, err := os.Stat(filepath.Join(parent, "a.test")); !os.IsNotExist(err) {
		t.Fatalf("leaf cache dir created by Apply: %v", err)
	}

	// 显式绝对路径按其父目录创建，不需要 prefix。
	explicit := filepath.Join(t.TempDir(), "nested", "app")
	custom := WebsiteManager{ConfigDir: dir, Runner: okRunner}
	site.Settings.Cache.Path = explicit
	if err := custom.Apply(context.Background(), []types.Website{site}); err != nil {
		t.Fatalf("apply explicit path: %v", err)
	}
	if info, err := os.Stat(filepath.Dir(explicit)); err != nil || !info.IsDir() {
		t.Fatalf("explicit cache parent not created: %v", err)
	}

	// 默认相对路径但节点没有 prefix 时报错，且不写出配置文件。
	empty := t.TempDir()
	noPrefix := WebsiteManager{ConfigDir: empty, Runner: okRunner}
	site.Settings.Cache.Path = ""
	err := noPrefix.Apply(context.Background(), []types.Website{site})
	if err == nil || !strings.Contains(err.Error(), "--prefix") {
		t.Fatalf("apply error = %v", err)
	}
	if names := readDirNames(t, empty); len(names) != 0 {
		t.Fatalf("config files after failure = %v", names)
	}
}

func TestRedactedWebsite(t *testing.T) {
	hash, err := GenerateAPR1("secret")
	if err != nil {
		t.Fatalf("generate hash: %v", err)
	}
	site := testSite("app.example.com")
	site.Settings.Auth = types.WebsiteAuthSettings{Enabled: true, Users: []types.WebsiteAuthUser{
		{Username: "ops", Hash: hash}, {Username: "guest", Password: "plain"},
	}}
	redacted := RedactedWebsite(site)
	if len(redacted.Settings.Auth.Users) != 2 {
		t.Fatalf("users = %#v", redacted.Settings.Auth.Users)
	}
	ops, guest := redacted.Settings.Auth.Users[0], redacted.Settings.Auth.Users[1]
	if !ops.HasPassword || ops.Hash != "" || ops.Password != "" {
		t.Fatalf("ops user = %#v", ops)
	}
	if guest.HasPassword || guest.Hash != "" || guest.Password != "" {
		t.Fatalf("guest user = %#v", guest)
	}
	// 原始记录不被修改：下发给 Agent 的载荷仍然需要哈希。
	if site.Settings.Auth.Users[0].Hash != hash {
		t.Fatalf("original hash cleared: %#v", site.Settings.Auth.Users[0])
	}
	// 只处理认证字段，其余字段原样保留。
	if redacted.Domain != site.Domain || redacted.Target != site.Target || redacted.TargetType != site.TargetType {
		t.Fatalf("redacted site = %#v", redacted)
	}
	// 没有账号时直接返回原值。
	plain := testSite("plain.test")
	if got := RedactedWebsite(plain); len(got.Settings.Auth.Users) != 0 {
		t.Fatalf("plain users = %#v", got.Settings.Auth.Users)
	}
}
