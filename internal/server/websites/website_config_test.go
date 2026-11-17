package websites_test

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/internal/testkit"
	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// newWebsiteConfigSetup 准备一个已安装 Nginx 的本机节点和一个已应用的站点，
// nginx 命令由 runner 模拟，返回 Server、路由、配置目录和网站 ID。
func newWebsiteConfigSetup(t *testing.T, runner func(context.Context, string, ...string) ([]byte, error)) (*testkit.Server, *gin.Engine, string, string) {
	t.Helper()
	s, router := testkit.NewAuthenticated(t)
	configDir := filepath.Join(t.TempDir(), "conf.d")
	s.Website.Manager = websiteops.WebsiteManager{ConfigDir: configDir, Runner: runner}
	node := types.Node{
		ID: "local", Name: "local", Hostname: "local-host", ConnectionType: "local", Status: "online",
		OS: "Linux", Arch: "amd64", Capabilities: []string{"metrics"},
		Nginx: types.Nginx{Installed: true, Running: true, Enabled: true, LogDir: "/var/log/nginx", InstallMethods: []string{}},
	}
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"app.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create website status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	return s, router, configDir, website.ID
}

func okNginxRunner(_ context.Context, _ string, _ ...string) ([]byte, error) { return nil, nil }

func decodeWebsiteConfig(t *testing.T, body []byte) types.WebsiteConfig {
	t.Helper()
	var view types.WebsiteConfig
	if err := json.Unmarshal(body, &view); err != nil {
		t.Fatalf("decode website config: %v (%s)", err, body)
	}
	return view
}

// TestGetWebsiteConfigReadsNodeFile 验证本机节点读取的是配置文件里的实际内容。
func TestGetWebsiteConfigReadsNodeFile(t *testing.T) {
	_, router, configDir, websiteID := newWebsiteConfigSetup(t, okNginxRunner)

	response := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites/"+websiteID+"/config", "")
	if response.Code != http.StatusOK {
		t.Fatalf("get config status=%d body=%s", response.Code, response.Body)
	}
	view := decodeWebsiteConfig(t, response.Body.Bytes())
	if view.Source != types.WebsiteConfigSourceFile || view.Custom {
		t.Fatalf("config view = %#v", view)
	}
	if view.Path != filepath.Join(configDir, "host-hive-app.test.conf") {
		t.Fatalf("config path = %q", view.Path)
	}
	if !strings.Contains(view.Content, "server_name app.test;") || !strings.Contains(view.Content, "proxy_pass http://127.0.0.1:3000;") {
		t.Fatalf("config content = %q", view.Content)
	}
	if view.State != types.WebsiteStateApplied {
		t.Fatalf("config state = %q", view.State)
	}

	// 配置文件被外部修改后，接口返回磁盘上的实际内容。
	if err := os.WriteFile(view.Path, []byte("server { listen 8080; }\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	response = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites/"+websiteID+"/config", "")
	if view = decodeWebsiteConfig(t, response.Body.Bytes()); view.Content != "server { listen 8080; }\n" {
		t.Fatalf("config content after external edit = %q", view.Content)
	}

	// 网站或节点不存在时返回 404。
	if response = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites/site_missing/config", ""); response.Code != http.StatusNotFound {
		t.Fatalf("missing website status=%d body=%s", response.Code, response.Body)
	}
	if response = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/node_missing/websites/"+websiteID+"/config", ""); response.Code != http.StatusNotFound {
		t.Fatalf("missing node status=%d body=%s", response.Code, response.Body)
	}
}

// TestSaveWebsiteConfigAppliesCustomContent 验证自定义配置写入文件、更新数据库并补写任务记录。
func TestSaveWebsiteConfigAppliesCustomContent(t *testing.T) {
	s, router, configDir, websiteID := newWebsiteConfigSetup(t, okNginxRunner)
	content := "server {\r\n    listen 8080;\r\n    server_name app.test;\r\n}\r\n"

	response := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":`+jsonString(content)+`}`)
	if response.Code != http.StatusOK {
		t.Fatalf("save config status=%d body=%s", response.Code, response.Body)
	}
	view := decodeWebsiteConfig(t, response.Body.Bytes())
	if !view.Custom || view.Source != types.WebsiteConfigSourceFile || view.TaskID != "" {
		t.Fatalf("saved config view = %#v", view)
	}
	if view.Content != "server {\n    listen 8080;\n    server_name app.test;\n}\n" {
		t.Fatalf("saved content = %q", view.Content)
	}
	onDisk, err := os.ReadFile(filepath.Join(configDir, "host-hive-app.test.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if string(onDisk) != view.Content {
		t.Fatalf("config file = %q, want %q", onDisk, view.Content)
	}
	stored, err := s.Store.GetWebsite(t.Context(), "local", websiteID)
	if err != nil || stored.CustomConfig != view.Content {
		t.Fatalf("stored custom config = %q, err = %v", stored.CustomConfig, err)
	}
	if stored.State != types.WebsiteStateApplied || stored.Error != "" {
		t.Fatalf("stored website = %#v", stored)
	}

	// 编辑配置文件在任务日志中留下 config 操作记录。
	tasks, err := s.Store.ListAgentTasks(t.Context(), "local")
	if err != nil || len(tasks) != 2 {
		t.Fatalf("tasks = %#v, err = %v", tasks, err)
	}
	if tasks[0].Method != types.WebsiteTaskMethod(types.WebsiteOpConfig, "app.test") || tasks[0].Status != "succeeded" {
		t.Fatalf("config task = %#v", tasks[0])
	}

	// 基础配置表单更新保留自定义配置内容。
	response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID,
		`{"domain":"app.test","target_type":"url","target":"http://127.0.0.1:4000","proxy_host":"$host","log_enabled":false,"enabled":true}`)
	if response.Code != http.StatusOK {
		t.Fatalf("update website status=%d body=%s", response.Code, response.Body)
	}
	stored, err = s.Store.GetWebsite(t.Context(), "local", websiteID)
	if err != nil || stored.CustomConfig != view.Content || stored.Target != "http://127.0.0.1:4000" {
		t.Fatalf("website after basic update = %#v, err = %v", stored, err)
	}
}

// TestSaveWebsiteConfigValidationFailureKeepsContent 验证 nginx -t 失败时返回 422 与出错行号，
// 并且数据库与配置文件都保持原状。
func TestSaveWebsiteConfigValidationFailureKeepsContent(t *testing.T) {
	s, router, configDir, websiteID := newWebsiteConfigSetup(t, okNginxRunner)
	path := filepath.Join(configDir, "host-hive-app.test.conf")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	output := `nginx: [emerg] unknown directive "foo" in ` + path + `:5
nginx: configuration file /etc/nginx/nginx.conf test failed
`
	s.Website.Manager.Runner = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-t" {
			return []byte(output), errors.New("exit status 1")
		}
		return nil, nil
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":"server {\n    foo bar;\n}\n"}`)
	if response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("invalid config status=%d body=%s", response.Code, response.Body)
	}
	var failure struct {
		Error string `json:"error"`
		Line  int    `json:"line"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.Line != 5 || !strings.Contains(failure.Error, "unknown directive") {
		t.Fatalf("failure body = %#v", failure)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("config file changed after failure: %q (want %q), err = %v", after, before, err)
	}
	stored, err := s.Store.GetWebsite(t.Context(), "local", websiteID)
	if err != nil || stored.CustomConfig != "" || stored.State != types.WebsiteStateApplied {
		t.Fatalf("stored website after failure = %#v, err = %v", stored, err)
	}
	tasks, err := s.Store.ListAgentTasks(t.Context(), "local")
	if err != nil || len(tasks) != 2 {
		t.Fatalf("tasks = %#v, err = %v", tasks, err)
	}
	if tasks[0].Status != "failed" || !strings.Contains(tasks[0].Error, "nginx -t failed") ||
		tasks[0].Method != types.WebsiteTaskMethod(types.WebsiteOpConfig, "app.test") {
		t.Fatalf("failed config task = %#v", tasks[0])
	}

	// 非校验类失败（例如 reload 失败）返回 500。
	s.Website.Manager.Runner = func(_ context.Context, _ string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "-s" {
			return []byte("reload denied"), errors.New("exit status 1")
		}
		return nil, nil
	}
	response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":"server {\n    listen 8080;\n}\n"}`)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("reload failure status=%d body=%s", response.Code, response.Body)
	}
	after, err = os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("config file changed after reload failure: %q (want %q), err = %v", after, before, err)
	}
}

// TestSaveWebsiteConfigResetAndErrors 验证空内容恢复自动生成，以及各类请求错误的状态码。
func TestSaveWebsiteConfigResetAndErrors(t *testing.T) {
	_, router, configDir, websiteID := newWebsiteConfigSetup(t, okNginxRunner)
	save := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":"server {\n    listen 8080;\n}\n"}`)
	if save.Code != http.StatusOK {
		t.Fatalf("save config status=%d body=%s", save.Code, save.Body)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config", `{"content":"  \n "}`)
	if response.Code != http.StatusOK {
		t.Fatalf("reset config status=%d body=%s", response.Code, response.Body)
	}
	view := decodeWebsiteConfig(t, response.Body.Bytes())
	if view.Custom || view.Content == "" || !strings.Contains(view.Content, "proxy_pass http://127.0.0.1:3000;") {
		t.Fatalf("config after reset = %#v", view)
	}
	onDisk, err := os.ReadFile(filepath.Join(configDir, "host-hive-app.test.conf"))
	if err != nil || string(onDisk) != view.Content {
		t.Fatalf("config file after reset = %q, want %q, err = %v", onDisk, view.Content, err)
	}

	// 请求体格式错误返回 400。
	if response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config", `{"content":`); response.Code != http.StatusBadRequest {
		t.Fatalf("malformed body status=%d body=%s", response.Code, response.Body)
	}
	// 包含 NUL 字节的内容返回 400。
	if response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":"server {\u0000}"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("nul content status=%d body=%s", response.Code, response.Body)
	}
	// 超出大小限制返回 413。
	if response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":"`+strings.Repeat("a", (64<<10)+1)+`"}`); response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized content status=%d body=%s", response.Code, response.Body)
	}
	// 网站不存在返回 404。
	if response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/site_missing/config", `{"content":""}`); response.Code != http.StatusNotFound {
		t.Fatalf("missing website status=%d body=%s", response.Code, response.Body)
	}
}

// TestSaveWebsiteConfigForDisabledSite 验证停用站点保存自定义配置时不生成文件，返回预览内容。
func TestSaveWebsiteConfigForDisabledSite(t *testing.T) {
	_, router, configDir, websiteID := newWebsiteConfigSetup(t, okNginxRunner)
	disable := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID,
		`{"domain":"app.test","target_type":"url","target":"http://127.0.0.1:3000","log_enabled":false,"enabled":false}`)
	if disable.Code != http.StatusOK {
		t.Fatalf("disable website status=%d body=%s", disable.Code, disable.Body)
	}
	if _, err := os.Stat(filepath.Join(configDir, "host-hive-app.test.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled site config file err = %v", err)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":"server {\n    listen 8080;\n}\n"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("save config status=%d body=%s", response.Code, response.Body)
	}
	view := decodeWebsiteConfig(t, response.Body.Bytes())
	if !view.Custom || view.Source != types.WebsiteConfigSourcePreview || view.Content != "server {\n    listen 8080;\n}\n" {
		t.Fatalf("disabled site config view = %#v", view)
	}
	if _, err := os.Stat(filepath.Join(configDir, "host-hive-app.test.conf")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disabled site config file created: err = %v", err)
	}

	response = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites/"+websiteID+"/config", "")
	if view = decodeWebsiteConfig(t, response.Body.Bytes()); view.Source != types.WebsiteConfigSourcePreview || !view.Custom {
		t.Fatalf("disabled site config after reload = %#v", view)
	}

	// 重新启用站点后写入自定义内容。
	if response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID,
		`{"domain":"app.test","target_type":"url","target":"http://127.0.0.1:3000","log_enabled":false,"enabled":true}`); response.Code != http.StatusOK {
		t.Fatalf("enable website status=%d body=%s", response.Code, response.Body)
	}
	onDisk, err := os.ReadFile(filepath.Join(configDir, "host-hive-app.test.conf"))
	if err != nil || string(onDisk) != "server {\n    listen 8080;\n}\n" {
		t.Fatalf("config file after enable = %q, err = %v", onDisk, err)
	}
}

// TestAgentWebsiteConfigSaveQueuesTask 验证 Agent 节点的配置文件保存排队 website.apply，
// 载荷携带自定义内容，读取接口返回控制中心保存的期望配置。
func TestAgentWebsiteConfigSaveQueuesTask(t *testing.T) {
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
	configURL := "/api/nodes/" + nodeID + "/websites/" + website.ID + "/config"

	// 先完成创建任务，之后领取到的才是编辑配置文件的任务。
	claimWebsiteTask(t, router, credential, types.WebsiteTaskMethod(types.WebsiteOpCreate, "edge.test"))

	response := testkit.ConsoleRequest(t, router, http.MethodGet, configURL, "")
	if response.Code != http.StatusOK {
		t.Fatalf("get config status=%d body=%s", response.Code, response.Body)
	}
	view := decodeWebsiteConfig(t, response.Body.Bytes())
	if view.Source != types.WebsiteConfigSourceSaved || view.Custom || view.Path != "host-hive-edge.test.conf" {
		t.Fatalf("agent config view = %#v", view)
	}
	if !strings.Contains(view.Content, "server_name edge.test;") {
		t.Fatalf("agent config content = %q", view.Content)
	}

	response = testkit.ConsoleRequest(t, router, http.MethodPut, configURL, `{"content":"server {\n    listen 8080;\n}\n"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("save config status=%d body=%s", response.Code, response.Body)
	}
	saved := decodeWebsiteConfig(t, response.Body.Bytes())
	if saved.TaskID == "" || saved.State != types.WebsiteStatePending || !saved.Custom || saved.Content != "server {\n    listen 8080;\n}\n" {
		t.Fatalf("saved agent config = %#v", saved)
	}

	claimed := claimWebsiteTask(t, router, credential, types.WebsiteTaskMethod(types.WebsiteOpConfig, "edge.test"))
	var payload []types.Website
	if err := json.Unmarshal([]byte(claimed.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) != 1 || payload[0].CustomConfig != "server {\n    listen 8080;\n}\n" {
		t.Fatalf("payload = %#v", payload)
	}

	// Agent 回报失败后站点标记异常并保留错误信息。
	report := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/tasks/"+claimed.ID, credential,
		`{"status":"failed","error":"nginx -t failed: unexpected }"}`)
	if report.Code != http.StatusOK {
		t.Fatalf("report status=%d body=%s", report.Code, report.Body)
	}
	stored, err := s.Store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil || stored.State != types.WebsiteStateError || !strings.Contains(stored.Error, "nginx -t failed") {
		t.Fatalf("website after failed apply = %#v, err = %v", stored, err)
	}
	response = testkit.ConsoleRequest(t, router, http.MethodGet, configURL, "")
	if view = decodeWebsiteConfig(t, response.Body.Bytes()); view.State != types.WebsiteStateError || !strings.Contains(view.Error, "nginx -t failed") {
		t.Fatalf("config view after failure = %#v", view)
	}
}

// TestWebsiteConfigRequiresNginx 验证未安装 Nginx 的节点读写配置文件都返回 422。
func TestWebsiteConfigRequiresNginx(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	node := types.Node{
		ID: "local", Name: "local", Hostname: "local-host", ConnectionType: "local", Status: "online",
		OS: "Linux", Arch: "amd64", Capabilities: []string{"metrics"},
		Nginx: types.Nginx{Installed: false, InstallMethods: []string{}},
	}
	if err := s.Store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
	website := types.Website{
		ID: "site_local1", NodeID: "local", Domain: "app.test", TargetType: types.WebsiteTargetURL,
		Target: "http://127.0.0.1:3000", ProxyHost: "$host", Enabled: true, State: types.WebsiteStateApplied,
		Reachability: types.WebsiteReachability{Status: types.WebsiteReachUnknown},
	}
	if err := s.Store.CreateWebsite(t.Context(), website); err != nil {
		t.Fatal(err)
	}
	url := "/api/nodes/local/websites/" + website.ID + "/config"
	if response := testkit.ConsoleRequest(t, router, http.MethodGet, url, ""); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("get config status=%d body=%s", response.Code, response.Body)
	}
	if response := testkit.ConsoleRequest(t, router, http.MethodPut, url, `{"content":"server {}"}`); response.Code != http.StatusUnprocessableEntity {
		t.Fatalf("save config status=%d body=%s", response.Code, response.Body)
	}
}

// storage.AgentTask 是 Agent 领取到的 website.apply 任务。
// claimWebsiteTask 领取下一个 Agent 任务并校验类型与 Method。
func claimWebsiteTask(t *testing.T, router http.Handler, credential, method string) storage.AgentTask {
	t.Helper()
	response := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/tasks/next", credential, "")
	if response.Code != http.StatusOK {
		t.Fatalf("claim task status=%d body=%s", response.Code, response.Body)
	}
	var claimed struct {
		Task *storage.AgentTask `json:"task"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &claimed); err != nil || claimed.Task == nil {
		t.Fatalf("claim = %s err=%v", response.Body, err)
	}
	if claimed.Task.Type != types.AgentTaskWebsiteApply || claimed.Task.Method != method {
		t.Fatalf("claimed task = %#v, want method %q", claimed.Task, method)
	}
	return *claimed.Task
}

// jsonString 把字符串编码为 JSON 字面量，便于在请求体中携带换行。
func jsonString(value string) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return string(encoded)
}

// startWebsiteListener 返回一个接受并立即关闭连接的 TCP 监听器，供连通性探测测试使用。
func startWebsiteListener(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener.(*net.TCPListener)
}

// TestWebsiteListShowsConfigFileTarget 验证修改配置文件里的转发地址后，网站列表展示配置中的
// 地址并按该地址探测连通性，网站记录中的 target 保持不变。
func TestWebsiteListShowsConfigFileTarget(t *testing.T) {
	_, router, _, websiteID := newWebsiteConfigSetup(t, okNginxRunner)
	// 先把网站记录的目标改成必然连接失败的地址：探测成功即说明用的是配置文件里的地址。
	update := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID,
		`{"domain":"app.test","target_type":"url","target":"http://127.0.0.1:1","log_enabled":false,"enabled":true}`)
	if update.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", update.Code, update.Body)
	}
	listener := startWebsiteListener(t)
	upstream := "http://" + listener.Addr().String()
	content := "server {\n    listen 8080;\n    location / {\n        proxy_pass " + upstream + ";\n    }\n}\n"

	response := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config",
		`{"content":`+jsonString(content)+`}`)
	if response.Code != http.StatusOK {
		t.Fatalf("save config status=%d body=%s", response.Code, response.Body)
	}
	// 保存响应直接带回实际生效的转发地址，页面无需重新拉取网站详情。
	if saved := decodeWebsiteConfig(t, response.Body.Bytes()); saved.EffectiveTarget != upstream ||
		saved.EffectiveTargetType != types.WebsiteTargetURL {
		t.Fatalf("saved config view = %#v", saved)
	}

	list := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites", "")
	var websites []types.Website
	if err := json.Unmarshal(list.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("list = %s err=%v", list.Body, err)
	}
	listed := websites[0]
	if listed.EffectiveTarget != upstream || listed.EffectiveTargetType != types.WebsiteTargetURL {
		t.Fatalf("listed effective target = %#v", listed)
	}
	if listed.Target != "http://127.0.0.1:1" {
		t.Fatalf("listed record target changed = %#v", listed)
	}
	// 保存配置文件后立即探测的是配置中的地址，因此结果为可用。
	if listed.Reachability.Status != types.WebsiteReachOK {
		t.Fatalf("listed reachability = %#v", listed.Reachability)
	}

	detail := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites/"+websiteID, "")
	var website types.Website
	if err := json.Unmarshal(detail.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if website.EffectiveTarget != upstream || website.Target != "http://127.0.0.1:1" {
		t.Fatalf("detail = %#v", website)
	}

	// 恢复自动生成后，生效地址回到网站记录中的目标。
	if response = testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+websiteID+"/config", `{"content":""}`); response.Code != http.StatusOK {
		t.Fatalf("reset config status=%d body=%s", response.Code, response.Body)
	}
	list = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites", "")
	websites = nil
	if err := json.Unmarshal(list.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("list after reset = %s err=%v", list.Body, err)
	}
	if websites[0].EffectiveTarget != "http://127.0.0.1:1" || websites[0].CustomConfig != "" {
		t.Fatalf("website after reset = %#v", websites[0])
	}
}

// TestAgentWebsiteTargetsUseConfigFileTarget 验证 Agent 节点保存配置文件后，下发给 Agent 的
// 探测目标和控制台列表都使用配置中的转发地址。
func TestAgentWebsiteTargetsUseConfigFileTarget(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := testkit.EnrollAgent(t, router, true)
	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://10.0.0.8:8080"}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/"+nodeID+"/websites/"+website.ID+"/config",
		`{"content":"server {\n    location / {\n        proxy_pass http://unix:/run/edge.sock:;\n    }\n}\n"}`)
	if response.Code != http.StatusAccepted {
		t.Fatalf("save config status=%d body=%s", response.Code, response.Body)
	}
	agentSaved := decodeWebsiteConfig(t, response.Body.Bytes())
	if agentSaved.EffectiveTargetType != types.WebsiteTargetUNIX || agentSaved.EffectiveTarget != "/run/edge.sock" {
		t.Fatalf("saved agent config = %#v", agentSaved)
	}

	list := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/websites", credential, "")
	var targets struct {
		Websites []schema.AgentWebsiteTarget `json:"websites"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &targets); err != nil || len(targets.Websites) != 1 {
		t.Fatalf("targets = %s err=%v", list.Body, err)
	}
	if targets.Websites[0].TargetType != types.WebsiteTargetUNIX || targets.Websites[0].Target != "/run/edge.sock" {
		t.Fatalf("agent target = %#v", targets.Websites[0])
	}

	console := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites", "")
	var websites []types.Website
	if err := json.Unmarshal(console.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("console list = %s err=%v", console.Body, err)
	}
	if websites[0].EffectiveTargetType != types.WebsiteTargetUNIX || websites[0].EffectiveTarget != "/run/edge.sock" ||
		websites[0].Target != "http://10.0.0.8:8080" {
		t.Fatalf("console website = %#v", websites[0])
	}
}
