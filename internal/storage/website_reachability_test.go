package storage

import (
	"context"
	"errors"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

func TestSaveWebsiteReachability(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}

	// 新建网站尚未探测，状态为 unknown 且没有探测时间。
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.Reachability.Status != types.WebsiteReachUnknown || got.Reachability.CheckedAt != nil {
		t.Fatalf("initial reachability = %#v", got.Reachability)
	}
	before := got.UpdatedAt

	if err := store.SaveWebsiteReachability(ctx, website.NodeID, []types.WebsiteReachabilityReport{
		{ID: website.ID, Status: types.WebsiteReachOK, LatencyMS: 3},
		{ID: "site_missing", Status: types.WebsiteReachOK},
	}); err != nil {
		t.Fatalf("save reachability: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after report: %v", err)
	}
	if got.Reachability.Status != types.WebsiteReachOK || got.Reachability.LatencyMS != 3 || got.Reachability.Error != "" {
		t.Fatalf("reachability = %#v", got.Reachability)
	}
	if got.Reachability.CheckedAt == nil || got.Reachability.CheckedAt.IsZero() {
		t.Fatalf("checked_at = %#v, want a timestamp", got.Reachability.CheckedAt)
	}
	// 探测结果不影响网站配置和更新时间。
	if !got.UpdatedAt.Equal(before) || got.Target != website.Target || got.State != website.State {
		t.Fatalf("website changed by reachability report: %#v", got)
	}

	// 不可用结果保留错误信息并清空时延。
	if err := store.SaveWebsiteReachability(ctx, website.NodeID, []types.WebsiteReachabilityReport{
		{ID: website.ID, Status: types.WebsiteReachUnreachable, Error: "dial tcp 127.0.0.1:3000: connect: connection refused", LatencyMS: 12},
	}); err != nil {
		t.Fatalf("save unreachable: %v", err)
	}
	got, err = store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website after unreachable: %v", err)
	}
	if got.Reachability.Status != types.WebsiteReachUnreachable || got.Reachability.LatencyMS != 0 ||
		!strings.Contains(got.Reachability.Error, "connection refused") {
		t.Fatalf("unreachable reachability = %#v", got.Reachability)
	}

	// 空结果列表不产生写入，也不报错。
	if err := store.SaveWebsiteReachability(ctx, website.NodeID, nil); err != nil {
		t.Fatalf("save empty reachability: %v", err)
	}
}

// TestSaveWebsiteReachabilityNormalizesInput 确认非法状态、超长错误和负数时延都会被规范化。
func TestSaveWebsiteReachabilityNormalizesInput(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	website := testWebsite()
	if err := store.CreateWebsite(ctx, website); err != nil {
		t.Fatalf("create website: %v", err)
	}

	long := strings.Repeat("x", 900)
	if err := store.SaveWebsiteReachability(ctx, website.NodeID, []types.WebsiteReachabilityReport{
		{ID: website.ID, Status: "bogus", Error: long, LatencyMS: -5},
	}); err != nil {
		t.Fatalf("save reachability: %v", err)
	}
	got, err := store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		t.Fatalf("get website: %v", err)
	}
	if got.Reachability.Status != types.WebsiteReachUnknown || got.Reachability.LatencyMS != 0 {
		t.Fatalf("normalized reachability = %#v", got.Reachability)
	}
	if len(got.Reachability.Error) != 500 {
		t.Fatalf("error length = %d, want 500", len(got.Reachability.Error))
	}

	// 超出单次上报上限时返回错误，避免异常客户端写入超长事务。
	tooMany := make([]types.WebsiteReachabilityReport, maxWebsiteReachabilityReports+1)
	for index := range tooMany {
		tooMany[index] = types.WebsiteReachabilityReport{ID: website.ID, Status: types.WebsiteReachOK}
	}
	if err := store.SaveWebsiteReachability(ctx, website.NodeID, tooMany); !errors.Is(err, ErrWebsiteReachabilityTooLarge) {
		t.Fatalf("save oversized report err = %v, want ErrWebsiteReachabilityTooLarge", err)
	}
}

// TestSaveWebsiteReachabilityScopedToNode 确认探测结果只能写入同节点网站，不会跨节点覆盖。
func TestSaveWebsiteReachabilityScopedToNode(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.SaveAgentNode(ctx, testAgentNodeWithNginx()); err != nil {
		t.Fatalf("save agent node: %v", err)
	}
	agentWebsite := testWebsite()
	agentWebsite.ID, agentWebsite.NodeID, agentWebsite.Domain = "site_agent", "agent_web", "agent.test"
	if _, _, err := store.QueueWebsiteCreate(ctx, agentWebsite.NodeID, agentWebsite); err != nil {
		t.Fatalf("queue website create: %v", err)
	}

	// local 节点用自己的凭据上报 agent_web 的网站 ID：记录不存在，直接忽略。
	if err := store.SaveWebsiteReachability(ctx, "local", []types.WebsiteReachabilityReport{
		{ID: "site_agent", Status: types.WebsiteReachOK, LatencyMS: 1},
	}); err != nil {
		t.Fatalf("save cross-node reachability: %v", err)
	}
	got, err := store.GetWebsite(ctx, "agent_web", "site_agent")
	if err != nil {
		t.Fatalf("get agent website: %v", err)
	}
	if got.Reachability.Status != types.WebsiteReachUnknown || got.Reachability.CheckedAt != nil {
		t.Fatalf("agent reachability = %#v, want untouched", got.Reachability)
	}

	// 配置更新后旧的探测结果被清空，等待下一轮探测。
	if err := store.SaveWebsiteReachability(ctx, "agent_web", []types.WebsiteReachabilityReport{
		{ID: "site_agent", Status: types.WebsiteReachOK, LatencyMS: 2},
	}); err != nil {
		t.Fatalf("save reachability: %v", err)
	}
	updated := got
	updated.Target = "http://127.0.0.1:9000"
	if _, _, err := store.QueueWebsiteUpdate(ctx, "agent_web", updated, ""); err != nil {
		t.Fatalf("queue website update: %v", err)
	}
	got, err = store.GetWebsite(ctx, "agent_web", "site_agent")
	if err != nil {
		t.Fatalf("get updated website: %v", err)
	}
	if got.Reachability.Status != types.WebsiteReachUnknown || got.Reachability.CheckedAt != nil || got.Reachability.LatencyMS != 0 {
		t.Fatalf("reachability after update = %#v, want reset", got.Reachability)
	}
}
