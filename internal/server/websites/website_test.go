package websites_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/internal/server/internal/testkit"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

func TestAgentWebsiteCreateApplyAndReport(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := testkit.EnrollAgent(t, router, true)

	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if website.State != types.WebsiteStatePending || website.TaskID == "" {
		t.Fatalf("created website = %#v", website)
	}

	// Agent 领取 website.apply 任务，载荷包含完整网站列表，Method 记录操作和域名供任务日志展示。
	claim := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	var claimed struct {
		Task *struct {
			ID      string `json:"id"`
			Type    string `json:"type"`
			Method  string `json:"method"`
			Payload string `json:"payload"`
		} `json:"task"`
	}
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("claim = %s err=%v", claim.Body, err)
	}
	if claimed.Task.Type != types.AgentTaskWebsiteApply || claimed.Task.ID != website.TaskID {
		t.Fatalf("claimed task = %#v", claimed.Task)
	}
	if claimed.Task.Method != types.WebsiteTaskMethod(types.WebsiteOpCreate, "edge.test") {
		t.Fatalf("claimed task method = %q, want create method", claimed.Task.Method)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(claimed.Task.Payload), &payload); err != nil || len(payload) != 1 || payload[0].Domain != "edge.test" {
		t.Fatalf("payload = %q err=%v", claimed.Task.Payload, err)
	}

	// 上报成功后网站回到 applied。
	report := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/tasks/"+claimed.Task.ID, credential, `{"status":"succeeded"}`)
	if report.Code != http.StatusOK {
		t.Fatalf("report status=%d body=%s", report.Code, report.Body)
	}
	list := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites", "")
	var websites []types.Website
	if err := json.Unmarshal(list.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("list = %s err=%v", list.Body, err)
	}
	if websites[0].State != types.WebsiteStateApplied {
		t.Fatalf("website state = %#v", websites[0])
	}

	// 停用失败时网站标记 error 并携带任务错误。
	update := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/"+nodeID+"/websites/"+website.ID,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","enabled":false}`)
	if update.Code != http.StatusAccepted {
		t.Fatalf("update status=%d body=%s", update.Code, update.Body)
	}
	var updated types.Website
	if err := json.Unmarshal(update.Body.Bytes(), &updated); err != nil || updated.State != types.WebsiteStatePending || updated.Enabled {
		t.Fatalf("updated website = %#v err=%v", updated, err)
	}
	claim = testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	claimed.Task = nil
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("second claim = %s err=%v", claim.Body, err)
	}
	if claimed.Task.Method != types.WebsiteTaskMethod(types.WebsiteOpUpdate, "edge.test") {
		t.Fatalf("update task method = %q, want update method", claimed.Task.Method)
	}
	report = testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/tasks/"+claimed.Task.ID, credential, `{"status":"failed","error":"nginx -t failed"}`)
	if report.Code != http.StatusOK {
		t.Fatalf("failed report status=%d body=%s", report.Code, report.Body)
	}
	list = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites", "")
	websites = nil
	if err := json.Unmarshal(list.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("list after failure = %s err=%v", list.Body, err)
	}
	if websites[0].State != types.WebsiteStateError || websites[0].Error != "nginx -t failed" || websites[0].Enabled {
		t.Fatalf("website after failure = %#v", websites[0])
	}

	// 删除也会下发任务。
	remove := testkit.ConsoleRequest(t, router, http.MethodDelete, "/api/nodes/"+nodeID+"/websites/"+website.ID, "")
	if remove.Code != http.StatusNoContent {
		t.Fatalf("delete status=%d body=%s", remove.Code, remove.Body)
	}
	list = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites", "")
	websites = nil
	if err := json.Unmarshal(list.Body.Bytes(), &websites); err != nil || len(websites) != 0 {
		t.Fatalf("list after delete = %s err=%v", list.Body, err)
	}

	// 删除任务的 Method 记录被删除的域名，任务日志可展示「删除网站 edge.test」。
	claim = testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	claimed.Task = nil
	if err := json.Unmarshal(claim.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("delete claim = %s err=%v", claim.Body, err)
	}
	if claimed.Task.Method != types.WebsiteTaskMethod(types.WebsiteOpDelete, "edge.test") {
		t.Fatalf("delete task method = %q, want delete method", claimed.Task.Method)
	}
}

// TestGetWebsite 确认编辑页可读取单个网站；网站或节点不存在时返回 404。
func TestGetWebsite(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, _ := testkit.EnrollAgent(t, router, true)

	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}

	get := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites/"+website.ID, "")
	if get.Code != http.StatusOK {
		t.Fatalf("get status=%d body=%s", get.Code, get.Body)
	}
	var got types.Website
	if err := json.Unmarshal(get.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != website.ID || got.Domain != "edge.test" || got.Target != "http://127.0.0.1:3000" {
		t.Fatalf("got website = %#v", got)
	}

	missing := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites/site_missing", "")
	if missing.Code != http.StatusNotFound {
		t.Fatalf("missing website status=%d body=%s", missing.Code, missing.Body)
	}
	missingNode := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/node_missing/websites/"+website.ID, "")
	if missingNode.Code != http.StatusNotFound {
		t.Fatalf("missing node status=%d body=%s", missingNode.Code, missingNode.Body)
	}
}

func TestAgentWebsiteCreateValidation(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, _ := testkit.EnrollAgent(t, router, true)

	// 未安装 Nginx 的 Agent 节点返回 422。
	plainID, _ := testkit.EnrollAgent(t, router, false)
	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+plainID+"/websites",
		`{"domain":"plain.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("create without nginx status=%d body=%s", response.Code, response.Body)
	}

	// 不存在的节点返回 404。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/agent_missing/websites",
		`{"domain":"x.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusNotFound {
		t.Fatalf("create on missing node status=%d body=%s", response.Code, response.Body)
	}

	// 重复域名返回 409。
	body := `{"domain":"dup.test","target_type":"url","target":"http://127.0.0.1:3000"}`
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites", body)
	if response.Code != http.StatusAccepted {
		t.Fatalf("first create status=%d body=%s", response.Code, response.Body)
	}
	var first types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	// 首个任务仍排队时重复提交同一域名返回 409（域名冲突）。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites", body)
	if response.Code != http.StatusConflict {
		t.Fatalf("conflicting create status=%d body=%s", response.Code, response.Body)
	}
	// 首个任务仍排队时可以并行添加不同域名的网站，返回 202。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"parallel.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("parallel create status=%d body=%s", response.Code, response.Body)
	}
	var second types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &second); err != nil {
		t.Fatal(err)
	}
	// Agent 按创建顺序领取两个任务，第二个任务载荷包含全部网站。
	task, err := s.Store.ClaimAgentTask(t.Context(), nodeID)
	if err != nil || task == nil || task.ID != first.TaskID {
		t.Fatalf("claim task = %#v err=%v", task, err)
	}
	next, err := s.Store.ClaimAgentTask(t.Context(), nodeID)
	if err != nil || next == nil || next.ID != second.TaskID {
		t.Fatalf("claim second task = %#v err=%v", next, err)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(next.Payload), &payload); err != nil || len(payload) != 2 {
		t.Fatalf("second task payload = %q err=%v", next.Payload, err)
	}
	if err := s.Store.UpdateAgentTask(t.Context(), nodeID, task.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.UpdateAgentTask(t.Context(), nodeID, next.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}
	// 完成全部任务后，重复域名仍返回 409（域名冲突）。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites", body)
	if response.Code != http.StatusConflict {
		t.Fatalf("duplicate create status=%d body=%s", response.Code, response.Body)
	}

	// 非法输入返回 400。
	response = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid create status=%d body=%s", response.Code, response.Body)
	}
}

// TestLocalWebsiteCreateStillAppliesDirectly 确认本机节点仍同步应用配置，不经过 Agent 任务。
func TestLocalWebsiteCreateStillAppliesDirectly(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	s.Website.Manager = websiteops.WebsiteManager{
		ConfigDir: filepath.Join(t.TempDir(), "conf.d"),
		Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, nil
		},
	}
	node := types.Node{
		ID:             "local",
		Name:           "local",
		Hostname:       "local-host",
		ConnectionType: "local",
		Status:         "online",
		OS:             "Linux",
		Arch:           "amd64",
		Capabilities:   []string{"metrics"},
		Nginx:          types.Nginx{Installed: true, Running: true, Enabled: true, InstallMethods: []string{}},
	}
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("local create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if website.State != types.WebsiteStateApplied || website.TaskID != "" {
		t.Fatalf("local website = %#v", website)
	}

	// 本机变更虽然同步执行，也会在任务日志中留下已完成记录。
	tasks, err := s.Store.ListAgentTasks(t.Context(), "local")
	if err != nil || len(tasks) != 1 {
		t.Fatalf("local tasks = %#v, err = %v", tasks, err)
	}
	if tasks[0].Type != types.AgentTaskWebsiteApply ||
		tasks[0].Method != types.WebsiteTaskMethod(types.WebsiteOpCreate, "local.test") ||
		tasks[0].Status != "succeeded" || tasks[0].Error != "" {
		t.Fatalf("local create task = %#v", tasks[0])
	}

	// 删除同样补写任务记录，Method 携带被删除的域名。
	remove := testkit.ConsoleRequest(t, router, http.MethodDelete, "/api/nodes/local/websites/"+website.ID, "")
	if remove.Code != http.StatusNoContent {
		t.Fatalf("local delete status=%d body=%s", remove.Code, remove.Body)
	}
	tasks, err = s.Store.ListAgentTasks(t.Context(), "local")
	if err != nil || len(tasks) != 2 {
		t.Fatalf("local tasks after delete = %#v, err = %v", tasks, err)
	}
	if tasks[0].Type != types.AgentTaskWebsiteApply ||
		tasks[0].Method != types.WebsiteTaskMethod(types.WebsiteOpDelete, "local.test") ||
		tasks[0].Status != "succeeded" {
		t.Fatalf("local delete task = %#v", tasks[0])
	}

	// 配置应用失败时记录失败任务并携带错误信息。
	original := s.Website.Manager
	s.Website.Manager = websiteops.WebsiteManager{
		ConfigDir: original.ConfigDir,
		Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, errors.New("nginx -t failed")
		},
	}
	failed := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"broken.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if failed.Code != http.StatusInternalServerError {
		t.Fatalf("local failing create status=%d body=%s", failed.Code, failed.Body)
	}
	tasks, err = s.Store.ListAgentTasks(t.Context(), "local")
	if err != nil || len(tasks) != 3 {
		t.Fatalf("local tasks after failure = %#v, err = %v", tasks, err)
	}
	if tasks[0].Status != "failed" || !strings.Contains(tasks[0].Error, "nginx -t failed") ||
		tasks[0].Method != types.WebsiteTaskMethod(types.WebsiteOpCreate, "broken.test") {
		t.Fatalf("local failed task = %#v", tasks[0])
	}
}

// TestAgentWebsiteCreateWithLogFields 验证记录日志字段随网站保存并进入 website.apply 载荷。
func TestAgentWebsiteCreateWithLogFields(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, _ := testkit.EnrollAgent(t, router, true)

	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","log_enabled":true,"log_path":"/var/log/nginx/edge.test.log"}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if !website.LogEnabled || website.LogPath != "/var/log/nginx/edge.test.log" {
		t.Fatalf("created website = %#v", website)
	}

	task, err := s.Store.ClaimAgentTask(t.Context(), nodeID)
	if err != nil || task == nil {
		t.Fatalf("claim task = %#v err=%v", task, err)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if !payload[0].LogEnabled || payload[0].LogPath != "/var/log/nginx/edge.test.log" {
		t.Fatalf("payload website = %#v", payload[0])
	}
	if err := s.Store.UpdateAgentTask(t.Context(), nodeID, task.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}

	// 未勾选记录日志时忽略并清空 log_path。
	create = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"quiet.test","target_type":"url","target":"http://127.0.0.1:3000","log_enabled":false,"log_path":"/var/log/nginx/quiet.test.log"}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	website = types.Website{}
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if website.LogEnabled || website.LogPath != "" {
		t.Fatalf("created website = %#v", website)
	}

	// 相对日志路径返回 400。
	create = testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"bad.test","target_type":"url","target":"http://127.0.0.1:3000","log_enabled":true,"log_path":"logs/bad.test.log"}`)
	if create.Code != http.StatusBadRequest {
		t.Fatalf("relative log path status=%d body=%s", create.Code, create.Body)
	}
}

// TestLocalWebsiteCreateResolvesDefaultLogPath 验证本机节点留空日志路径时按 nginx -V 解析默认日志文件。
func TestLocalWebsiteCreateResolvesDefaultLogPath(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	confDir := filepath.Join(t.TempDir(), "conf.d")
	logRoot := filepath.Join(t.TempDir(), "logs")
	s.Website.Manager = websiteops.WebsiteManager{
		ConfigDir: confDir,
		Runner: func(_ context.Context, _ string, args ...string) ([]byte, error) {
			if len(args) == 1 && args[0] == "-V" {
				return []byte("nginx version: nginx/1.26.2\nconfigure arguments: --http-log-path=" + logRoot + "/access.log"), nil
			}
			return nil, nil
		},
	}
	node := types.Node{
		ID: "local", Name: "local", Hostname: "local-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
		Capabilities: []string{"metrics"},
		Nginx:        types.Nginx{Installed: true, Running: true, Enabled: true, InstallMethods: []string{}},
	}
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","log_enabled":true}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	// log_path 留空表示使用默认位置，由节点在应用配置时解析，数据库保留空值。
	if !website.LogEnabled || website.LogPath != "" {
		t.Fatalf("website = %#v", website)
	}
	content, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	want := "access_log " + filepath.Join(logRoot, "local.test.log") + ";"
	if !strings.Contains(string(content), want) {
		t.Fatalf("config = %q, want it to contain %q", content, want)
	}
}

// TestAgentWebsiteProxiesUpdate 验证路径级代理规则随网站保存并进入 website.apply 载荷；
// 未提交 proxies 字段时保留现有规则，提交空数组表示清空，非法规则返回 400。
func TestAgentWebsiteProxiesUpdate(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, _ := testkit.EnrollAgent(t, router, true)

	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"/api/","target_type":"url","target":"http://127.0.0.1:8081","note":"API 服务"}]}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if len(website.Proxies) != 1 || website.Proxies[0].Path != "/api/" || website.Proxies[0].Note != "API 服务" {
		t.Fatalf("created website = %#v", website)
	}

	task, err := s.Store.ClaimAgentTask(t.Context(), nodeID)
	if err != nil || task == nil {
		t.Fatalf("claim task = %#v err=%v", task, err)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if len(payload[0].Proxies) != 1 || payload[0].Proxies[0].Target != "http://127.0.0.1:8081" {
		t.Fatalf("payload website = %#v", payload[0])
	}
	if err := s.Store.UpdateAgentTask(t.Context(), nodeID, task.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}

	updateURL := "/api/nodes/" + nodeID + "/websites/" + website.ID
	// 基础配置分区不提交 proxies：现有规则保留。
	response := testkit.ConsoleRequest(t, router, http.MethodPut, updateURL,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("update status=%d body=%s", response.Code, response.Body)
	}
	var updated types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Proxies) != 1 || updated.Proxies[0].Path != "/api/" {
		t.Fatalf("proxies after update without field = %#v", updated.Proxies)
	}

	// URL 代理分区提交完整列表：新增 UNIX Socket 规则并修改已有规则。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, updateURL,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[`+
			`{"path":"/api/","target_type":"url","target":"http://127.0.0.1:9001"},`+
			`{"path":"/sock","target_type":"unix","target":"/var/run/app.sock"}]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("proxies update status=%d body=%s", response.Code, response.Body)
	}
	updated = types.Website{}
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Proxies) != 2 || updated.Proxies[1].TargetType != types.WebsiteTargetUNIX {
		t.Fatalf("proxies = %#v", updated.Proxies)
	}

	// 提交空数组表示清空全部规则。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, updateURL,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("clear status=%d body=%s", response.Code, response.Body)
	}
	updated = types.Website{}
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Proxies) != 0 {
		t.Fatalf("proxies after clear = %#v", updated.Proxies)
	}
	stored, err := s.Store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil || len(stored.Proxies) != 0 {
		t.Fatalf("stored proxies = %#v err=%v", stored.Proxies, err)
	}

	// 非法规则返回 400，且不改变已保存的规则。
	invalid := []string{
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"/","target_type":"url","target":"http://127.0.0.1:8081"}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"api","target_type":"url","target":"http://127.0.0.1:8081"}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"/api/","target_type":"url","target":"http://127.0.0.1:8081"},{"path":"/api/","target_type":"url","target":"http://127.0.0.1:8082"}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"/api/","target_type":"url","target":"ftp://127.0.0.1"}]}`,
	}
	for index, body := range invalid {
		response = testkit.ConsoleRequest(t, router, http.MethodPut, updateURL, body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid proxies[%d] status=%d body=%s", index, response.Code, response.Body)
		}
	}
	stored, err = s.Store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil || len(stored.Proxies) != 0 {
		t.Fatalf("stored proxies after invalid input = %#v err=%v", stored.Proxies, err)
	}
}

// TestLocalWebsiteProxiesAppliedToConfig 确认本机节点保存规则后同步写入 location 块。
func TestLocalWebsiteProxiesAppliedToConfig(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	confDir := filepath.Join(t.TempDir(), "conf.d")
	s.Website.Manager = websiteops.WebsiteManager{
		ConfigDir: confDir,
		Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, nil
		},
	}
	node := types.Node{
		ID: "local", Name: "local", Hostname: "local-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
		Capabilities: []string{"metrics"},
		Nginx:        types.Nginx{Installed: true, Running: true, Enabled: true, InstallMethods: []string{}},
	}
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"/api/","target_type":"url","target":"http://127.0.0.1:8081","note":"API 服务"}]}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if len(website.Proxies) != 1 || website.Proxies[0].Path != "/api/" {
		t.Fatalf("website = %#v", website)
	}
	// 根路径的实际生效地址不受规则影响。
	if website.EffectiveTarget != "http://127.0.0.1:3000" {
		t.Fatalf("effective target = %q", website.EffectiveTarget)
	}
	content, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "location /api/ {") || !strings.Contains(string(content), "proxy_pass http://127.0.0.1:8081;") {
		t.Fatalf("config = %q", content)
	}

	// 规则非法时返回 400，已生效的配置保持不变。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","proxies":[{"path":"/a b","target_type":"url","target":"http://127.0.0.1:8081"}]}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid update status=%d body=%s", response.Code, response.Body)
	}
	after, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(content) {
		t.Fatalf("config changed after invalid update:\n%q", after)
	}
}

// TestAgentWebsiteRedirectsUpdate 验证重定向规则随网站保存并进入 website.apply 载荷；
// 未提交 redirects 字段时保留现有规则，提交空数组表示清空，非法规则返回 400。
func TestAgentWebsiteRedirectsUpdate(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, _ := testkit.EnrollAgent(t, router, true)

	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/old","target":"https://app.example.com/new","code":301,"preserve_query":true,"enabled":true}]}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if len(website.Redirects) != 1 || website.Redirects[0].Path != "/old" || !website.Redirects[0].PreserveQuery {
		t.Fatalf("created website = %#v", website)
	}

	task, err := s.Store.ClaimAgentTask(t.Context(), nodeID)
	if err != nil || task == nil {
		t.Fatalf("claim task = %#v err=%v", task, err)
	}
	var payload []types.Website
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil || len(payload) != 1 {
		t.Fatalf("payload = %q err=%v", task.Payload, err)
	}
	if len(payload[0].Redirects) != 1 || payload[0].Redirects[0].Target != "https://app.example.com/new" {
		t.Fatalf("payload website = %#v", payload[0])
	}
	if err := s.Store.UpdateAgentTask(t.Context(), nodeID, task.ID, "succeeded", ""); err != nil {
		t.Fatal(err)
	}

	updateURL := "/api/nodes/" + nodeID + "/websites/" + website.ID
	// 基础配置分区不提交 redirects：现有规则保留；省略 code 的新规则按 301 处理。
	response := testkit.ConsoleRequest(t, router, http.MethodPut, updateURL,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("update status=%d body=%s", response.Code, response.Body)
	}
	var updated types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Redirects) != 1 || updated.Redirects[0].Path != "/old" {
		t.Fatalf("redirects after update without field = %#v", updated.Redirects)
	}

	// 重定向分区提交完整列表：新增站内路径规则并修改已有规则。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, updateURL,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[`+
			`{"path":"/old","target":"https://app.example.com/new","code":302,"preserve_query":false,"enabled":false},`+
			`{"path":"/promo","target":"/index.html","enabled":true}]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("redirects update status=%d body=%s", response.Code, response.Body)
	}
	updated = types.Website{}
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Redirects) != 2 || updated.Redirects[0].Enabled || updated.Redirects[0].Code != 302 {
		t.Fatalf("redirects = %#v", updated.Redirects)
	}
	if updated.Redirects[1].Code != types.WebsiteRedirectPermanent {
		t.Fatalf("default code = %#v", updated.Redirects[1])
	}

	// 提交空数组表示清空全部规则。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, updateURL,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[]}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("clear status=%d body=%s", response.Code, response.Body)
	}
	updated = types.Website{}
	if err := json.Unmarshal(response.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if len(updated.Redirects) != 0 {
		t.Fatalf("redirects after clear = %#v", updated.Redirects)
	}
	stored, err := s.Store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil || len(stored.Redirects) != 0 {
		t.Fatalf("stored redirects = %#v err=%v", stored.Redirects, err)
	}

	// 非法规则返回 400，且不改变已保存的规则。
	invalid := []string{
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/","target":"https://example.com","code":301,"enabled":true}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"old","target":"https://example.com","code":301,"enabled":true}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/old","target":"https://example.com","code":301,"enabled":true},{"path":"/old","target":"https://example.com/2","code":302,"enabled":true}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/old","target":"https://example.com","code":307,"enabled":true}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/old","target":"https://example.com/new?a=1","code":301,"enabled":true}]}`,
		`{"domain":"edge.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/api/","target":"https://example.com","code":301,"enabled":true}],"proxies":[{"path":"/api/","target_type":"url","target":"http://127.0.0.1:8081"}]}`,
	}
	for index, body := range invalid {
		response = testkit.ConsoleRequest(t, router, http.MethodPut, updateURL, body)
		if response.Code != http.StatusBadRequest {
			t.Fatalf("invalid redirects[%d] status=%d body=%s", index, response.Code, response.Body)
		}
	}
	stored, err = s.Store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil || len(stored.Redirects) != 0 {
		t.Fatalf("stored redirects after invalid input = %#v err=%v", stored.Redirects, err)
	}
}

// TestLocalWebsiteRedirectsAppliedToConfig 确认本机节点保存重定向规则后同步写入精确匹配的 location。
func TestLocalWebsiteRedirectsAppliedToConfig(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	confDir := filepath.Join(t.TempDir(), "conf.d")
	s.Website.Manager = websiteops.WebsiteManager{
		ConfigDir: confDir,
		Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, nil
		},
	}
	node := types.Node{
		ID: "local", Name: "local", Hostname: "local-host",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
		Capabilities: []string{"metrics"},
		Nginx:        types.Nginx{Installed: true, Running: true, Enabled: true, InstallMethods: []string{}},
	}
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/old","target":"https://app.example.com/new","code":301,"preserve_query":true,"enabled":true},{"path":"/promo","target":"/index.html","code":302,"enabled":false}]}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if len(website.Redirects) != 2 || website.Redirects[0].Path != "/old" {
		t.Fatalf("website = %#v", website)
	}
	// 根路径的实际生效地址不受重定向规则影响。
	if website.EffectiveTarget != "http://127.0.0.1:3000" {
		t.Fatalf("effective target = %q", website.EffectiveTarget)
	}
	content, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), "location = /old {") || !strings.Contains(string(content), "return 301 https://app.example.com/new$is_args$args;") {
		t.Fatalf("config = %q", content)
	}
	// 停用规则不写入配置。
	if strings.Contains(string(content), "/promo") {
		t.Fatalf("disabled rule written to config: %q", content)
	}

	// 规则非法时返回 400，已生效的配置保持不变。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000","redirects":[{"path":"/old","target":"https://example.com/$host","code":301,"enabled":true}]}`)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("invalid update status=%d body=%s", response.Code, response.Body)
	}
	after, err := os.ReadFile(filepath.Join(confDir, "host-hive-local.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(content) {
		t.Fatalf("config changed after invalid update:\n%q", after)
	}
}
