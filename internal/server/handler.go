package server

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

// sampleInterval 是后台采集本机指标的周期，与前端自动刷新间隔保持一致。
const sampleInterval = 30 * time.Second

type Server struct {
	store        *storage.Store
	logger       *slog.Logger
	nginxInstall sync.Mutex
	nginxService sync.Mutex
	installNginx func(context.Context, string) error
	serviceNginx func(context.Context, string) error
	localNode    func() (system.Node, error)
	websites     system.WebsiteManager
	// acme 是本机节点执行 acme.*/ssl.* 任务时使用的 acme.sh 管理器。
	acme system.AcmeManager
	// sslTaskRunner 执行本机节点的 ssl.*/acme.* 任务；测试中可替换，nil 时使用默认执行器。
	sslTaskRunner func(ctx context.Context, task storage.AgentTask, log func(string)) error
	// sslCancels 登记本机正在执行的 SSL 任务句柄，供取消操作中断执行。
	sslCancelMu sync.Mutex
	sslCancels  map[string]context.CancelFunc
	// sslFiles 登记进行中的 Agent 证书文件读取请求（只在内存中转，不落库），
	// sslFileWait 是等待 Agent 回报的超时，测试中可缩短，0 表示使用默认值。
	sslFileMu   sync.Mutex
	sslFiles    map[string]*sslFileRequest
	sslFileWait time.Duration
	// probeWebsites 探测网站代理目标的连通性，默认使用 system.ProbeWebsites；测试中可替换。
	probeWebsites                 func(context.Context, []types.Website) []types.WebsiteReachabilityReport
	allowInsecureAgentConnections bool
	terminal                      *terminalRegistry
	// taskWake 登记长轮询等待任务的 Agent，任务入队后立即唤醒，见 agent_task_wake.go。
	taskWake   *agentTaskWake
	uploadMu   sync.Mutex
	uploads    map[string]*fileUpload
	fileAgents *fileAgentRegistry
}

type HandlerOptions struct{ AllowInsecureAgentConnections bool }

// Embed the entire web tree, including assets in nested directories.
//
//go:embed web
var webFiles embed.FS

// NewHandler 打开数据库、启动后台采样，并阻塞运行 HTTP 服务。
func NewHandler(address, databasePath, nginxConfigDir string, logger *slog.Logger) error {
	return NewHandlerWithOptions(address, databasePath, nginxConfigDir, logger, HandlerOptions{})
}

func NewHandlerWithOptions(address, databasePath, nginxConfigDir string, logger *slog.Logger, options HandlerOptions) error {
	if logger == nil {
		logger = slog.Default()
	}

	store, err := storage.Open(databasePath)
	if err != nil {
		return err
	}
	defer store.Close()
	if err := store.CloseInterruptedTerminals(context.Background()); err != nil {
		return err
	}

	username, password, initialized, err := store.InitializeAuth(context.Background())
	if err != nil {
		return err
	}
	if initialized {
		if _, err := fmt.Fprintf(os.Stdout, "Host Hive administrator credentials (save now; shown once)\nUsername: %s\nPassword: %s\n", username, password); err != nil {
			return err
		}
	}
	s := &Server{store: store, logger: logger, websites: system.WebsiteManager{ConfigDir: nginxConfigDir}, allowInsecureAgentConnections: options.AllowInsecureAgentConnections, terminal: newTerminalRegistry(), taskWake: newAgentTaskWake()}
	defer func() {
		s.uploadMu.Lock()
		defer s.uploadMu.Unlock()
		for id := range s.uploads {
			s.removeUpload(id)
		}
	}()
	if options.AllowInsecureAgentConnections {
		logger.Warn("insecure agent WebSocket connections enabled; use only for development")
	}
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
	s.fileAgents = &fileAgentRegistry{nodes: make(map[string]*fileAgentConnection)}
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	if err := registerStaticRoutes(r, s); err != nil {
		return nil, err
	}
	// 控制台 API 统一要求会话认证；Agent 接口使用 Bearer 凭据，登录接口单独注册。
	api := r.Group("/api", s.requireAPIAuth())
	api.Use(s.forwardAgentFiles)
	registerAPIRoutes(api, s)
	registerAgentRoutes(r, s)
	r.GET("/api/agent/files", s.agentFiles)
	registerTerminalRoutes(r, s)
	registerAuthRoutes(r, s)
	registerSwaggerRoutes(r, s)
	r.GET("/healthz", healthz)

	return r, nil
}

// healthz 健康检查；不要求认证，供上层代理和 Agent 探活使用。
//
// @Summary 健康检查
// @Description 返回服务是否可处理请求。该接口不要求认证，也不访问数据库，可在反向代理中用作探活地址。
// @Tags 系统
// @Produce json
// @Success 200 {object} healthResponse
// @Router /healthz [get]
func healthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// sampleLocalNode 周期性刷新本机节点，使数据库中的快照在服务运行期间保持可用。
func (s *Server) sampleLocalNode(ctx context.Context) {
	ticker := time.NewTicker(sampleInterval)
	defer ticker.Stop()

	// 启动后先探测一次本机网站的上游连通性，页面首次加载即可看到结果；
	// 之后跟随采样周期刷新，与 Agent 每轮上报的节奏保持一致。
	s.refreshNodeWebsites(ctx, localNodeID)
	s.refreshLocalSSLCertificates(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.refreshLocalNode(ctx); err != nil {
				s.logger.Warn("local node sample failed", "error", err)
			}
			s.refreshNodeWebsites(ctx, localNodeID)
			s.refreshLocalSSLCertificates(ctx)
		}
	}
}

func registerStaticRoutes(r *gin.Engine, s *Server) error {
	// 前端由 Svelte 构建为单个 index.html 和带 hash 的静态资源；
	// 所有页面路径统一返回 index.html，由浏览器端根据路径选择页面。
	assetsFS, err := fs.Sub(webFiles, "web/assets")
	if err != nil {
		return err
	}
	indexHTML, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		return err
	}
	// 登录页也需要加载前端资源，因此 /assets 不要求会话；其中只包含前端构建产物。
	// Vite 产物文件名包含内容哈希，内容变化时文件名随之变化，可按不可变资源长期缓存；
	// 长缓存使终端页等懒加载分包在重复访问时命中本地缓存，避免每次进入页面都重新下载。
	// 404 响应不设置长缓存，防止浏览器对缺失资源做负缓存。
	r.GET("/assets/*filepath", func(c *gin.Context) {
		name := strings.TrimPrefix(c.Param("filepath"), "/")
		if _, err := fs.Stat(assetsFS, name); err == nil {
			c.Header("Cache-Control", "public, max-age=31536000, immutable")
		}
		c.FileFromFS(name, http.FS(assetsFS))
	})

	page := func(c *gin.Context) {
		// index.html 引用带哈希的资源名：重新部署后资源名变化，页面必须重新获取，
		// 否则浏览器缓存的旧页面会请求不存在的资源，导致懒加载分包加载失败。
		c.Header("Cache-Control", "no-cache")
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexHTML)
	}
	r.GET("/login", page)
	r.GET("/", s.requirePageAuth(), page)
	r.GET("/settings", s.requirePageAuth(), page)
	r.GET("/nodes", s.requirePageAuth(), page)
	r.GET("/nodes/:id", s.requirePageAuth(), page)
	r.GET("/nodes/:id/websites", s.requirePageAuth(), page)
	r.GET("/nodes/:id/websites/:websiteID/edit", s.requirePageAuth(), page)
	r.GET("/nodes/:id/tasks", s.requirePageAuth(), page)
	r.GET("/nodes/:id/files", s.requirePageAuth(), page)
	r.GET("/nodes/:id/ssl", s.requirePageAuth(), page)
	r.GET("/nodes/:id/ssl/:certID", s.requirePageAuth(), page)
	r.GET("/nodes/:id/terminal", s.requirePageAuth(), page)
	r.GET("/favicon.ico", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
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
	r.POST("/nodes/:id/nginx/stop", s.StopNginx)
	r.POST("/nodes/:id/nginx/restart", s.RestartNginx)
	r.POST("/nodes/:id/nginx/reload", s.ReloadNginx)
	r.POST("/nodes/:id/nginx/uninstall", s.UninstallNginx)
	r.GET("/nodes/:id/websites", s.ListWebsites)
	r.GET("/nodes/:id/websites/:websiteID", s.GetWebsite)
	r.GET("/nodes/:id/websites/:websiteID/config", s.GetWebsiteConfig)
	r.PUT("/nodes/:id/websites/:websiteID/config", s.SaveWebsiteConfig)
	r.POST("/nodes/:id/websites/:websiteID/cache/purge", s.PurgeWebsiteCache)
	r.GET("/nodes/:id/tasks", s.ListTasks)
	r.GET("/nodes/:id/tasks/:taskID", s.GetTask)
	r.GET("/nodes/:id/terminal/sessions", s.ListTerminalSessions)
	r.GET("/nodes/:id/terminal/users", s.listTerminalUsers)
	// 文件页：本机直接执行，支持的 Agent 操作由文件通道同步转发。
	r.GET("/nodes/:id/files", s.ListFiles)
	r.POST("/nodes/:id/files", s.CreateFile)
	r.PUT("/nodes/:id/files", s.RenameFile)
	r.DELETE("/nodes/:id/files", s.DeleteFiles)
	r.POST("/nodes/:id/files/delete/preflight", s.PreviewFileDelete)
	r.GET("/nodes/:id/files/settings", s.GetFileSettings)
	r.PUT("/nodes/:id/files/settings", s.SaveFileSettings)
	r.GET("/nodes/:id/files/stat", s.GetFileStat)
	r.GET("/nodes/:id/files/download", s.DownloadFile)
	r.GET("/nodes/:id/files/content", s.GetFileContent)
	r.PUT("/nodes/:id/files/content", s.SaveFileContent)
	r.POST("/nodes/:id/files/content", s.CreateFileContent)
	r.POST("/nodes/:id/files/uploads", s.CreateFileUpload)
	r.GET("/nodes/:id/files/uploads/:uploadID", s.GetFileUpload)
	r.PUT("/nodes/:id/files/uploads/:uploadID", s.WriteFileUpload)
	r.POST("/nodes/:id/files/uploads/:uploadID/complete", s.CompleteFileUpload)
	r.DELETE("/nodes/:id/files/uploads/:uploadID", s.CancelFileUpload)
	r.POST("/nodes/:id/files/directories", s.CreateFileDirectory)
	r.POST("/nodes/:id/websites", s.CreateWebsite)
	r.PUT("/nodes/:id/websites/:websiteID", s.UpdateWebsite)
	r.DELETE("/nodes/:id/websites/:websiteID", s.DeleteWebsite)
	// SSL 证书管理：acme.sh 环境、证书签发/续期/吊销/删除、部署与 DNS 凭据。
	r.GET("/ssl/dns-providers", s.ListDNSProviders)
	r.GET("/nodes/:id/ssl", s.GetSSLOverview)
	r.POST("/nodes/:id/ssl/preflight", s.SSLPreflight)
	r.POST("/nodes/:id/ssl/certificates", s.IssueSSLCertificate)
	r.GET("/nodes/:id/ssl/certificates/:certID", s.GetSSLCertificate)
	r.GET("/nodes/:id/ssl/certificates/:certID/file", s.GetSSLCertificateFile)
	r.POST("/nodes/:id/ssl/certificates/:certID/renew", s.RenewSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/reissue", s.ReissueSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/continue", s.ContinueSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/revoke", s.RevokeSSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/cancel", s.CancelSSLCertificateTask)
	r.POST("/nodes/:id/ssl/certificates/:certID/deploy", s.DeploySSLCertificate)
	r.POST("/nodes/:id/ssl/certificates/:certID/undeploy", s.UndeploySSLCertificate)
	r.DELETE("/nodes/:id/ssl/certificates/:certID", s.DeleteSSLCertificate)
	r.POST("/nodes/:id/ssl/acme/install", s.InstallAcme)
	r.POST("/nodes/:id/ssl/acme/upgrade", s.UpgradeAcme)
	r.POST("/nodes/:id/ssl/acme/renew-check", s.RenewCheckAcme)
	r.GET("/nodes/:id/ssl/settings", s.GetSSLSettings)
	r.PUT("/nodes/:id/ssl/settings", s.SaveSSLSettings)
	r.GET("/nodes/:id/ssl/credentials", s.ListDNSCredentials)
	r.POST("/nodes/:id/ssl/credentials", s.CreateDNSCredential)
	r.PUT("/nodes/:id/ssl/credentials/:credID", s.UpdateDNSCredential)
	r.DELETE("/nodes/:id/ssl/credentials/:credID", s.DeleteDNSCredential)
}
