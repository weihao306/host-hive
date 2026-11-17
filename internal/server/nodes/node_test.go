package nodes

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"

	"host-hive/pkg/types"
)

func localTestNode() types.Node {
	return types.Node{
		ID:             "local",
		Name:           "local-test",
		Hostname:       "local-test",
		ConnectionType: "local",
		Status:         "online",
		OS:             "Linux",
		Arch:           "amd64",
		Capabilities:   []string{"metrics"},
		Nginx:          types.Nginx{InstallMethods: []string{}},
		Metrics: types.Metrics{
			CPUCount:      4,
			CPUModel:      "Intel(R) Core(TM) i7-9700 CPU @ 3.00GHz",
			CPUMHz:        3000,
			LoadAverage:   []float64{0.1, 0.2, 0.3},
			UptimeSeconds: 120,
			MemoryTotal:   1024,
			MemoryUsed:    512,
			DiskTotal:     2048,
			DiskUsed:      1024,
		},
	}
}

func seedNode(t *testing.T, s *Handler, node types.Node) {
	t.Helper()

	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatalf("seed node: %v", err)
	}
}

func TestMetricsReturnsNodeArray(t *testing.T) {
	s := newTestServer(t)
	router := gin.New()
	router.GET("/api/node/metrics", s.Metrics)

	response := serveGet(t, router, "/api/node/metrics")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
	}
	var nodes []types.Node
	if err := json.Unmarshal(response.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("response is not a JSON node array: %v; body: %s", err, response.Body)
	}
	if len(nodes) == 0 {
		t.Fatal("response contains no nodes")
	}
	if nodes[0].ID != "local" {
		t.Errorf("node id = %q, want %q", nodes[0].ID, "local")
	}
	if nodes[0].Metrics.CPUCount <= 0 {
		t.Errorf("cpu_count = %d, want a positive value", nodes[0].Metrics.CPUCount)
	}

	// The metrics endpoint should persist the sample, not just render it.
	stored, err := s.store.GetNode(t.Context(), "local")
	if err != nil {
		t.Fatalf("read persisted local node: %v", err)
	}
	if stored.Metrics.CPUCount != nodes[0].Metrics.CPUCount {
		t.Errorf("persisted cpu_count = %d, want %d", stored.Metrics.CPUCount, nodes[0].Metrics.CPUCount)
	}
	if stored.Metrics.CPUModel != nodes[0].Metrics.CPUModel {
		t.Errorf("persisted cpu_model = %q, want %q", stored.Metrics.CPUModel, nodes[0].Metrics.CPUModel)
	}
	if stored.Metrics.CPUMHz != nodes[0].Metrics.CPUMHz {
		t.Errorf("persisted cpu_mhz = %v, want %v", stored.Metrics.CPUMHz, nodes[0].Metrics.CPUMHz)
	}
}

func TestListNodesReturnsPersistedNodes(t *testing.T) {
	s := newTestServer(t)
	want := localTestNode()
	seedNode(t, s, want)

	router := gin.New()
	router.GET("/api/nodes", s.ListNodes)

	response := serveGet(t, router, "/api/nodes")
	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
	}
	var nodes []types.Node
	if err := json.Unmarshal(response.Body.Bytes(), &nodes); err != nil {
		t.Fatalf("decode nodes: %v", err)
	}
	if !reflect.DeepEqual(nodes, []types.Node{want}) {
		t.Fatalf("nodes = %#v, want %#v", nodes, []types.Node{want})
	}
}

func TestGetNode(t *testing.T) {
	s := newTestServer(t)
	want := localTestNode()
	seedNode(t, s, want)

	router := gin.New()
	router.GET("/api/nodes/:id", s.GetNode)

	t.Run("returns persisted node", func(t *testing.T) {
		response := serveGet(t, router, "/api/nodes/local")
		if response.Code != http.StatusOK {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusOK, response.Body)
		}
		var node types.Node
		if err := json.Unmarshal(response.Body.Bytes(), &node); err != nil {
			t.Fatalf("decode node: %v", err)
		}
		if !reflect.DeepEqual(node, want) {
			t.Fatalf("node = %#v, want %#v", node, want)
		}
	})

	t.Run("returns not found for unknown node", func(t *testing.T) {
		response := serveGet(t, router, "/api/nodes/remote-01")
		if response.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want %d; body: %s", response.Code, http.StatusNotFound, response.Body)
		}
	})
}
