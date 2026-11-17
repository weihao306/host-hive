package nginx

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// testServer wires only Nginx handlers, node refresh and the real session gate.
type testServer struct {
	*Handler
	store   *storage.Store
	auth    *auth.Handler
	collect func() (types.Node, error)
}

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "nginx.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	s := &testServer{store: store, auth: auth.New(store), collect: localTestNodeResult}
	s.Handler = New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), func(ctx context.Context) error {
		node, err := s.collect()
		if err != nil {
			return err
		}
		return store.SaveNode(ctx, node)
	}, func(storage.AgentTask) {})
	return s
}

func localTestNode() types.Node {
	return types.Node{
		ID: "local", Name: "local-test", Hostname: "local-test",
		ConnectionType: "local", Status: "online", OS: "Linux", Arch: "amd64",
		Capabilities: []string{"metrics"}, Nginx: types.Nginx{InstallMethods: []string{}},
	}
}

func localTestNodeResult() (types.Node, error) { return localTestNode(), nil }

func seedNode(t *testing.T, s *testServer, node types.Node) {
	t.Helper()
	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
}

func registerAPIRoutes(r gin.IRoutes, s *testServer) { s.Register(r) }

func newRouter(s *testServer) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	s.Register(r.Group("/api", s.auth.RequireAPI()))
	return r, nil
}
