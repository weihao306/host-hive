package terminal

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
)

func TestMain(m *testing.M) { gin.SetMode(gin.TestMode); os.Exit(m.Run()) }

func newTestServer(t *testing.T) *Handler {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "terminal.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	return New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), auth.New(store), nil)
}

func newRouter(s *Handler) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	s.Register(r.Group("/api", s.auth.RequireAPI()))
	s.RegisterSockets(r)
	return r, nil
}
