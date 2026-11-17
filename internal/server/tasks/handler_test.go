package tasks

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

type testServer struct {
	*Handler
	store *storage.Store
}

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

func newTestServer(t *testing.T) *testServer {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	return &testServer{Handler: New(store, slog.New(slog.NewTextHandler(io.Discard, nil))), store: store}
}

func newRouter(s *testServer) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	s.Register(r.Group("/api", auth.New(s.store).RequireAPI()))
	return r, nil
}

func seedNode(t *testing.T, s *testServer, node types.Node) {
	t.Helper()
	if err := s.store.SaveNode(t.Context(), node); err != nil {
		t.Fatal(err)
	}
}

func serveGet(t *testing.T, handler http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(http.MethodGet, path, nil)
	request.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "test-session"})
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	return response
}
