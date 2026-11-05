package storage

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

// testWebsiteSettings 返回一份覆盖全部能力的设置，用于验证 JSON 序列化的往返一致性。
func testWebsiteSettings() types.WebsiteSettings {
	return types.WebsiteSettings{
		Cache: types.WebsiteCacheSettings{
			Enabled: true, Key: "$scheme$request_uri", ZoneSize: "20m", MaxSize: "2g",
			Inactive: "30m", Valid: "1h", Path: "/srv/cache/app",
			IgnoreHeaders:    []string{"Set-Cookie", "Cache-Control"},
			StaticExtensions: []string{"css", "js"},
			StaticExpires:    "30d",
		},
		Gzip:      types.WebsiteGzipSettings{Enabled: true, Level: 6, MinLength: "2k", Types: []string{"text/css"}},
		Access:    types.WebsiteAccessSettings{Deny: []string{"203.0.113.7"}, Allow: []string{"192.0.2.0/24"}},
		Auth:      types.WebsiteAuthSettings{Enabled: true, Realm: "Ops", Users: []types.WebsiteAuthUser{{Username: "ops", Hash: "$apr1$abcdefgh$0123456789012345678901"}}},
		WebSocket: types.WebsiteWebSocketSettings{Enabled: true, ReadTimeout: 120, SendTimeout: 90},
	}
}

// TestWebsiteSettingsRoundTrip 确认「代理配置」设置以 JSON 序列化保存并可完整读回；
// 未设置时读出零值且列表为空数组而不是 nil，前端拿到的始终是数组。
func TestWebsiteSettingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.Settings.Cache.Enabled || got.Settings.Gzip.Enabled || got.Settings.Auth.Enabled || got.Settings.WebSocket.Enabled {
		t.Fatalf("default settings = %#v", got.Settings)
	}
	for name, list := range map[string][]string{
		"ignore_headers":    got.Settings.Cache.IgnoreHeaders,
		"static_extensions": got.Settings.Cache.StaticExtensions,
		"gzip_types":        got.Settings.Gzip.Types,
		"deny":              got.Settings.Access.Deny,
		"allow":             got.Settings.Access.Allow,
	} {
		if list == nil {
			t.Fatalf("%s is nil, want empty slice", name)
		}
	}
	if got.Settings.Auth.Users == nil {
		t.Fatal("auth users is nil, want empty slice")
	}

	want := testWebsiteSettings()
	website.Settings = want
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after update: %v", err)
	}
	// 设置里的列表字段是切片，只能用 DeepEqual 比较。
	if !reflect.DeepEqual(got.Settings, want) {
		t.Fatalf("settings = %#v, want %#v", got.Settings, want)
	}

	// 清空后仍是零值加空数组，而不是保留上一次的设置。
	website.Settings = types.WebsiteSettings{}
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("clear settings: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after clear: %v", err)
	}
	if got.Settings.Cache.Enabled || len(got.Settings.Cache.IgnoreHeaders) != 0 ||
		got.Settings.Cache.IgnoreHeaders == nil || len(got.Settings.Auth.Users) != 0 {
		t.Fatalf("settings after clear = %#v", got.Settings)
	}
}

// TestWebsiteSettingsDropsAuthFilePath 确认认证密码文件路径不入库：
// 该路径由节点在应用配置时按自己的配置目录解析，控制中心保存的值没有意义。
func TestWebsiteSettingsDropsAuthFilePath(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	website := testWebsite()
	website.Settings = testWebsiteSettings()
	website.Settings.Auth.FilePath = "/etc/nginx/conf.d/host-hive-example.test.htpasswd"
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.Settings.Auth.FilePath != "" {
		t.Fatalf("auth file path persisted: %q", got.Settings.Auth.FilePath)
	}
	// 更新路径同样不保留调用方指定的值。
	website.Settings.Auth.FilePath = "/tmp/evil.htpasswd"
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after update: %v", err)
	}
	if got.Settings.Auth.FilePath != "" {
		t.Fatalf("auth file path persisted after update: %q", got.Settings.Auth.FilePath)
	}
}

// TestQueueWebsiteUpdateCarriesSettings 确认 Agent 节点的设置变更进入 website.apply 载荷，
// 并且载荷保留密码哈希（Agent 需要它生成节点上的密码文件）。
func TestQueueWebsiteUpdateCarriesSettings(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	website.Settings = testWebsiteSettings()
	website.Settings.Auth.FilePath = "/should/be/dropped"

	stored, task, err := store.QueueWebsiteCreate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue create: %v", err)
	}
	if !stored.Settings.Cache.Enabled || stored.Settings.Auth.FilePath != "" {
		t.Fatalf("stored settings = %#v", stored.Settings)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if !payload[0].Settings.Cache.Enabled || payload[0].Settings.Cache.MaxSize != "2g" {
		t.Fatalf("payload settings = %#v", payload[0].Settings)
	}
	if len(payload[0].Settings.Auth.Users) != 1 ||
		!strings.HasPrefix(payload[0].Settings.Auth.Users[0].Hash, "$apr1$") {
		t.Fatalf("payload auth users = %#v", payload[0].Settings.Auth.Users)
	}
	if payload[0].Settings.Auth.FilePath != "" {
		t.Fatalf("payload auth file path = %q", payload[0].Settings.Auth.FilePath)
	}

	// 更新整体替换设置。
	website.Settings = types.WebsiteSettings{Gzip: types.WebsiteGzipSettings{Enabled: true, Level: 3}}
	_, updateTask, err := store.QueueWebsiteUpdate(ctx, website.NodeID, website, types.WebsiteOpUpdate)
	if err != nil {
		t.Fatalf("queue update: %v", err)
	}
	payload = nil
	if err := json.Unmarshal([]byte(updateTask.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("update payload = %q err=%v", updateTask.Payload, err)
	}
	if payload[0].Settings.Cache.Enabled || !payload[0].Settings.Gzip.Enabled ||
		payload[0].Settings.Gzip.Level != 3 || len(payload[0].Settings.Auth.Users) != 0 {
		t.Fatalf("update payload settings = %#v", payload[0].Settings)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.Settings.Cache.Enabled || got.Settings.Gzip.Level != 3 {
		t.Fatalf("persisted settings = %#v err=%v", got.Settings, err)
	}
}

// TestQueueWebsiteCachePurge 确认清除缓存排队一个即时任务：类型是 website.cache_purge，
// Method 记录 "<操作>:<域名>" 供任务日志展示，载荷携带域名和缓存目录。
func TestQueueWebsiteCachePurge(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	website.Settings = testWebsiteSettings()
	if _, _, err := store.QueueWebsiteCreate(ctx, website.NodeID, website); err != nil {
		t.Fatalf("queue create: %v", err)
	}

	task, err := store.QueueWebsiteCachePurge(ctx, website.NodeID, website.Domain, website.Settings.Cache.Path)
	if err != nil {
		t.Fatalf("queue cache purge: %v", err)
	}
	if task.Type != types.AgentTaskWebsiteCachePurge || task.Status != "queued" {
		t.Fatalf("task = %#v", task)
	}
	if task.Dispatch != types.AgentTaskDispatchImmediate {
		t.Fatalf("task dispatch = %q, want immediate", task.Dispatch)
	}
	if want := types.WebsiteTaskMethod(types.WebsiteOpCachePurge, website.Domain); task.Method != want {
		t.Fatalf("task method = %q, want %q", task.Method, want)
	}
	var payload types.WebsiteCachePurge
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if payload.Domain != website.Domain || payload.Path != "/srv/cache/app" {
		t.Fatalf("payload = %#v", payload)
	}

	// 清除缓存不改变站点配置：不排队 website.apply，也不重置网站状态与探测结果。
	tasks, err := store.ListAgentTasks(ctx, website.NodeID)
	if err != nil {
		t.Fatalf("list tasks: %v", err)
	}
	applies := 0
	for _, item := range tasks {
		if item.Type == types.AgentTaskWebsiteApply {
			applies++
		}
	}
	if applies != 1 {
		t.Fatalf("website.apply tasks = %d, want 1", applies)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.State != types.WebsiteStatePending {
		t.Fatalf("website state = %q, want pending (unchanged by purge)", got.State)
	}

	// 缓存目录留空时载荷省略 path，由 Agent 按自己的 Nginx prefix 解析默认目录。
	emptyPath, err := store.QueueWebsiteCachePurge(ctx, website.NodeID, website.Domain, "")
	if err != nil {
		t.Fatalf("queue purge without path: %v", err)
	}
	if !strings.Contains(emptyPath.Payload, `"domain"`) || strings.Contains(emptyPath.Payload, `"path"`) {
		t.Fatalf("payload = %q", emptyPath.Payload)
	}

	// 本机节点、未知节点和未安装 Nginx 的节点都不能排队。
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save local node: %v", err)
	}
	if _, err := store.QueueWebsiteCachePurge(ctx, "local", website.Domain, ""); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("local node error = %v, want ErrNodeNotFound", err)
	}
	if _, err := store.QueueWebsiteCachePurge(ctx, "missing", website.Domain, ""); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing node error = %v, want ErrNodeNotFound", err)
	}
	withoutNginx := testAgentNodeWithNginx()
	withoutNginx.ID = "agent_no_nginx"
	withoutNginx.Nginx = types.Nginx{}
	if err := store.SaveAgentNode(ctx, withoutNginx); err != nil {
		t.Fatalf("save agent node without nginx: %v", err)
	}
	if _, err := store.QueueWebsiteCachePurge(ctx, withoutNginx.ID, website.Domain, ""); !errors.Is(err, ErrNginxNotInstalled) {
		t.Fatalf("node without nginx error = %v, want ErrNginxNotInstalled", err)
	}
}
