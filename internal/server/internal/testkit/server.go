// Package testkit assembles real HTTP feature handlers for integration tests.
// It excludes background sampling and embedded frontend assets.
package testkit

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/agents"
	"host-hive/internal/server/alertemail"
	"host-hive/internal/server/auth"
	"host-hive/internal/server/monitoring"
	"host-hive/internal/server/nginx"
	"host-hive/internal/server/nodes"
	"host-hive/internal/server/ssl"
	"host-hive/internal/server/websites"
	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

type Server struct {
	Store      *storage.Store
	Nodes      *nodes.Handler
	Nginx      *nginx.Handler
	Auth       *auth.Handler
	Agents     *agents.Handler
	SSL        *ssl.Handler
	Website    *websites.Handler
	Monitoring *monitoring.Handler
	AlertEmail *alertemail.Handler
}

func New(t *testing.T) *Server {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "features.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close test database: %v", err)
		}
	})
	if _, _, _, err := store.InitializeAuth(t.Context()); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{Store: store, Auth: auth.New(store)}
	s.Agents = agents.New(store, logger, func(string, string) {}, func(ctx context.Context, nodeID string, task *storage.AgentTask) {
		s.SSL.InjectTaskSecrets(ctx, nodeID, task)
	})
	s.Nodes = nodes.New(store, logger, func(string, string) {})
	s.Nginx = nginx.New(store, logger, s.Nodes.RefreshLocal, s.Agents.NotifyTask)
	s.Website = websites.New(store, logger, websiteops.WebsiteManager{}, s.Agents.NotifyTask)
	s.SSL = ssl.New(store, logger, func(ctx context.Context, values []types.Website) error {
		return s.Website.Manager.Apply(ctx, values)
	}, s.Nodes.RefreshLocal, s.Agents.WakeNode)
	s.Monitoring = monitoring.New(store, logger, s.Nodes.RefreshLocal, s.Agents.WakeNode)
	s.AlertEmail = alertemail.New(store, logger, s.Agents.WakeNode)
	return s
}

func NewRouter(s *Server) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Recovery())
	s.Auth.Register(r)
	api := r.Group("/api", s.Auth.RequireAPI())
	s.Nodes.Register(api)
	s.Nginx.Register(api)
	s.Website.Register(api)
	s.SSL.Register(api)
	s.Monitoring.Register(api)
	s.AlertEmail.Register(api)
	s.Agents.RegisterAdmin(api)
	s.Agents.RegisterAgent(r.Group("/api/agent"))
	r.GET("/api/agent/websites", s.Website.ListAgentWebsites)
	r.PUT("/api/agent/websites/reachability", s.Website.ReportAgentWebsiteReachability)
	r.GET("/api/agent/ssl/certificates", s.SSL.ListAgentCertificates)
	r.PUT("/api/agent/ssl/certificates", s.SSL.ReportAgentCertificates)
	r.GET("/api/agent/ssl/files", s.SSL.ListAgentFiles)
	r.PUT("/api/agent/ssl/files", s.SSL.ReportAgentFiles)
	r.GET("/api/agent/monitoring", s.Monitoring.ListAgentMonitoring)
	r.PUT("/api/agent/monitoring", s.Monitoring.ReportAgentMonitoring)
	r.GET("/api/agent/alert-emails", s.AlertEmail.ListAgentEmails)
	r.PUT("/api/agent/alert-emails", s.AlertEmail.ReportAgentEmails)
	return r, nil
}

func NewAuthenticated(t *testing.T) (*Server, *gin.Engine) {
	t.Helper()
	s := New(t)
	if err := s.Store.CreateSession(t.Context(), "test-session", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	r, err := NewRouter(s)
	if err != nil {
		t.Fatal(err)
	}
	return s, r
}
