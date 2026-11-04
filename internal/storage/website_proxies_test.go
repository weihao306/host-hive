package storage

import (
	"context"
	"encoding/json"
	"testing"

	"host-hive/pkg/types"
)

// TestWebsiteProxiesRoundTrip 确认路径级代理规则以 JSON 序列化保存并可完整读回；
// 未设置规则时读出空数组而不是 nil，前端拿到的始终是数组。
func TestWebsiteProxiesRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	website := testWebsite()
	website.Proxies = []types.WebsiteProxy{
		{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081", Note: "API 服务"},
		{Path: "/sock", TargetType: types.WebsiteTargetUNIX, Target: "/var/run/app.sock"},
	}
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if len(got.Proxies) != 2 || got.Proxies[0] != website.Proxies[0] || got.Proxies[1].Target != "/var/run/app.sock" {
		t.Fatalf("proxies = %#v", got.Proxies)
	}

	// 更新会整体替换规则列表；清空后仍是空数组。
	website.Proxies = []types.WebsiteProxy{{Path: "/admin", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:9000"}}
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after update: %v", err)
	}
	if len(got.Proxies) != 1 || got.Proxies[0].Path != "/admin" {
		t.Fatalf("proxies after update = %#v", got.Proxies)
	}
	website.Proxies = nil
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("clear proxies: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after clear: %v", err)
	}
	if got.Proxies == nil || len(got.Proxies) != 0 {
		t.Fatalf("proxies after clear = %#v", got.Proxies)
	}
}

// TestQueueWebsiteUpdateCarriesProxies 确认 Agent 节点的规则变更进入 website.apply 载荷。
func TestQueueWebsiteUpdateCarriesProxies(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	website.Proxies = []types.WebsiteProxy{{Path: "/api/", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:8081"}}

	stored, task, err := store.QueueWebsiteCreate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue create: %v", err)
	}
	if len(stored.Proxies) != 1 || stored.Proxies[0].Path != "/api/" {
		t.Fatalf("stored website = %#v", stored)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if len(payload[0].Proxies) != 1 || payload[0].Proxies[0].Target != "http://127.0.0.1:8081" {
		t.Fatalf("payload website = %#v", payload[0])
	}

	website.Proxies = []types.WebsiteProxy{{Path: "/admin", TargetType: types.WebsiteTargetUNIX, Target: "/var/run/admin.sock", Note: "管理端"}}
	_, updateTask, err := store.QueueWebsiteUpdate(ctx, website.NodeID, website, types.WebsiteOpUpdate)
	if err != nil {
		t.Fatalf("queue update: %v", err)
	}
	payload = nil
	if err := json.Unmarshal([]byte(updateTask.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("update payload = %q err=%v", updateTask.Payload, err)
	}
	if len(payload[0].Proxies) != 1 || payload[0].Proxies[0].TargetType != types.WebsiteTargetUNIX {
		t.Fatalf("update payload website = %#v", payload[0])
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || len(got.Proxies) != 1 || got.Proxies[0].Note != "管理端" {
		t.Fatalf("persisted proxies = %#v err=%v", got.Proxies, err)
	}
}
