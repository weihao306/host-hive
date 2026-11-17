package websites_test

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"host-hive/internal/server/internal/testkit"
	"host-hive/internal/server/schema"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// stubProbe 返回一个把所有目标判定为可用的探测函数，并记录被探测的网站。
func stubProbe(status string, probed *[]string) func(context.Context, []types.Website) []types.WebsiteReachabilityReport {
	return func(_ context.Context, websites []types.Website) []types.WebsiteReachabilityReport {
		reports := make([]types.WebsiteReachabilityReport, 0, len(websites))
		for _, website := range websites {
			*probed = append(*probed, website.ID)
			reports = append(reports, types.WebsiteReachabilityReport{ID: website.ID, Status: status, LatencyMS: 4})
		}
		return reports
	}
}

// TestLocalWebsiteChangeProbesReachability 确认本机节点在网站变更后立即探测，
// 响应中带回探测结果，后台采样周期也会重新探测。
func TestLocalWebsiteChangeProbesReachability(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	s.Website.Manager = websiteops.WebsiteManager{
		ConfigDir: filepath.Join(t.TempDir(), "conf.d"),
		Runner: func(_ context.Context, _ string, _ ...string) ([]byte, error) {
			return nil, nil
		},
	}
	var probed []string
	s.Website.Probe = stubProbe(types.WebsiteReachOK, &probed)
	if err := s.Store.SaveNode(t.Context(), localWebsiteNode()); err != nil {
		t.Fatal(err)
	}

	response := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/local/websites",
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:3000"}`)
	if response.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body)
	}
	var website types.Website
	if err := json.Unmarshal(response.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	if website.Reachability.Status != types.WebsiteReachOK || website.Reachability.LatencyMS != 4 || website.Reachability.CheckedAt == nil {
		t.Fatalf("create reachability = %#v", website.Reachability)
	}
	if len(probed) != 1 || probed[0] != website.ID {
		t.Fatalf("probed = %#v, want the new website", probed)
	}

	// 更新代理目标后重新探测，列表接口返回最新结果。
	probed = nil
	s.Website.Probe = stubProbe(types.WebsiteReachUnreachable, &probed)
	update := testkit.ConsoleRequest(t, router, http.MethodPut, "/api/nodes/local/websites/"+website.ID,
		`{"domain":"local.test","target_type":"url","target":"http://127.0.0.1:9000"}`)
	if update.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", update.Code, update.Body)
	}
	var updated types.Website
	if err := json.Unmarshal(update.Body.Bytes(), &updated); err != nil {
		t.Fatal(err)
	}
	if updated.Reachability.Status != types.WebsiteReachUnreachable || updated.Reachability.LatencyMS != 0 {
		t.Fatalf("update reachability = %#v", updated.Reachability)
	}
	list := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/local/websites", "")
	var websites []types.Website
	if err := json.Unmarshal(list.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("list = %s err=%v", list.Body, err)
	}
	if websites[0].Reachability.Status != types.WebsiteReachUnreachable {
		t.Fatalf("listed reachability = %#v", websites[0].Reachability)
	}

	// 采样周期使用同一个探测入口刷新本机网站的连通性。
	probed = nil
	s.Website.Probe = stubProbe(types.WebsiteReachOK, &probed)
	if err := s.Website.CheckNode(t.Context(), "local"); err != nil {
		t.Fatalf("check node websites: %v", err)
	}
	if len(probed) != 1 {
		t.Fatalf("sampler probe = %#v", probed)
	}
	// 没有网站的节点不会触发探测写入。
	if err := s.Website.CheckNode(t.Context(), "node_without_websites"); err != nil {
		t.Fatalf("check empty node: %v", err)
	}
}

// TestAgentWebsiteReachabilityRoundTrip 确认 Agent 能读取待探测目标并回报结果，
// 结果通过控制台网站列表返回给前端。
func TestAgentWebsiteReachabilityRoundTrip(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := testkit.EnrollAgent(t, router, true)

	// 没有网站时返回空列表。
	empty := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/websites", credential, "")
	if empty.Code != http.StatusOK {
		t.Fatalf("empty list status=%d body=%s", empty.Code, empty.Body)
	}
	var targets struct {
		Websites []schema.AgentWebsiteTarget `json:"websites"`
	}
	if err := json.Unmarshal(empty.Body.Bytes(), &targets); err != nil || len(targets.Websites) != 0 {
		t.Fatalf("empty targets = %s err=%v", empty.Body, err)
	}

	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://10.0.0.8:8080"}`)
	if create.Code != http.StatusAccepted {
		t.Fatalf("create status=%d body=%s", create.Code, create.Body)
	}
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}
	// Agent 节点的控制台响应不带探测结果，等待 Agent 上报。
	if website.Reachability.Status != types.WebsiteReachUnknown {
		t.Fatalf("agent create reachability = %#v", website.Reachability)
	}

	list := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/websites", credential, "")
	if list.Code != http.StatusOK {
		t.Fatalf("targets status=%d body=%s", list.Code, list.Body)
	}
	targets.Websites = nil
	if err := json.Unmarshal(list.Body.Bytes(), &targets); err != nil || len(targets.Websites) != 1 {
		t.Fatalf("targets = %s err=%v", list.Body, err)
	}
	if targets.Websites[0].ID != website.ID || targets.Websites[0].Target != "http://10.0.0.8:8080" ||
		targets.Websites[0].TargetType != types.WebsiteTargetURL {
		t.Fatalf("target = %#v", targets.Websites[0])
	}

	report := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/websites/reachability", credential,
		`{"results":[{"id":"`+website.ID+`","status":"ok","latency_ms":7}]}`)
	if report.Code != http.StatusOK {
		t.Fatalf("report status=%d body=%s", report.Code, report.Body)
	}
	console := testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites", "")
	var websites []types.Website
	if err := json.Unmarshal(console.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("console list = %s err=%v", console.Body, err)
	}
	if websites[0].Reachability.Status != types.WebsiteReachOK || websites[0].Reachability.LatencyMS != 7 ||
		websites[0].Reachability.CheckedAt == nil {
		t.Fatalf("reported reachability = %#v", websites[0].Reachability)
	}

	// 不可用结果携带错误信息返回给前端。
	down := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/websites/reachability", credential,
		`{"results":[{"id":"`+website.ID+`","status":"unreachable","error":"dial tcp 10.0.0.8:8080: i/o timeout"}]}`)
	if down.Code != http.StatusOK {
		t.Fatalf("down report status=%d body=%s", down.Code, down.Body)
	}
	console = testkit.ConsoleRequest(t, router, http.MethodGet, "/api/nodes/"+nodeID+"/websites", "")
	websites = nil
	if err := json.Unmarshal(console.Body.Bytes(), &websites); err != nil || len(websites) != 1 {
		t.Fatalf("console list = %s err=%v", console.Body, err)
	}
	if websites[0].Reachability.Status != types.WebsiteReachUnreachable ||
		!strings.Contains(websites[0].Reachability.Error, "i/o timeout") {
		t.Fatalf("down reachability = %#v", websites[0].Reachability)
	}
}

// TestAgentWebsiteReachabilityErrors 覆盖凭据、请求体和跨节点写入的错误分支。
func TestAgentWebsiteReachabilityErrors(t *testing.T) {
	s, router := testkit.NewAuthenticated(t)
	if err := s.Store.CreateEnrollment(t.Context(), "website-enroll", "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	nodeID, credential := testkit.EnrollAgent(t, router, true)
	otherID, otherCredential := testkit.EnrollAgent(t, router, true)
	create := testkit.ConsoleRequest(t, router, http.MethodPost, "/api/nodes/"+nodeID+"/websites",
		`{"domain":"edge.test","target_type":"url","target":"http://10.0.0.8:8080"}`)
	var website types.Website
	if err := json.Unmarshal(create.Body.Bytes(), &website); err != nil {
		t.Fatal(err)
	}

	// 无效凭据被拒绝。
	if response := testkit.AgentRequest(t, router, http.MethodGet, "/api/agent/websites", "bogus", ""); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized targets status=%d body=%s", response.Code, response.Body)
	}
	if response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/websites/reachability", "bogus", `{"results":[]}`); response.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized report status=%d body=%s", response.Code, response.Body)
	}

	// 请求体格式错误返回 400。
	if response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/websites/reachability", credential, `{"results":"x"}`); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid body status=%d body=%s", response.Code, response.Body)
	}

	// 其它节点的凭据无法改写本网站的探测结果。
	if response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/websites/reachability", otherCredential,
		`{"results":[{"id":"`+website.ID+`","status":"ok"}]}`); response.Code != http.StatusOK {
		t.Fatalf("cross-node report status=%d body=%s", response.Code, response.Body)
	}
	stored, err := s.Store.GetWebsite(t.Context(), nodeID, website.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.Reachability.Status != types.WebsiteReachUnknown || stored.Reachability.CheckedAt != nil {
		t.Fatalf("cross-node reachability = %#v, want untouched", stored.Reachability)
	}

	// 超出单次上报上限返回 413。
	oversized := make([]string, 0, 501)
	for index := 0; index < 501; index++ {
		oversized = append(oversized, `{"id":"site_x","status":"ok"}`)
	}
	body := `{"results":[` + strings.Join(oversized, ",") + `]}`
	if response := testkit.AgentRequest(t, router, http.MethodPut, "/api/agent/websites/reachability", credential, body); response.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized report status=%d body=%s", response.Code, response.Body)
	}
	if otherID == nodeID {
		t.Fatal("expected distinct agent nodes")
	}
}

// localWebsiteNode 返回已安装 Nginx 的本机节点，供本机网站测试使用。
func localWebsiteNode() types.Node {
	return types.Node{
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
}
