package monitoring

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// testServer opens a fresh store and wires the feature with a refresh fake counting
// enable-time sample calls and a wake counter counting pull-channel wakeups.
type testServer struct {
	handler      *Handler
	store        *storage.Store
	refreshCalls int
	wakeCalls    int
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	store, err := storage.Open(t.TempDir() + "/monitoring.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := &testServer{}
	s.handler = New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), func(context.Context) error {
		s.refreshCalls++
		return nil
	}, func(string) { s.wakeCalls++ })
	s.handler.Wait = 5 * time.Second
	s.store = store
	return s
}

// seedNodes stores a local node and an Agent node used by the routes under test.
func seedNodes(t *testing.T, s *testServer) {
	t.Helper()
	ctx := t.Context()
	local := types.Node{ID: "local", Name: "local", Hostname: "box.local", ConnectionType: "local", Status: "online", OS: "Linux", Arch: "x86_64"}
	if err := s.store.SaveNode(ctx, local); err != nil {
		t.Fatalf("store local node: %v", err)
	}
	agent := types.Node{ID: "agent-1", Name: "edge", Hostname: "edge", ConnectionType: "agent", Status: "online", OS: "Linux", Arch: "x86_64"}
	if err := s.store.SaveNode(ctx, agent); err != nil {
		t.Fatalf("store agent node: %v", err)
	}
}

// newRouter mounts the feature behind a session gate mirroring the console group.
func newRouter(s *testServer) *gin.Engine {
	r := gin.New()
	r.Use(gin.Recovery())
	api := r.Group("/api", func(c *gin.Context) {
		cookie, err := c.Cookie(auth.CookieName)
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if _, ok := s.store.SessionUsername(c.Request.Context(), cookie); !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	s.handler.Register(api)
	r.GET("/api/agent/monitoring", s.handler.ListAgentMonitoring)
	r.PUT("/api/agent/monitoring", s.handler.ReportAgentMonitoring)
	return r
}

// sessionRequest sends an authenticated console request; for write verbs it also
// carries the same-origin Origin matching the test Host.
func sessionRequest(t *testing.T, s *testServer, method string, target string, body string) *httptest.ResponseRecorder {
	t.Helper()
	s.store.DeleteSession(t.Context(), "test-session")
	s.store.DeleteSession(t.Context(), "test-session")
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
	if method != "GET" {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://example.com")
	}
	res := httptest.NewRecorder()
	newRouter(s).ServeHTTP(res, req)
	return res
}

// appendLocalSample stores one history sample for the local node; as the first
// sample it has no previous row so CPU usage is a gap by design, and without
// certificates the storage sentinel row value must never reach clients.
func appendLocalSample(t *testing.T, s *testServer) {
	t.Helper()
	node := types.Node{ID: "local"}
	node.Metrics = types.Metrics{
		LoadAverage:   []float64{0.1, 0.2, 0.3},
		MemoryTotal:   1000,
		MemoryUsed:    500,
		DiskTotal:     900,
		DiskUsed:      300,
		CPUTicksTotal: 100000,
		CPUTicksIdle:  90000,
	}
	if err := s.store.AppendMetricHistory(t.Context(), node); err != nil {
		t.Fatalf("append sample: %v", err)
	}
}

// TestStatusReportsEnabledAndRetention verifies the default-enabled status with the
// retention policy as data and zero coverage counts.
func TestStatusReportsEnabledAndRetention(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	res := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/status", "")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", res.Code, res.Body.String())
	}
	var doc struct {
		NodeID    string                    `json:"node_id"`
		Enabled   bool                      `json:"enabled"`
		Retention types.MonitoringRetention `json:"retention"`
		Coverage  types.MonitoringCoverage  `json:"coverage"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if doc.NodeID != "local" || !doc.Enabled {
		t.Errorf("status doc = node %q enabled %v, want local enabled", doc.NodeID, doc.Enabled)
	}
	if doc.Retention.DetailHours != 24 || doc.Retention.AggregateBucketHours != 1 || doc.Retention.AggregateDays != 7 {
		t.Errorf("retention = %+v, want 24/1/7", doc.Retention)
	}
	// Saving the node snapshot already appends one history row (default-enabled
	// hook), so coverage reports exactly that seed sample.
	if doc.Coverage.SamplesCount != 1 || doc.Coverage.AggregatesCount != 0 || doc.Coverage.SamplesFirst == "" || doc.Coverage.SamplesLast == "" {
		t.Errorf("coverage = %+v, want one seeded sample", doc.Coverage)
	}
}

// TestUnauthenticatedRequestsRejected verifies every route keeps the 401 gate.
func TestUnauthenticatedRequestsRejected(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	router := newRouter(s)
	for _, spec := range []struct {
		method string
		target string
		body   string
	}{
		{"GET", "/api/nodes/local/monitoring/status", ""},
		{"GET", "/api/nodes/local/monitoring/trends?range=1h", ""},
		{"GET", "/api/nodes/local/monitoring/export?range=1h&format=csv", ""},
		{"POST", "/api/nodes/local/monitoring/cleanup", "{}"},
		{"PUT", "/api/nodes/local/monitoring", "{\"enabled\":true}"},
	} {
		req := httptest.NewRequest(spec.method, spec.target, strings.NewReader(spec.body))
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		if res.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", spec.method, spec.target, res.Code)
		}
	}
}

// TestUnknownNodeStatusNotFound verifies unknown ids keep 404.
func TestUnknownNodeStatusNotFound(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	res := sessionRequest(t, s, "GET", "/api/nodes/missing-node/monitoring/status", "")
	if res.Code != http.StatusNotFound {
		t.Fatalf("unknown node status = %d body = %s, want 404", res.Code, res.Body.String())
	}
}

// enrollAgent creates one real enrollment and enrolls an Agent node so pull-channel
// routes can authenticate with its Bearer credential and resolve the node id.
var enrollCounter int

func enrollAgent(t *testing.T, s *testServer) (string, string) {
	t.Helper()
	ctx := t.Context()
	enrollCounter = enrollCounter + 1
	token := fmt.Sprintf("enroll-%d", enrollCounter)
	if err := s.store.CreateEnrollment(ctx, token, "batch", time.Now().Add(time.Hour)); err != nil {
		t.Fatalf("create enrollment: %v", err)
	}
	proposed := types.Node{Name: "edge", Hostname: "edge", OS: "Linux", Arch: "x86_64"}
	nodeID, credential, err := s.store.EnrollAgent(ctx, token, proposed)
	if err != nil {
		t.Fatalf("enroll agent: %v", err)
	}
	return nodeID, credential
}

// agentPull asks the Agent endpoint for its pending monitoring requests.
func agentPull(t *testing.T, s *testServer, credential string) []types.AgentMonitoringRequest {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/agent/monitoring", nil)
	req.Header.Set("Authorization", "Bearer "+credential)
	res := httptest.NewRecorder()
	newRouter(s).ServeHTTP(res, req)
	if res.Code != http.StatusOK {
		t.Fatalf("agent pull = %d body = %s, want 200", res.Code, res.Body.String())
	}
	var doc struct {
		Requests []types.AgentMonitoringRequest `json:"requests"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode pull: %v body = %s", err, res.Body.String())
	}
	return doc.Requests
}

// awaitAgentPull polls until the console-side request becomes visible (the handler
// registers before blocking, so one or two short rounds are enough).
func awaitAgentPull(t *testing.T, s *testServer, credential string) []types.AgentMonitoringRequest {
	t.Helper()
	for attempt := 0; attempt < 50; attempt++ {
		requests := agentPull(t, s, credential)
		if len(requests) > 0 {
			return requests
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("agent never saw the pushed monitoring request")
	return []types.AgentMonitoringRequest{}
}

// agentReport delivers one result batch over the report endpoint.
func agentReport(t *testing.T, s *testServer, credential string, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("PUT", "/api/agent/monitoring", strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+credential)
	req.Header.Set("Content-Type", "application/json")
	res := httptest.NewRecorder()
	newRouter(s).ServeHTTP(res, req)
	return res
}

// TestAgentStatusRoundTrip drives one status query through the pull channel:
// the console request pushes a req_... request id and wakes the node; the Agent
// pulls it and reports coverage from its own metrics database; the waiting console
// side answers the status document. No history row enters the main database.
func TestAgentStatusRoundTrip(t *testing.T) {
	s := newTestServer(t)
	s.handler.Wait = 5 * time.Second
	nodeID, credential := enrollAgent(t, s)
	statusDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		statusDone <- sessionRequest(t, s, "GET", "/api/nodes/"+nodeID+"/monitoring/status", "")
	}()
	requests := awaitAgentPull(t, s, credential)
	if len(requests) != 1 {
		t.Fatalf("pending requests = %d, want 1", len(requests))
	}
	request := requests[0]
	if request.Kind != types.AgentMonitoringStatus {
		t.Errorf("kind = %q, want status", request.Kind)
	}
	if !strings.HasPrefix(request.ID, "req_") || len(request.ID) != 20 {
		t.Errorf("request id = %q, want req_ plus 16 hex chars", request.ID)
	}
	if s.wakeCalls < 1 {
		t.Errorf("wake callback calls = %d, want at least 1", s.wakeCalls)
	}
	mainBefore, err := s.store.GetMetricCoverage(t.Context(), nodeID)
	if err != nil || mainBefore.SamplesCount != 0 {
		t.Fatalf("main database coverage = %+v err = %v, want no history for agent nodes", mainBefore, err)
	}
	reported := agentReport(t, s, credential, `{"results":[{"id":"`+request.ID+`","kind":"status","ok":true,"coverage":{"samples_count":3,"samples_first":"2026-01-01T00:00:00Z","samples_last":"2026-01-02T00:00:00Z"}}]}`)
	if reported.Code != http.StatusOK {
		t.Fatalf("report = %d body = %s", reported.Code, reported.Body.String())
	}
	var statusRes *httptest.ResponseRecorder
	select {
		case statusRes = <-statusDone:
		case <-time.After(5 * time.Second):
			t.Fatal("console status request did not complete after the report")
	}
	if statusRes.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", statusRes.Code, statusRes.Body.String())
	}
	var doc struct {
		NodeID    string                    `json:"node_id"`
		Enabled   bool                      `json:"enabled"`
		Coverage  types.MonitoringCoverage  `json:"coverage"`
	}
	if err := json.Unmarshal(statusRes.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	if doc.NodeID != nodeID || !doc.Enabled || doc.Coverage.SamplesCount != 3 || doc.Coverage.SamplesFirst == "" {
		t.Errorf("status doc = %+v, want node enabled with the reported coverage", doc)
	}
	if left := agentPull(t, s, credential); len(left) != 0 {
		t.Fatalf("leftover requests = %d, want 0 after serving", len(left))
	}
}

// TestAgentTrendsRoundTripAndCaps covers trends through the channel: a second,
// different node must not see or satisfy the request; an over-cap inbound trend
// payload answers 400 and leaves the request pending; a valid report keeps null
// CPU gaps and the truncated marker in the console response.
func TestAgentTrendsRoundTripAndCaps(t *testing.T) {
	s := newTestServer(t)
	s.handler.Wait = 5 * time.Second
	_, otherCredential := enrollAgent(t, s)
	nodeID, credential := enrollAgent(t, s)
	trendsDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		trendsDone <- sessionRequest(t, s, "GET", "/api/nodes/"+nodeID+"/monitoring/trends?range=6h", "")
	}()
	requests := awaitAgentPull(t, s, credential)
	if len(requests) != 1 || requests[0].Kind != types.AgentMonitoringTrends || requests[0].Range != "6h" || requests[0].Interval != "raw" {
		t.Fatalf("pushed request = %+v, want one raw trends window 6h", requests)
	}
	requestID := requests[0].ID
	// The other node never sees or satisfies this node's request.
	if other := agentPull(t, s, otherCredential); len(other) != 0 {
		t.Fatalf("other node sees %d requests, want 0", len(other))
	}
	if agentReport(t, s, otherCredential, `{"results":[{"id":"`+requestID+`","kind":"status","ok":true}]}`).Code != http.StatusOK {
		t.Fatal("foreign report should still answer 200")
	}
	if again := agentPull(t, s, credential); len(again) != 1 || again[0].ID != requestID {
		t.Fatalf("request after foreign report = %+v, want the same id still pending", again)
	}
	// An inbound payload above the cap is rejected with 400 (not silently cut).
	var hugeSamples string
	for index := 0; index <= maxAgentReportedSamples; index++ {
		if hugeSamples != "" {
			hugeSamples = hugeSamples + ","
		}
		hugeSamples = hugeSamples + `{"t":"2026-01-01T00:00:00Z","load":[],"memory_used":0,"disk_used":0}`
	}
	oversized := agentReport(t, s, credential, `{"results":[{"id":"`+requestID+`","kind":"trends","ok":true,"samples":[`+hugeSamples+`]}]}`)
	if oversized.Code != http.StatusBadRequest || !strings.Contains(oversized.Body.String(), "trend payload too large") {
		t.Fatalf("over-cap report = %d body = %s", oversized.Code, oversized.Body.String())
	}
	reported := agentReport(t, s, credential, `{"results":[{"id":"`+requestID+`","kind":"trends","ok":true,"truncated":true,"samples":[{"t":"2026-01-01T00:00:00Z","load":[],"memory_used":0,"disk_used":0},{"t":"2026-01-01T00:00:30Z","cpu_usage":12.5,"load":[0.1,0.2,0.3],"memory_used":500,"disk_used":300}]}]}`)
	if reported.Code != http.StatusOK {
		t.Fatalf("report = %d body = %s", reported.Code, reported.Body.String())
	}
	var trendsRes *httptest.ResponseRecorder
	select {
		case trendsRes = <-trendsDone:
		case <-time.After(5 * time.Second):
			t.Fatal("console trends request did not complete after the report")
	}
	if trendsRes.Code != http.StatusOK {
		t.Fatalf("trends = %d body = %s", trendsRes.Code, trendsRes.Body.String())
	}
	body := trendsRes.Body.String()
	if !strings.Contains(body, "\"truncated\":true") || !strings.Contains(body, "cpu_usage\":null") {
		t.Fatalf("trends body = %s, want truncated marker and null CPU gap preserved", body)
	}
}

// TestAgentCleanupRoundTrip answers the manual fold/drop request with counts from
// the node-local database; the console response mirrors them verbatim.
func TestAgentCleanupRoundTrip(t *testing.T) {
	s := newTestServer(t)
	s.handler.Wait = 5 * time.Second
	nodeID, credential := enrollAgent(t, s)
	cleanupDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		cleanupDone <- sessionRequest(t, s, "POST", "/api/nodes/"+nodeID+"/monitoring/cleanup", "{}")
	}()
	requests := awaitAgentPull(t, s, credential)
	if len(requests) != 1 || requests[0].Kind != types.AgentMonitoringCleanup {
		t.Fatalf("pushed request = %+v, want one cleanup", requests)
	}
	reported := agentReport(t, s, credential, `{"results":[{"id":"`+requests[0].ID+`","kind":"cleanup","ok":true,"detail_removed":4,"aggregate_buckets_folded":2,"aggregate_removed":1}]}`)
	if reported.Code != http.StatusOK {
		t.Fatalf("report = %d body = %s", reported.Code, reported.Body.String())
	}
	var cleanupRes *httptest.ResponseRecorder
	select {
		case cleanupRes = <-cleanupDone:
		case <-time.After(5 * time.Second):
			t.Fatal("console cleanup request did not complete after the report")
	}
	if cleanupRes.Code != http.StatusOK || !strings.Contains(cleanupRes.Body.String(), "\"detail_removed\":4") || !strings.Contains(cleanupRes.Body.String(), "aggregate_buckets_folded\":2") {
		t.Fatalf("cleanup = %d body = %s", cleanupRes.Code, cleanupRes.Body.String())
	}
}

// TestAgentPullTimeoutAnswers504 verifies a node that never reports answers 504
// with the unavailable gap text, and its request expires from the registry.
func TestAgentPullTimeoutAnswers504(t *testing.T) {
	s := newTestServer(t)
	s.handler.Wait = 60 * time.Millisecond
	nodeID, credential := enrollAgent(t, s)
	res := sessionRequest(t, s, "GET", "/api/nodes/"+nodeID+"/monitoring/status", "")
	if res.Code != http.StatusGatewayTimeout {
		t.Fatalf("unanswered status = %d body = %s, want 504", res.Code, res.Body.String())
	}
	if !strings.Contains(res.Body.String(), "节点未响应") {
		t.Errorf("timeout body = %s, want the node-not-responding gap text", res.Body.String())
	}
	if left := agentPull(t, s, credential); len(left) != 0 {
		t.Fatalf("expired requests still listed = %d, want 0", len(left))
	}
}

// TestAgentRequestCancellationHonored verifies a client-side cancel ends the wait
// early instead of holding for the full Wait.
func TestAgentRequestCancellationHonored(t *testing.T) {
	s := newTestServer(t)
	s.handler.Wait = 10 * time.Second
	nodeID, credential := enrollAgent(t, s)
	s.store.DeleteSession(t.Context(), "test-session")
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	canceledContext, cancelRequested := context.WithCancel(t.Context())
	var cancelRes = httptest.NewRecorder()
	raw := httptest.NewRequest("GET", "/api/nodes/"+nodeID+"/monitoring/status", nil).WithContext(canceledContext)
	raw.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
	serveDone := make(chan struct{})
	go func() {
		newRouter(s).ServeHTTP(cancelRes, raw)
		close(serveDone)
	}()
	awaitAgentPull(t, s, credential)
	cancelRequested()
	select {
		case <-serveDone:
		case <-time.After(5 * time.Second):
			t.Fatal("canceled request did not stop waiting")
	}
	if cancelRes.Code != http.StatusGatewayTimeout || !strings.Contains(cancelRes.Body.String(), "请求已取消") {
		t.Fatalf("canceled response = %d body = %s", cancelRes.Code, cancelRes.Body.String())
	}
}

// TestSettingsToggleAndEnableSample verifies the PUT switch semantics: bad body
// 400, disabling keeps history and skips appends, enabling samples once through
// the refresh callback.
func TestSettingsToggleAndEnableSample(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	appendLocalSample(t, s)

	badBody := sessionRequest(t, s, "PUT", "/api/nodes/local/monitoring", "{}")
	if badBody.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled field = %d, want 400", badBody.Code)
	}
	notJSON := sessionRequest(t, s, "PUT", "/api/nodes/local/monitoring", "nope")
	if notJSON.Code != http.StatusBadRequest {
		t.Fatalf("invalid body = %d, want 400", notJSON.Code)
	}

	offRes := sessionRequest(t, s, "PUT", "/api/nodes/local/monitoring", "{\"enabled\":false}")
	if offRes.Code != http.StatusOK {
		t.Fatalf("disable = %d body = %s", offRes.Code, offRes.Body.String())
	}
	var offDoc struct {
		Enabled  bool                     `json:"enabled"`
		Coverage types.MonitoringCoverage `json:"coverage"`
	}
	if err := json.Unmarshal(offRes.Body.Bytes(), &offDoc); err != nil {
		t.Fatalf("decode disable: %v", err)
	}
	if offDoc.Enabled {
		t.Error("enabled still true after disable")
	}
	if offDoc.Coverage.SamplesCount != 2 {
		t.Errorf("history rows after disable = %d, want existing history preserved", offDoc.Coverage.SamplesCount)
	}
	if err := s.store.AppendMetricHistory(t.Context(), types.Node{ID: "local"}); err != nil {
		t.Fatalf("append while disabled: %v", err)
	}

	onRes := sessionRequest(t, s, "PUT", "/api/nodes/local/monitoring", "{\"enabled\":true}")
	if onRes.Code != http.StatusOK {
		t.Fatalf("enable = %d body = %s", onRes.Code, onRes.Body.String())
	}
	var onDoc types.MonitoringStatus
	if err := json.Unmarshal(onRes.Body.Bytes(), &onDoc); err != nil {
		t.Fatalf("decode enable: %v", err)
	}
	if !onDoc.Enabled {
		t.Error("enabled not true after re-enable")
	}
	if onDoc.SampleIntervalSeconds != 30 {
		t.Errorf("sample_interval_seconds = %d, want 30 matching the sampler", onDoc.SampleIntervalSeconds)
	}
	if onDoc.StorageBytes == 0 {
		t.Error("storage_bytes zero for a file-backed store; page would wrongly show 未统计")
	}
	if s.refreshCalls != 1 {
		t.Errorf("refresh calls = %d, want one immediate sample on enable", s.refreshCalls)
	}
}

// TestTrendsRawGapAndCSV verifies raw trend payload and CSV content: the first
// sample keeps a CPU gap (null), the no-certificate sentinel never reaches clients,
// and CSV cells stay empty instead of fake zeros.
func TestTrendsRawGapAndCSV(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	appendLocalSample(t, s)
	// The seed node save appended one row and appendLocalSample adds a second;
	// both lack a computable CPU delta (first has no previous row, the second
	// hits the zero/equal-ticks guards) so every point keeps an explicit gap.
	const sampleCount = 2

	res := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/trends?range=1h", "")
	if res.Code != http.StatusOK {
		t.Fatalf("trends = %d body = %s", res.Code, res.Body.String())
	}
	var trends types.MonitoringTrends
	if err := json.Unmarshal(res.Body.Bytes(), &trends); err != nil {
		t.Fatalf("decode trends: %v", err)
	}
	if trends.Interval != "raw" || trends.Range != "1h" {
		t.Errorf("echoed query = interval %q range %q, want raw/1h", trends.Interval, trends.Range)
	}
	if len(trends.Samples) != sampleCount {
		t.Fatalf("samples = %d, want %d rows", len(trends.Samples), sampleCount)
	}
	sample := trends.Samples[sampleCount-1]
	if sample.CPUUsage != nil {
		t.Errorf("first sample cpu = %v, want null gap", *sample.CPUUsage)
	}
	if sample.MemoryUsed != 500 || sample.DiskUsed != 300 {
		t.Errorf("sample memory/disk = %d/%d, want recorded usage", sample.MemoryUsed, sample.DiskUsed)
	}
	if sample.Reachability == nil {
		t.Error("detail sample missing reachability block")
	} else if sample.Reachability.OK != 0 || sample.Reachability.Unreachable != 0 || sample.Reachability.Unknown != 0 {
		t.Errorf("reachability = %+v, want zeros", *sample.Reachability)
	}
	if !strings.Contains(res.Body.String(), "\"cpu_usage\":null") {
		t.Errorf("trend body lacks explicit cpu null: %s", res.Body.String())
	}
	if strings.Contains(res.Body.String(), "-1073741824") || strings.Contains(res.Body.String(), "cert_days_left") {
		t.Errorf("trend body leaked cert sentinel or field: %s", res.Body.String())
	}

	badRange := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/trends?range=2h", "")
	if badRange.Code != http.StatusBadRequest {
		t.Fatalf("bad range = %d, want 400", badRange.Code)
	}
	badInterval := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/trends?range=1h&interval=minute", "")
	if badInterval.Code != http.StatusBadRequest {
		t.Fatalf("bad interval = %d, want 400", badInterval.Code)
	}

	csv := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/export?range=1h&format=csv", "")
	if csv.Code != http.StatusOK {
		t.Fatalf("export = %d body = %s", csv.Code, csv.Body.String())
	}
	if !strings.Contains(csv.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("export content type = %q, want text/csv", csv.Header().Get("Content-Type"))
	}
	body := csv.Body.String()
	if !strings.HasPrefix(body, "t,cpu_usage,load,memory_used,disk_used,reachability_ok,reachability_unreachable,reachability_unknown,cert_days_left\n") {
		t.Errorf("csv header wrong: %q", body)
	}
	lines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	if len(lines) != sampleCount+1 {
		t.Fatalf("csv lines = %d body = %q, want header + %d rows", len(lines), body, sampleCount)
	}
	fields := strings.Split(lines[sampleCount], ",")
	if fields[0] == "" || fields[1] != "" || fields[3] != "500" || fields[8] != "" {
		t.Errorf("csv row = %q, want time, empty cpu cell, used 500, empty cert cell", lines[sampleCount])
	}
	if strings.Contains(body, "-1073741824") {
		t.Errorf("csv leaked cert sentinel: %q", body)
	}
	badFormat := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/export?range=1h&format=json", "")
	if badFormat.Code != http.StatusBadRequest {
		t.Fatalf("bad format = %d, want 400", badFormat.Code)
	}
}

// TestHourIntervalCoversWindow verifies interval hour on a node whose recent samples
// are not yet folded into persisted buckets: the live tail is bucketed on the fly, so
// every returned point carries bucket stats and sits on an hour boundary.
func TestHourIntervalCoversWindow(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	res := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/trends?range=7d", "")
	if res.Code != http.StatusOK {
		t.Fatalf("status = %d body = %s", res.Code, res.Body.String())
	}
	var trends types.MonitoringTrends
	if err := json.Unmarshal(res.Body.Bytes(), &trends); err != nil {
		t.Fatalf("decode trends: %v", err)
	}
	if trends.Interval != "hour" {
		t.Errorf("interval = %q, want hour default for long window", trends.Interval)
	}
	if len(trends.Samples) == 0 {
		t.Fatal("live un-folded tail missing from hour interval; page would show empty charts")
	}
	for _, sample := range trends.Samples {
		if sample.Stats == nil {
			t.Fatalf("sample %s without bucket stats", sample.Time)
		}
		if sample.Stats.SampleCount < 1 {
			t.Errorf("bucket %s sample_count = %d", sample.Time, sample.Stats.SampleCount)
		}
	}
}

// TestTrends24hDefaultRawSpansWindow pins the page default from the mockup (「time range 24 h · point interval 30 s」): without an explicit interval, range=24h answers raw detail rows across the whole retained window — a row backdated near the retention edge returns alongside the newest samples and nothing is folded away in the latest hour — while the same data under range=7d answers only hour-bucket points (every sample carries bucket stats and sits on an hour boundary).
func TestTrends24hDefaultRawSpansWindow(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s) // 中The seed node save appended one detail row at now.
	now := time.Now().UTC()
	backdates := []time.Duration{-23*time.Hour - 30*time.Minute, -12 * time.Hour, -6 * time.Hour, -2 * time.Hour}

	// 中Rows stay inside the 24 h retention window (oldest near the boundary) and append
	// chronologically, so append-time fold passes — which only act past retention —
	// never touch them.
	for _, back := range backdates {
		node := types.Node{ID: "local"}
		node.Metrics = types.Metrics{LoadAverage: []float64{0.1, 0.2, 0.3}, MemoryTotal: 1000, MemoryUsed: 500, DiskTotal: 900, DiskUsed: 300}
		if err := s.store.AppendMetricHistoryAt(t.Context(), node, storage.Timestamp{Time: now.Add(back)}); err != nil {
			t.Fatalf("backdated append %v: %v", back, err)
		}
	}

	res := sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/trends?range=24h", "")
	if res.Code != http.StatusOK {
		t.Fatalf("24h trends = %d body = %s", res.Code, res.Body.String())
	}
	var raw types.MonitoringTrends
	if err := json.Unmarshal(res.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode 24h trends: %v", err)
	}
	if raw.Interval != "raw" || raw.Truncated {
		t.Fatalf("24h default = interval %q truncated %v, want a complete raw window", raw.Interval, raw.Truncated)
	}
	if len(raw.Samples) != len(backdates)+1 {
		t.Fatalf("samples = %d, want the seeded current row plus %d backdated rows", len(raw.Samples), len(backdates))
	}
	if raw.Samples[0].Time != now.Add(backdates[0]).Format(time.RFC3339) {
		t.Fatalf("oldest point = %q, want the row near the retention edge", raw.Samples[0].Time)
	}
	newest, newestErr := time.Parse(time.RFC3339, raw.Samples[len(raw.Samples)-1].Time)
	if newestErr != nil || newest.Before(now.Add(-5*time.Minute)) {
		t.Fatalf("newest point = %q, want the current sample; the latest hour must stay visible as raw rows", raw.Samples[len(raw.Samples)-1].Time)
	}
	for _, sample := range raw.Samples {
		if sample.Stats != nil || sample.Reachability == nil {
			t.Fatalf("point %s is not a detail row inside a raw window", sample.Time)
		}
	}

	res = sessionRequest(t, s, "GET", "/api/nodes/local/monitoring/trends?range=7d", "")
	if res.Code != http.StatusOK {
		t.Fatalf("7d trends = %d body = %s", res.Code, res.Body.String())
	}
	var folded types.MonitoringTrends
	if err := json.Unmarshal(res.Body.Bytes(), &folded); err != nil {
		t.Fatalf("decode 7d trends: %v", err)
	}
	if folded.Interval != "hour" || len(folded.Samples) == 0 {
		t.Fatalf("7d default = interval %q samples %d, want hour buckets covering the data", folded.Interval, len(folded.Samples))
	}
	for _, sample := range folded.Samples {
		if sample.Stats == nil {
			t.Fatalf("raw detail row %q leaked into the hour window", sample.Time)
		}
		bucketStart, bucketErr := time.Parse(time.RFC3339, sample.Time)
		if bucketErr != nil || bucketStart.Minute() != 0 || bucketStart.Second() != 0 {
			t.Fatalf("point %s is not an hour bucket boundary", sample.Time)
		}
	}
}

// TestCleanupReportsZeroCounts verifies the fold/drop endpoint returns the count
// payload; with nothing past retention all counters are zero.
func TestCleanupReportsZeroCounts(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	res := sessionRequest(t, s, "POST", "/api/nodes/local/monitoring/cleanup", "{}")
	if res.Code != http.StatusOK {
		t.Fatalf("cleanup = %d body = %s", res.Code, res.Body.String())
	}
	var doc types.MonitoringCleanupResult
	if err := json.Unmarshal(res.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode cleanup: %v", err)
	}
	if doc.NodeID != "local" || doc.DetailRemoved != 0 || doc.BucketsFolded != 0 || doc.AggregateRemoved != 0 {
		t.Errorf("cleanup result = %+v, want local with zero counts", doc)
	}
}

// TestCrossOriginWriteRejected verifies PUT and cleanup keep the same-origin guard.
func TestCrossOriginWriteRejected(t *testing.T) {
	s := newTestServer(t)
	seedNodes(t, s)
	s.store.DeleteSession(t.Context(), "test-session")
	if err := s.store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []struct {
		method string
		target string
	}{
		{"PUT", "/api/nodes/local/monitoring"},
		{"POST", "/api/nodes/local/monitoring/cleanup"},
	} {
		req := httptest.NewRequest(spec.method, spec.target, strings.NewReader("{\"enabled\":true}"))
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "http://elsewhere.invalid")
		res := httptest.NewRecorder()
		newRouter(s).ServeHTTP(res, req)
		if res.Code != http.StatusForbidden {
			t.Errorf("%s %s cross-origin = %d, want 403", spec.method, spec.target, res.Code)
		}
	}
}
