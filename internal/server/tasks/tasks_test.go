package tasks

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"host-hive/internal/server/auth"
	"host-hive/pkg/types"
)

// TestListTasksPaginatesAndFilters 验证任务记录接口的服务端分页、状态筛选、搜索和统计。
func TestListTasksPaginatesAndFilters(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "agent-tasks", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{Installed: true, InstallMethods: []string{types.NginxInstallMethodPackageManager}}}
	seedNode(t, s, node)
	// 依次排队、领取并完成 11 个任务，最后留一个排队任务，覆盖成功、失败和进行中三种统计。
	for i := 0; i < 11; i++ {
		queued, err := s.store.CreateNginxServiceTask(t.Context(), node.ID, "nginx.reload")
		if err != nil {
			t.Fatal(err)
		}
		claimed, err := s.store.ClaimAgentTask(t.Context(), node.ID)
		if err != nil || claimed == nil || claimed.ID != queued.ID {
			t.Fatalf("claim task = %#v, err = %v", claimed, err)
		}
		status := "succeeded"
		if i == 10 {
			status = "failed"
		}
		if err := s.store.UpdateAgentTask(t.Context(), node.ID, queued.ID, status, ""); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.store.CreateNginxServiceTask(t.Context(), node.ID, "nginx.reload"); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}

	type taskListResponse struct {
		Tasks []struct {
			ID       string `json:"id"`
			Status   string `json:"status"`
			Dispatch string `json:"dispatch"`
		} `json:"tasks"`
		Total    int `json:"total"`
		Page     int `json:"page"`
		PageSize int `json:"page_size"`
		Stats    struct {
			Total     int `json:"total"`
			Succeeded int `json:"succeeded"`
			Failed    int `json:"failed"`
			Running   int `json:"running"`
		} `json:"stats"`
	}
	get := func(path string) (int, taskListResponse) {
		t.Helper()
		response := serveGet(t, router, path)
		var result taskListResponse
		if response.Code == http.StatusOK {
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatalf("decode %s: %v", path, err)
			}
		}
		return response.Code, result
	}
	base := "/api/nodes/" + node.ID + "/tasks"

	code, result := get(base)
	if code != http.StatusOK || result.Total != 12 || len(result.Tasks) != 10 || result.Page != 1 || result.PageSize != 10 {
		t.Fatalf("default page = %d %#v", code, result)
	}
	// 现有固定任务创建路径默认即时下发，列表响应携带 dispatch 字段。
	for _, task := range result.Tasks {
		if task.Dispatch != types.AgentTaskDispatchImmediate {
			t.Fatalf("task %s dispatch = %q, want immediate", task.ID, task.Dispatch)
		}
	}
	if result.Stats.Total != 12 || result.Stats.Succeeded != 10 || result.Stats.Failed != 1 || result.Stats.Running != 1 {
		t.Fatalf("stats = %#v", result.Stats)
	}

	_, result = get(base + "?page=2")
	if result.Total != 12 || len(result.Tasks) != 2 {
		t.Fatalf("second page = %#v", result)
	}
	_, result = get(base + "?page=3&page_size=5")
	if result.Page != 3 || result.PageSize != 5 || len(result.Tasks) != 2 {
		t.Fatalf("custom page size = %#v", result)
	}

	// 筛选只影响列表和命中总数，stats 始终统计节点全部任务。
	_, result = get(base + "?status=failed")
	if result.Total != 1 || len(result.Tasks) != 1 || result.Tasks[0].Status != "failed" || result.Stats.Total != 12 {
		t.Fatalf("status filter = %#v", result)
	}
	_, result = get(base + "?status=bogus")
	if result.Total != 12 {
		t.Fatalf("unknown status should be ignored, got %#v", result)
	}
	_, result = get(base + "?q=reload")
	if result.Total != 12 {
		t.Fatalf("query by type = %#v", result)
	}
	_, result = get(base + "?q=nope")
	if result.Total != 0 || len(result.Tasks) != 0 {
		t.Fatalf("query without match = %#v", result)
	}

	code, _ = get("/api/nodes/unknown/tasks")
	if code != http.StatusNotFound {
		t.Fatalf("unknown node = %d, want %d", code, http.StatusNotFound)
	}

	// 空结果时 tasks 仍是空数组而不是 null，前端无需特殊处理。
	response := serveGet(t, router, fmt.Sprintf("%s?q=nope", base))
	if !jsonContainsEmptyTasks(response.Body.String()) {
		t.Fatalf("empty page body = %s", response.Body.String())
	}
}

// jsonContainsEmptyTasks 确认空结果页中 tasks 字段序列化为 []。
func jsonContainsEmptyTasks(body string) bool {
	var raw struct {
		Tasks []json.RawMessage `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(body), &raw); err != nil {
		return false
	}
	return raw.Tasks != nil && len(raw.Tasks) == 0
}

func TestAdminCanFailStaleAgentTask(t *testing.T) {
	s := newTestServer(t)
	node := types.Node{ID: "agent_stale", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", Capabilities: []string{}, Nginx: types.Nginx{InstallMethods: []string{"package_manager"}}}
	if err := s.store.SaveAgentNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	task, err := s.store.CreateNginxInstallTask(t.Context(), node.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.store.ClaimAgentTask(t.Context(), node.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	router, err := newRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/nodes/"+node.ID+"/tasks/"+task.ID+"/fail-stale", strings.NewReader(`{}`))
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
	res := httptest.NewRecorder()
	router.ServeHTTP(res, req)
	if res.Code != http.StatusConflict {
		t.Fatalf("recent task recovery status = %d body = %s, want conflict", res.Code, res.Body)
	}
}
