package storage

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestListAgentTasksPageFiltersPaginatesAndCounts(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	node := testNode()
	if err := store.SaveNode(ctx, node); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	seed := []AgentTask{
		{ID: "t-reload-1", Type: "nginx.reload", Status: "succeeded"},
		{ID: "t-install-2", Type: "nginx.install", Status: "failed"},
		{ID: "t-reload-3", Type: "nginx.reload", Status: "succeeded"},
		{ID: "t-stop-4", Type: "nginx.stop", Status: "running"},
		{ID: "t-apply-5", Type: "website.apply", Method: "create:example.com", Status: "queued"},
	}
	for i, task := range seed {
		task.NodeID = node.ID
		task.CreatedAt = base.Add(time.Duration(i) * time.Minute)
		if err := store.db.Create(&task).Error; err != nil {
			t.Fatal(err)
		}
	}

	// 分页返回时新的任务在前，统计覆盖节点全部任务。
	page, err := store.ListAgentTasksPage(ctx, node.ID, AgentTaskListFilter{Limit: 2})
	if err != nil || page.Total != 5 || len(page.Tasks) != 2 ||
		page.Tasks[0].ID != "t-apply-5" || page.Tasks[1].ID != "t-stop-4" {
		t.Fatalf("first page = %#v, err = %v", page, err)
	}
	if page.Stats.Total != 5 || page.Stats.Succeeded != 2 || page.Stats.Failed != 1 || page.Stats.Running != 2 {
		t.Fatalf("stats = %#v", page.Stats)
	}
	page, err = store.ListAgentTasksPage(ctx, node.ID, AgentTaskListFilter{Offset: 4, Limit: 2})
	if err != nil || len(page.Tasks) != 1 || page.Tasks[0].ID != "t-reload-1" {
		t.Fatalf("last page = %#v, err = %v", page, err)
	}

	// 状态筛选只影响列表和命中总数，不影响节点任务统计。
	page, err = store.ListAgentTasksPage(ctx, node.ID, AgentTaskListFilter{Status: "succeeded", Limit: 10})
	if err != nil || page.Total != 2 || len(page.Tasks) != 2 || page.Stats.Total != 5 {
		t.Fatalf("status filter = %#v, err = %v", page, err)
	}

	// 关键词匹配任务 ID、类型和 Method，且按字面匹配而非 LIKE 通配符。
	page, err = store.ListAgentTasksPage(ctx, node.ID, AgentTaskListFilter{Query: "reload", Limit: 10})
	if err != nil || page.Total != 2 {
		t.Fatalf("query by type = %#v, err = %v", page, err)
	}
	page, err = store.ListAgentTasksPage(ctx, node.ID, AgentTaskListFilter{Query: "example.com", Limit: 10})
	if err != nil || page.Total != 1 || page.Tasks[0].ID != "t-apply-5" {
		t.Fatalf("query by method = %#v, err = %v", page, err)
	}
	page, err = store.ListAgentTasksPage(ctx, node.ID, AgentTaskListFilter{Query: "%", Limit: 10})
	if err != nil || page.Total != 0 {
		t.Fatalf("query wildcard literal = %#v, err = %v", page, err)
	}

	if _, err := store.ListAgentTasksPage(ctx, "missing-node", AgentTaskListFilter{}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing node err = %v, want ErrNodeNotFound", err)
	}
}
