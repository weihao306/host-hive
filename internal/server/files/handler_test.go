package files

import (
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
)

const authCookieName = "host_hive_session"

func TestMain(m *testing.M) {
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

func newTestServer(t *testing.T) *Handler {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "files.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	h := New(store, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	t.Cleanup(h.Close)
	return h
}

// Exercise feature routes with a real session gate and database, independently
// of unrelated console routes and embedded frontend assets.
func newRouter(s *Handler) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	api := r.Group("/api", func(c *gin.Context) {
		cookie, err := c.Cookie(authCookieName)
		if err != nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return
		}
		if _, ok := s.store.(*storage.Store).SessionUsername(c.Request.Context(), cookie); !ok {
			c.AbortWithStatus(http.StatusUnauthorized)
		}
	})
	api.Use(s.ForwardAgentFiles)
	s.Register(api)
	r.GET("/api/agent/files", s.AgentFiles)
	return r, nil
}
