package storage

import (
	"context"
	"encoding/json"
	"testing"

	"host-hive/pkg/types"
)

// TestWebsiteCustomConfigRoundTrip 验证自定义配置内容随网站记录持久化，
// 并且更新为空时确实清除（Select 必须包含 custom_config 列）。
func TestWebsiteCustomConfigRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	website := testWebsite()
	website.CustomConfig = "server {\n    listen 8080;\n}\n"
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.CustomConfig != website.CustomConfig {
		t.Fatalf("custom config = %q, want %q", got.CustomConfig, website.CustomConfig)
	}

	website.CustomConfig = "server {\n    listen 9090;\n}\n"
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("update website: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.CustomConfig != website.CustomConfig {
		t.Fatalf("custom config after update = %q, err = %v", got.CustomConfig, err)
	}

	// 恢复自动生成：空内容必须覆盖已保存的自定义配置。
	website.CustomConfig = ""
	if err := store.UpdateWebsite(ctx, website); err != nil {
		t.Fatalf("reset website config: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.CustomConfig != "" {
		t.Fatalf("custom config after reset = %q, err = %v", got.CustomConfig, err)
	}
}

// TestQueueWebsiteUpdateCarriesCustomConfig 验证自定义配置进入 website.apply 任务载荷，
// Agent 才能在自己的主机上写入相同内容。
func TestQueueWebsiteUpdateCarriesCustomConfig(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testAgentNodeWithNginx()
	if err := store.SaveAgentNode(ctx, node); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = node.ID
	if _, _, err := store.QueueWebsiteCreate(ctx, node.ID, website); err != nil {
		t.Fatalf("queue website create: %v", err)
	}

	website.CustomConfig = "server {\n    listen 8080;\n}\n"
	stored, task, err := store.QueueWebsiteUpdate(ctx, node.ID, website, types.WebsiteOpUpdate)
	if err != nil {
		t.Fatalf("queue website update: %v", err)
	}
	if stored.State != types.WebsiteStatePending {
		t.Fatalf("stored state = %q, want pending", stored.State)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if len(payload) != 1 || payload[0].CustomConfig != website.CustomConfig {
		t.Fatalf("payload = %#v", payload)
	}
	got, err := store.GetWebsite(ctx, node.ID, website.ID)
	if err != nil || got.CustomConfig != website.CustomConfig {
		t.Fatalf("persisted custom config = %q, err = %v", got.CustomConfig, err)
	}
}
