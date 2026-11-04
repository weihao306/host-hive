package storage

import (
	"context"
	"encoding/json"
	"testing"

	"host-hive/pkg/types"
)

// TestWebsiteRedirectsRoundTrip 确认路径级重定向规则以 JSON 序列化保存并可完整读回；
// 未设置规则时读出空数组而不是 nil，前端拿到的始终是数组。
func TestWebsiteRedirectsRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	website := testWebsite()
	website.Redirects = []types.WebsiteRedirect{
		{Path: "/old", Target: "https://app.example.com/new", Code: types.WebsiteRedirectPermanent, PreserveQuery: true, Enabled: true},
		{Path: "/promo", Target: "/index.html", Code: types.WebsiteRedirectTemporary, Enabled: false},
	}
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if len(got.Redirects) != 2 || got.Redirects[0] != website.Redirects[0] {
		t.Fatalf("redirects = %#v", got.Redirects)
	}
	if got.Redirects[1].Enabled || got.Redirects[1].Code != types.WebsiteRedirectTemporary {
		t.Fatalf("disabled rule = %#v", got.Redirects[1])
	}

	// 更新会整体替换规则列表；清空后仍是空数组。
	website.Redirects = []types.WebsiteRedirect{{Path: "/docs", Target: "https://docs.example.com", Code: types.WebsiteRedirectPermanent, PreserveQuery: true, Enabled: true}}
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after update: %v", err)
	}
	if len(got.Redirects) != 1 || got.Redirects[0].Path != "/docs" {
		t.Fatalf("redirects after update = %#v", got.Redirects)
	}
	website.Redirects = nil
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("clear redirects: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after clear: %v", err)
	}
	if got.Redirects == nil || len(got.Redirects) != 0 {
		t.Fatalf("redirects after clear = %#v", got.Redirects)
	}
}

// TestQueueWebsiteUpdateCarriesRedirects 确认 Agent 节点的重定向规则变更进入 website.apply 载荷。
func TestQueueWebsiteUpdateCarriesRedirects(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	website.Redirects = []types.WebsiteRedirect{
		{Path: "/old", Target: "https://app.example.com/new", Code: types.WebsiteRedirectPermanent, PreserveQuery: true, Enabled: true},
	}

	stored, task, err := store.QueueWebsiteCreate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue create: %v", err)
	}
	if len(stored.Redirects) != 1 || stored.Redirects[0].Path != "/old" {
		t.Fatalf("stored website = %#v", stored)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if len(payload[0].Redirects) != 1 || payload[0].Redirects[0].Target != "https://app.example.com/new" || !payload[0].Redirects[0].PreserveQuery {
		t.Fatalf("payload website = %#v", payload[0])
	}

	website.Redirects = []types.WebsiteRedirect{
		{Path: "/promo", Target: "/index.html", Code: types.WebsiteRedirectTemporary},
	}
	_, updateTask, err := store.QueueWebsiteUpdate(ctx, website.NodeID, website, types.WebsiteOpUpdate)
	if err != nil {
		t.Fatalf("queue update: %v", err)
	}
	payload = nil
	if err := json.Unmarshal([]byte(updateTask.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("update payload = %q err=%v", updateTask.Payload, err)
	}
	if len(payload[0].Redirects) != 1 || payload[0].Redirects[0].Code != types.WebsiteRedirectTemporary {
		t.Fatalf("update payload website = %#v", payload[0])
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || len(got.Redirects) != 1 || got.Redirects[0].Target != "/index.html" {
		t.Fatalf("persisted redirects = %#v err=%v", got.Redirects, err)
	}
}
