package server

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"host-hive/internal/storage"
	"host-hive/internal/system"

	"github.com/gin-gonic/gin"
)

// sampleInterval 是后台采集本机指标的周期，与前端自动刷新间隔保持一致。
const sampleInterval = 30 * time.Second

type Server struct {
	store        *storage.Store
	logger       *slog.Logger
	nginxInstall sync.Mutex
	installNginx func(context.Context, string) error
	localNode    func() (system.Node, error)
	websites     system.WebsiteManager
}

// Embed the entire web tree, including assets in nested directories.
//
//go:embed web
var webFiles embed.FS

// NewHandler 打开数据库、启动后台采样，并阻塞运行 HTTP 服务。
func NewHandler(address, databasePath, nginxConfigDir string, logger *slog.Logger) error {
	if logger == nil {
		logger = slog.Default()
	}

	store, err := storage.Open(databasePath)
	if err != nil {
		return err
	}
	defer store.Close()

	s := &Server{store: store, logger: logger, websites: system.WebsiteManager{ConfigDir: nginxConfigDir}}
	ctx, cancel := context.WithCancel(context.Background())
	var sampler sync.WaitGroup
	sampler.Add(1)
	go func() {
		defer sampler.Done()
		s.sampleLocalNode(ctx)
	}()
	defer func() {
		cancel()
		sampler.Wait()
	}()

	if err := s.refreshLocalNode(ctx); err != nil {
		logger.Warn("initial local node sample failed", "error", err)
	}

	logger.Info("database ready", "path", databasePath)

	r, err := newRouter(s)
	if err != nil {
		return err
	}
	return r.Run(address)
}

func newRouter(s *Server) (*gin.Engine, error) {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	if err := registerStaticRoutes(r); err != nil {
		return nil, err
	}
	registerAPIRoutes(r, s)

	return r, nil
}

// sampleLocalNode 周期性刷新本机节点，使数据库中的快照在服务运行期间保持可用。
func (s *Server) sampleLocalNode(ctx context.Context) {
	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.refreshLocalNode(ctx); err != nil {
				s.logger.Warn("local node sample failed", "error", err)
			}
		}
	}
}

func registerStaticRoutes(r *gin.Engine) error {
	staticFS, err := fs.Sub(webFiles, "web/static")
	if err != nil {
		return err
	}
	overviewHTML, err := webFiles.ReadFile("web/overview.html")
	if err != nil {
		return err
	}
	nodesHTML, err := webFiles.ReadFile("web/nodes.html")
	if err != nil {
		return err
	}
	nodeDetailHTML, err := webFiles.ReadFile("web/node-detail.html")
	if err != nil {
		return err
	}
	websitesHTML, err := webFiles.ReadFile("web/websites.html")
	if err != nil {
		return err
	}

	r.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", overviewHTML)
	})
	r.GET("/favicon.ico", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	r.GET("/nodes", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", nodesHTML)
	})
	r.GET("/nodes/:id", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", nodeDetailHTML)
	})
	r.GET("/nodes/:id/websites", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", websitesHTML)
	})
	r.StaticFS("/static", http.FS(staticFS))

	return nil
}

func registerAPIRoutes(r *gin.Engine, s *Server) {
	r.GET("/healthz", func(c *gin.Context) {
		// The dashboard reads health.status directly, not from an API envelope.
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	api := r.Group("/api")
	node := api.Group("/node")
	node.GET("/metrics", s.Metrics)
	node.GET("/", s.ListNodes)
	api.GET("/nodes", s.ListNodes)
	api.GET("/nodes/:id", s.GetNode)
	api.POST("/nodes/:id/nginx/install", s.InstallNginx)
	api.GET("/nodes/:id/websites", s.ListWebsites)
	api.POST("/nodes/:id/websites", s.CreateWebsite)
	api.PUT("/nodes/:id/websites/:websiteID", s.UpdateWebsite)
	api.DELETE("/nodes/:id/websites/:websiteID", s.DeleteWebsite)
}
