package storage

import (
	"context"
	"testing"

	"host-hive/pkg/types"
)

// TestFileSettingRoundTrip 确认文件页设置按节点保存并可完整读回；
// 未保存过的节点返回不可用设置和空数组白名单。
func TestFileSettingRoundTrip(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)

	empty, err := store.GetFileSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get empty setting: %v", err)
	}
	if empty.UpdatedAt != "" || empty.Enabled || len(empty.Whitelist) != 0 {
		t.Fatalf("empty setting = %+v", empty)
	}

	want := types.FileSettings{
		NodeID:      "local",
		Enabled:     true,
		DefaultRoot: "/www",
		Whitelist: []types.FilePath{
			{Path: "/www", ReadOnly: false, Label: "站点"},
			{Path: "/etc/nginx", ReadOnly: true},
		},
	}
	if err := store.SaveFileSetting(ctx, want); err != nil {
		t.Fatalf("save setting: %v", err)
	}
	got, err := store.GetFileSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get setting: %v", err)
	}
	if !got.Enabled || got.DefaultRoot != want.DefaultRoot || len(got.Whitelist) != 2 {
		t.Fatalf("got setting = %+v", got)
	}
	if got.Whitelist[1].Path != "/etc/nginx" || !got.Whitelist[1].ReadOnly || got.Whitelist[0].Label != "站点" {
		t.Fatalf("whitelist = %+v", got.Whitelist)
	}
	if got.UpdatedAt == "" {
		t.Fatal("updated_at is empty")
	}

	// 再次保存覆盖全部列，包括清空白名单。
	if err := store.SaveFileSetting(ctx, types.FileSettings{NodeID: "local"}); err != nil {
		t.Fatalf("overwrite setting: %v", err)
	}
	got, err = store.GetFileSetting(ctx, "local")
	if err != nil {
		t.Fatalf("get overwritten setting: %v", err)
	}
	if got.Enabled || got.DefaultRoot != "" || len(got.Whitelist) != 0 {
		t.Fatalf("overwritten setting = %+v", got)
	}
}
