package storage

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"host-hive/pkg/types"
)

func testAgentNodeWithNginx() types.Node {
	node := testNode()
	node.ID = "agent_web"
	node.ConnectionType = "agent"
	node.Nginx = types.Nginx{Installed: true, Running: true, Enabled: true, Version: "1.26.2"}
	return node
}

func TestQueueWebsiteCreateQueuesPendingSiteAndPayload(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"

	stored, task, err := store.QueueWebsiteCreate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue website create: %v", err)
	}
	if stored.State != types.WebsiteStatePending {
		t.Fatalf("stored state = %q, want pending", stored.State)
	}
	if task.Type != types.AgentTaskWebsiteApply || task.Status != "queued" || task.Payload == "" {
		t.Fatalf("task = %#v", task)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	if len(payload) != 1 || payload[0].Domain != website.Domain || payload[0].State != types.WebsiteStatePending {
		t.Fatalf("payload = %#v", payload)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.State != types.WebsiteStatePending {
		t.Fatalf("persisted website = %#v, err = %v", got, err)
	}

	// 已有未完成的 website.apply 任务时不能重复排队。
	other := testWebsite()
	other.ID, other.NodeID, other.Domain = "site_other", website.NodeID, "other.test"
	if _, _, err := store.QueueWebsiteCreate(ctx, website.NodeID, other); !errors.Is(err, ErrTaskConflict) {
		t.Fatalf("second queue error = %v, want conflict", err)
	}
}

func TestQueueWebsiteCreateRejectsUnusableTargets(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	if _, _, err := store.QueueWebsiteCreate(ctx, website.NodeID, website); err != nil {
		t.Fatalf("queue website create: %v", err)
	}
	claimed, err := store.ClaimAgentTask(ctx, website.NodeID)
	if err != nil || claimed == nil {
		t.Fatalf("claim task = %#v, err = %v", claimed, err)
	}
	if err := store.UpdateAgentTask(ctx, website.NodeID, claimed.ID, "succeeded", ""); err != nil {
		t.Fatalf("finish task: %v", err)
	}

	duplicate := testWebsite()
	duplicate.ID, duplicate.NodeID = "site_dup", website.NodeID
	if _, _, err := store.QueueWebsiteCreate(ctx, website.NodeID, duplicate); !errors.Is(err, ErrWebsiteExists) {
		t.Fatalf("duplicate error = %v, want ErrWebsiteExists", err)
	}

	missing := testWebsite()
	missing.NodeID = "agent_missing"
	if _, _, err := store.QueueWebsiteCreate(ctx, missing.NodeID, missing); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing node error = %v, want ErrNodeNotFound", err)
	}

	noNginx := testAgentNodeWithNginx()
	noNginx.ID = "agent_plain"
	noNginx.Nginx = types.Nginx{}
	if err := store.SaveAgentNode(ctx, noNginx); err != nil {
		t.Fatalf("save plain agent node: %v", err)
	}
	plain := testWebsite()
	plain.NodeID = noNginx.ID
	if _, _, err := store.QueueWebsiteCreate(ctx, plain.NodeID, plain); !errors.Is(err, ErrNginxNotInstalled) {
		t.Fatalf("no nginx error = %v, want ErrNginxNotInstalled", err)
	}
}

func TestQueueWebsiteUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	if _, _, err := store.QueueWebsiteCreate(ctx, website.NodeID, website); err != nil {
		t.Fatalf("queue create: %v", err)
	}
	// 结束首个任务，让后续操作可以排队。
	tasks, err := store.ListAgentTasks(ctx, website.NodeID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("tasks = %#v, err = %v", tasks, err)
	}
	claimed, err := store.ClaimAgentTask(ctx, website.NodeID)
	if err != nil || claimed == nil {
		t.Fatalf("claim task = %#v, err = %v", claimed, err)
	}
	if err := store.UpdateAgentTask(ctx, website.NodeID, claimed.ID, "succeeded", ""); err != nil {
		t.Fatalf("finish task: %v", err)
	}

	website.Target = "http://127.0.0.1:4000"
	stored, updateTask, err := store.QueueWebsiteUpdate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue update: %v", err)
	}
	if stored.State != types.WebsiteStatePending || updateTask.Type != types.AgentTaskWebsiteApply {
		t.Fatalf("update result = %#v task = %#v", stored, updateTask)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.Target != website.Target || got.State != types.WebsiteStatePending {
		t.Fatalf("updated website = %#v, err = %v", got, err)
	}
	if _, err := store.ClaimAgentTask(ctx, website.NodeID); err != nil {
		t.Fatalf("claim update task: %v", err)
	}
	if err := store.UpdateAgentTask(ctx, website.NodeID, updateTask.ID, "succeeded", ""); err != nil {
		t.Fatalf("finish update task: %v", err)
	}

	missing := testWebsite()
	missing.ID, missing.NodeID, missing.Domain = "site_missing", website.NodeID, "missing.test"
	if _, _, err := store.QueueWebsiteUpdate(ctx, website.NodeID, missing); !errors.Is(err, ErrWebsiteNotFound) {
		t.Fatalf("update missing error = %v, want ErrWebsiteNotFound", err)
	}

	deleteTask, err := store.QueueWebsiteDelete(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("queue delete: %v", err)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(deleteTask.Payload), &payload); err != nil {
		t.Fatalf("decode delete payload: %v", err)
	}
	if len(payload) != 0 {
		t.Fatalf("delete payload = %#v, want empty", payload)
	}
	if _, err := store.GetWebsite(ctx, website.NodeID, website.ID); !errors.Is(err, ErrWebsiteNotFound) {
		t.Fatalf("deleted website error = %v, want ErrWebsiteNotFound", err)
	}
}

func TestCompleteWebsiteApplyWritesStates(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	_, task, err := store.QueueWebsiteCreate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue create: %v", err)
	}

	// 任务执行中的重复上报不影响状态。
	if err := store.CompleteWebsiteApply(ctx, website.NodeID, task.ID); err != nil {
		t.Fatalf("complete running task: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.State != types.WebsiteStatePending {
		t.Fatalf("website after running report = %#v, err = %v", got, err)
	}

	if _, err := store.ClaimAgentTask(ctx, website.NodeID); err != nil {
		t.Fatalf("claim task: %v", err)
	}
	if err := store.UpdateAgentTask(ctx, website.NodeID, task.ID, "failed", "nginx -t failed"); err != nil {
		t.Fatalf("fail task: %v", err)
	}
	if err := store.CompleteWebsiteApply(ctx, website.NodeID, task.ID); err != nil {
		t.Fatalf("complete failed task: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.State != types.WebsiteStateError || got.Error != "nginx -t failed" {
		t.Fatalf("website after failure = %#v, err = %v", got, err)
	}

	// 新一轮任务成功后恢复 applied，旧的失败任务不再是最新任务，重复上报不会覆盖。
	_, retry, err := store.QueueWebsiteUpdate(ctx, website.NodeID, website)
	if err != nil {
		t.Fatalf("queue retry: %v", err)
	}
	if _, err := store.ClaimAgentTask(ctx, website.NodeID); err != nil {
		t.Fatalf("claim retry: %v", err)
	}
	if err := store.UpdateAgentTask(ctx, website.NodeID, retry.ID, "succeeded", ""); err != nil {
		t.Fatalf("succeed retry: %v", err)
	}
	if err := store.CompleteWebsiteApply(ctx, website.NodeID, retry.ID); err != nil {
		t.Fatalf("complete retry: %v", err)
	}
	if err := store.CompleteWebsiteApply(ctx, website.NodeID, task.ID); err != nil {
		t.Fatalf("complete stale task: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil || got.State != types.WebsiteStateApplied || got.Error != "" {
		t.Fatalf("website after retry = %#v, err = %v", got, err)
	}
}
