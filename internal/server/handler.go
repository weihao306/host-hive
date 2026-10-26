package server

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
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
	nginxStart   sync.Mutex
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

	username, password, initialized, err := store.InitializeAuth(context.Background())
	if err != nil {
		return err
	}
	if initialized {
		if _, err := fmt.Fprintf(os.Stdout, "Host Hive administrator credentials (save now; shown once)\nUsername: %s\nPassword: %s\n", username, password); err != nil {
			return err
		}
	}
	s := &Server{store: store, logger: logger, websites: system.WebsiteManager{ConfigDir: nginxConfigDir}}
	ctx, cancel := context.WithCancel(context.Background())
	var sampler sync.WaitGroup
	// 后台采样跟随 HTTP 服务生命周期，服务退出时先停止采样再关闭数据库。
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

	if err := registerStaticRoutes(r, s); err != nil {
		return nil, err
	}
	// 控制台 API 统一要求会话认证；Agent 接口使用 Bearer 凭据，登录接口单独注册。
	api := r.Group("/api", s.requireAPIAuth())
	registerAPIRoutes(api, s)
	registerAgentRoutes(r, s)
	registerAuthRoutes(r, s)
	r.GET("/healthz", func(c *gin.Context) { c.JSON(http.StatusOK, gin.H{"status": "ok"}) })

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

func registerStaticRoutes(r *gin.Engine, s *Server) error {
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
	loginHTML, err := webFiles.ReadFile("web/login.html")
	if err != nil {
		return err
	}
	settingsHTML, err := webFiles.ReadFile("web/settings.html")
	if err != nil {
		return err
	}
	taskLogsHTML, err := webFiles.ReadFile("web/task-logs.html")
	if err != nil {
		return err
	}
	if err := fs.WalkDir(staticFS, ".", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || path == "theme.css" {
			return nil
		}
		r.GET("/static/"+path, func(c *gin.Context) {
			if !s.validRequestSession(c) {
				c.AbortWithStatus(http.StatusUnauthorized)
				return
			}
			c.FileFromFS(path, http.FS(staticFS))
		})
		return nil
	}); err != nil {
		return err
	}
	// 登录页也需要主题样式，因此该文件不要求会话。
	r.GET("/static/theme.css", func(c *gin.Context) { c.FileFromFS("theme.css", http.FS(staticFS)) })

	r.GET("/login", func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", loginHTML) })
	r.GET("/settings", s.requirePageAuth(), func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", settingsHTML) })
	r.GET("/", s.requirePageAuth(), func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", overviewHTML)
	})
	r.GET("/favicon.ico", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	r.GET("/nodes", s.requirePageAuth(), func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", nodesHTML)
	})
	r.GET("/nodes/:id", s.requirePageAuth(), func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", nodeDetailHTML)
	})
	r.GET("/nodes/:id/websites", s.requirePageAuth(), func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", websitesHTML)
	})
	r.GET("/nodes/:id/tasks", s.requirePageAuth(), func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", taskLogsHTML)
	})
	return nil
}

func registerAuthRoutes(r *gin.Engine, s *Server) {
	r.POST("/api/auth/login", s.login)
	protected := r.Group("/api", s.requireAPIAuth())
	protected.POST("/auth/logout", s.logout)
	protected.GET("/auth", s.authStatus)
	protected.PUT("/auth/credentials", s.changeCredentials)
	protected.POST("/auth/credentials", s.changeCredentials)
	protected.POST("/agents/enrollment", s.createAgentEnrollment)
	protected.GET("/agents/enrollment", s.listAgentEnrollments)
	protected.DELETE("/agents/enrollment/:id", s.revokeAgentEnrollment)
	protected.DELETE("/agents/:id/credentials", s.revokeAgentCredential)
	protected.POST("/nodes/:id/tasks/:taskID/fail-stale", s.failStaleTask)
	protected.GET("/agents/pending", s.listPendingNodes)
	protected.POST("/agents/pending/:id/approve", s.approvePendingNode)
	protected.DELETE("/agents/pending/:id", s.rejectPendingNode)
}

func registerAPIRoutes(r gin.IRoutes, s *Server) {
	r.GET("/node/metrics", s.Metrics)
	r.GET("/node/", s.ListNodes)
	r.GET("/nodes", s.ListNodes)
	r.GET("/nodes/:id", s.GetNode)
	r.PUT("/nodes/:id/status", s.SetNodeStatus)
	r.DELETE("/nodes/:id", s.DeleteNode)
	r.POST("/nodes/:id/nginx/install", s.InstallNginx)
	r.GET("/nodes/:id/nginx/install", s.GetAgentNginxInstall)
	r.POST("/nodes/:id/nginx/start", s.StartNginx)
	r.GET("/nodes/:id/websites", s.ListWebsites)
	r.GET("/nodes/:id/tasks", s.ListTasks)
	r.GET("/nodes/:id/tasks/:taskID", s.GetTask)
	r.POST("/nodes/:id/websites", s.CreateWebsite)
	r.PUT("/nodes/:id/websites/:websiteID", s.UpdateWebsite)
	r.DELETE("/nodes/:id/websites/:websiteID", s.DeleteWebsite)
}
