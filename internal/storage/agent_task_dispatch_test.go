package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"
)

// TestCreateAgentTaskDispatchDefaults 验证通用创建入口的下发方式：留空按即时处理，
// 现有固定任务创建路径（Nginx 服务操作、website.apply）也落在同一通道并默认即时。
func TestCreateAgentTaskDispatchDefaults(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}

	immediate, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload"})
	if err != nil {
		t.Fatalf("create immediate task: %v", err)
	}
	if immediate.Dispatch != types.AgentTaskDispatchImmediate || immediate.RunAt != nil || immediate.Status != "queued" {
		t.Fatalf("immediate task = %#v", immediate)
	}
	background, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload", Dispatch: types.AgentTaskDispatchBackground})
	if err != nil {
		t.Fatalf("create background task: %v", err)
	}
	if background.Dispatch != types.AgentTaskDispatchBackground || background.RunAt != nil {
		t.Fatalf("background task = %#v", background)
	}

	// Nginx 固定任务互斥排队，先清空上面的 reload 任务再创建后续任务。
	for range 2 {
		claimed, err := store.ClaimAgentTask(ctx, "agent_web")
		if err != nil || claimed == nil {
			t.Fatalf("claim queued task: %v", err)
		}
		if err := store.UpdateAgentTask(ctx, "agent_web", claimed.ID, "succeeded", ""); err != nil {
			t.Fatalf("finish queued task: %v", err)
		}
	}

	service, err := store.CreateNginxServiceTask(ctx, "agent_web", "nginx.stop")
	if err != nil {
		t.Fatalf("create nginx service task: %v", err)
	}
	if service.Dispatch != types.AgentTaskDispatchImmediate {
		t.Fatalf("nginx service task dispatch = %q, want immediate", service.Dispatch)
	}
	website := testWebsite()
	website.NodeID = "agent_web"
	_, applyTask, err := store.QueueWebsiteCreate(ctx, "agent_web", website)
	if err != nil {
		t.Fatalf("queue website create: %v", err)
	}
	if applyTask.Dispatch != types.AgentTaskDispatchImmediate {
		t.Fatalf("website apply task dispatch = %q, want immediate", applyTask.Dispatch)
	}
}

// TestClaimAgentTaskPrefersImmediate 验证领取顺序：即时任务优先于更早创建的后台任务，
// 同级按创建顺序领取。
func TestClaimAgentTaskPrefersImmediate(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	background, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload", Dispatch: types.AgentTaskDispatchBackground})
	if err != nil {
		t.Fatalf("create background task: %v", err)
	}
	immediate, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.stop"})
	if err != nil {
		t.Fatalf("create immediate task: %v", err)
	}
	secondImmediate, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.restart"})
	if err != nil {
		t.Fatalf("create second immediate task: %v", err)
	}

	for _, want := range []string{immediate.ID, secondImmediate.ID, background.ID} {
		claimed, err := store.ClaimAgentTask(ctx, "agent_web")
		if err != nil || claimed == nil || claimed.ID != want {
			t.Fatalf("claim = %#v, want %s, err = %v", claimed, want, err)
		}
	}
	if claimed, err := store.ClaimAgentTask(ctx, "agent_web"); err != nil || claimed != nil {
		t.Fatalf("claim after drain = %#v, err = %v", claimed, err)
	}
}

// TestClaimAgentTaskRespectsRunAt 验证定时任务在 run_at 到达前不可领取，到期后可领取；
// 后台任务不受影响。
func TestClaimAgentTaskRespectsRunAt(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	future := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	scheduled, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload", Dispatch: types.AgentTaskDispatchScheduled, RunAt: &future})
	if err != nil {
		t.Fatalf("create scheduled task: %v", err)
	}
	if scheduled.RunAt == nil || !scheduled.RunAt.Equal(future) {
		t.Fatalf("scheduled run_at = %#v, want %s", scheduled.RunAt, future)
	}

	if claimed, err := store.ClaimAgentTask(ctx, "agent_web"); err != nil || claimed != nil {
		t.Fatalf("claim before run_at = %#v, err = %v, want nothing", claimed, err)
	}

	// 模拟到达计划时间：把 run_at 拨到过去后立即可领取。
	past := time.Now().UTC().Add(-time.Minute)
	if err := store.db.Model(&AgentTask{}).Where("id = ?", scheduled.ID).Update("run_at", past).Error; err != nil {
		t.Fatalf("move run_at to past: %v", err)
	}
	claimed, err := store.ClaimAgentTask(ctx, "agent_web")
	if err != nil || claimed == nil || claimed.ID != scheduled.ID {
		t.Fatalf("claim after run_at = %#v, err = %v", claimed, err)
	}
	if claimed.Dispatch != types.AgentTaskDispatchScheduled || claimed.RunAt == nil || !claimed.RunAt.UTC().Equal(past) {
		t.Fatalf("claimed scheduled task = %#v", claimed)
	}
}

// TestCreateAgentTaskValidation 验证通用创建入口拒绝非法参数：未知下发方式、
// 缺少计划时间的定时任务、缺失字段、超大载荷，以及非 Agent 或不可用的节点。
func TestCreateAgentTaskValidation(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveNode(ctx, testNode()); err != nil {
		t.Fatalf("save local node: %v", err)
	}
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}

	cases := []struct {
		name   string
		params AgentTaskParams
		want   error
	}{
		{"unknown dispatch", AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload", Dispatch: "whenever"}, ErrTaskDispatchInvalid},
		{"scheduled without run_at", AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload", Dispatch: types.AgentTaskDispatchScheduled}, ErrTaskDispatchInvalid},
		{"missing type", AgentTaskParams{NodeID: "agent_web"}, ErrTaskDispatchInvalid},
		{"missing node", AgentTaskParams{Type: "nginx.reload"}, ErrTaskDispatchInvalid},
		{"payload too large", AgentTaskParams{NodeID: "agent_web", Type: types.AgentTaskWebsiteApply, Payload: strings.Repeat("a", maxAgentTaskPayloadBytes+1)}, ErrTaskPayloadTooLarge},
		{"unknown node", AgentTaskParams{NodeID: "agent_missing", Type: "nginx.reload"}, ErrNodeNotFound},
		{"local node", AgentTaskParams{NodeID: "local", Type: "nginx.reload"}, ErrNodeNotFound},
	}
	for _, testCase := range cases {
		if _, err := store.CreateAgentTask(ctx, testCase.params); !errors.Is(err, testCase.want) {
			t.Fatalf("%s: err = %v, want %v", testCase.name, err, testCase.want)
		}
	}

	// 禁用节点不能接收新任务。
	if err := store.SetNodeDisabled(ctx, "agent_web", true); err != nil {
		t.Fatalf("disable node: %v", err)
	}
	if _, err := store.CreateAgentTask(ctx, AgentTaskParams{NodeID: "agent_web", Type: "nginx.reload"}); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("disabled node err = %v, want %v", err, ErrNodeNotFound)
	}
}
