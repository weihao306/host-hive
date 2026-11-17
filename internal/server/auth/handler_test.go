package auth_test

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/server/nodes"
	"host-hive/internal/storage"
)

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

func newTestServer(t *testing.T) *storage.Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := store.ChangeAuth(t.Context(), "testuser", "testpassword0001"); err != nil {
		t.Fatal(err)
	}
	return store
}

func newRouter(store *storage.Store) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	sessions := auth.New(store)
	sessions.Register(r)
	h := nodes.New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	h.Register(r.Group("/api", sessions.RequireAPI()))
	return r, nil
}
