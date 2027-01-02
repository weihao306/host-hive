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

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/agents"
	alertemailapi "host-hive/internal/server/alertemail"
	"host-hive/internal/server/auth"
	fileapi "host-hive/internal/server/files"
	firewallapi "host-hive/internal/server/firewall"
	monitoringapi "host-hive/internal/server/monitoring"
	sshapi "host-hive/internal/server/ssh"
	nginxapi "host-hive/internal/server/nginx"
	nodesapi "host-hive/internal/server/nodes"
	sslapi "host-hive/internal/server/ssl"
	tasksapi "host-hive/internal/server/tasks"
	terminalapi "host-hive/internal/server/terminal"
	"host-hive/internal/server/websites"
	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// sampleInterval 是后台采集本机指标的周期，与前端自动刷新间隔保持一致。
const sampleInterval = 30 * time.Second
const localNodeID = types.LocalNodeID

type Server struct {
	store                         *storage.Store
	logger                        *slog.Logger
	nodes                         *nodesapi.Handler
	nginx                         *nginxapi.Handler
	tasks                         *tasksapi.Handler
	website                       *websites.Handler
	auth                          *auth.Handler
	ssl                           *sslapi.Handler
	monitoring                    *monitoringapi.Handler
	alertEmail                    *alertemailapi.Handler
	firewall                      *firewallapi.Handler
	ssh                           *sshapi.Handler
	terminal                      *terminalapi.Handler
	allowInsecureAgentConnections bool
	agents                        *agents.Handler
	files                         *fileapi.Handler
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
	s := &Server{store: store, logger: logger, allowInsecureAgentConnections: options.AllowInsecureAgentConnections}
	s.initAgents()
	s.website = websites.New(s.store, s.logger, websiteops.WebsiteManager{ConfigDir: nginxConfigDir}, s.agents.NotifyTask)
	s.initFeatures()
	defer func() {
		if s.files != nil {
			s.files.Close()
		}
		// 服务退出时唤醒所有仍在等待 Agent 回报的控制台请求，让它们立即结束。
		if s.ssl != nil {
			s.ssl.Close()
		}
		if s.monitoring != nil {
			s.monitoring.Close()
		}
		if s.alertEmail != nil {
			s.alertEmail.Close()
		}
		if s.firewall != nil {
			s.firewall.Close()
		}
		if s.ssh != nil {
			s.ssh.Close()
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

	if err := s.nodes.RefreshLocal(ctx); err != nil {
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
	s.initFeatures()

	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	if err := registerStaticRoutes(r, s); err != nil {
		return nil, err
	}
	// 控制台 API 统一要求会话认证；Agent 接口使用 Bearer 凭据，登录接口单独注册。
	api := r.Group("/api", s.auth.RequireAPI())
	api.Use(s.files.ForwardAgentFiles)
	registerAPIRoutes(api, s)
	registerAgentRoutes(r, s)
	r.GET("/api/agent/files", s.files.AgentFiles)
	s.terminal.RegisterSockets(r)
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
	s.website.RefreshNode(ctx, localNodeID)
	s.ssl.RefreshLocalCertificates(ctx)

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := s.nodes.RefreshLocal(ctx); err != nil {
				s.logger.Warn("local node sample failed", "error", err)
			}
			s.website.RefreshNode(ctx, localNodeID)
			s.ssl.RefreshLocalCertificates(ctx)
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
	r.GET("/", s.auth.RequirePage(), page)
	r.GET("/settings", s.auth.RequirePage(), page)
	r.GET("/nodes", s.auth.RequirePage(), page)
	r.GET("/nodes/:id", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/websites", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/websites/:websiteID/edit", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/tasks", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/files", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/ssl", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/ssl/:certID", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/terminal", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/monitoring", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/alert-emails", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/firewall", s.auth.RequirePage(), page)
	r.GET("/nodes/:id/ssh", s.auth.RequirePage(), page)
	r.GET("/favicon.ico", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	return nil
}

func registerAuthRoutes(r *gin.Engine, s *Server) {
	s.auth.Register(r)
	protected := r.Group("/api", s.auth.RequireAPI())
	s.agents.RegisterAdmin(protected)
}

func registerAPIRoutes(r gin.IRoutes, s *Server) {
	s.nodes.Register(r)
	s.nginx.Register(r)
	s.website.Register(r)
	s.tasks.Register(r)
	s.terminal.Register(r)
	// 文件页：本机直接执行，支持的 Agent 操作由文件通道同步转发。
	s.files.Register(r)
	// SSL 证书管理：acme.sh 环境、证书签发/续期/吊销/删除、部署与 DNS 凭据。
	s.ssl.Register(r)
	// 监控历史 API: 状态、开关、趋势、CSV 下载与 manual fold/drop cleanup.
	s.monitoring.Register(r)
	// 告警邮件 API：开关、邮件配置、测试发送与测试记录。
	s.alertEmail.Register(r)
	// 防火墙 API：本机与 Agent 节点的 firewalld 规则读取与变更。
	s.firewall.Register(r)
	// SSH API：本机与 Agent 节点的服务状态、配置、账号与日志。
	s.ssh.Register(r)
}

// initFeatures wires shared integrations before routes or sampling can use them.
func (s *Server) initFeatures() {
	s.initAgents()
	if s.nodes == nil {
		s.nodes = nodesapi.New(s.store, s.logger, s.closeNode)
	}
	if s.nginx == nil {
		s.nginx = nginxapi.New(s.store, s.logger, s.nodes.RefreshLocal, s.agents.NotifyTask)
	}
	if s.tasks == nil {
		s.tasks = tasksapi.New(s.store, s.logger)
	}

	if s.auth == nil {
		s.auth = auth.New(s.store)
	}
	if s.website == nil {
		s.website = websites.New(s.store, s.logger, websiteops.WebsiteManager{}, s.agents.NotifyTask)
	}
	if s.files == nil {
		s.files = fileapi.New(s.store, s.logger, func() bool { return s.allowInsecureAgentConnections })
	}
	if s.ssl == nil {
		s.ssl = sslapi.New(s.store, s.logger, func(ctx context.Context, values []types.Website) error { return s.website.Manager.Apply(ctx, values) }, s.nodes.RefreshLocal, s.agents.WakeNode)
	}
	if s.terminal == nil {
		s.terminal = terminalapi.New(s.store, s.logger, s.auth, func() bool { return s.allowInsecureAgentConnections })
	}
	if s.monitoring == nil {
		// 启用开关时 immediate sample through the shared local refresh callback; the
		// same fail-fast behavior as SSL uses after acme tasks.
		s.monitoring = monitoringapi.New(s.store, s.logger, s.nodes.RefreshLocal, s.agents.WakeNode)
	}
	if s.alertEmail == nil {
		// 告警邮件按节点自行发送：本机由控制中心直接提交 SMTP，Agent 通过
		// pull channel 在目标节点执行；唤醒复用与监控相同的回调。
		s.alertEmail = alertemailapi.New(s.store, s.logger, s.agents.WakeNode)
	}
	if s.firewall == nil {
		// 防火墙规则只保存在目标节点的 firewalld 里：本机由控制中心直接执行，
		// Agent 通过 pull channel 在目标节点执行；唤醒复用与监控相同的回调。
		s.firewall = firewallapi.New(s.store, s.logger, s.agents.WakeNode)
	}
	if s.ssh == nil {
		// SSH 状态与配置只保存在目标节点上：本机由控制中心直接执行，
		// Agent 通过 pull channel 在目标节点执行；唤醒复用与监控相同的回调。
		s.ssh = sshapi.New(s.store, s.logger, s.agents.WakeNode)
	}
}

func (s *Server) closeNode(nodeID, reason string) {
	s.terminal.CloseNode(nodeID, reason)
	s.files.CloseNode(nodeID)
}

func (s *Server) initAgents() {
	if s.agents == nil {
		s.agents = agents.New(s.store, s.logger, s.closeNode, func(ctx context.Context, nodeID string, task *storage.AgentTask) {
			s.ssl.InjectTaskSecrets(ctx, nodeID, task)
		})
	}
}

func registerAgentRoutes(r *gin.Engine, s *Server) {
	s.agents.RegisterAgent(r.Group("/api/agent"))
	r.GET("/api/agent/websites", s.website.ListAgentWebsites)
	r.PUT("/api/agent/websites/reachability", s.website.ReportAgentWebsiteReachability)
	r.GET("/api/agent/ssl/certificates", s.ssl.ListAgentCertificates)
	r.PUT("/api/agent/ssl/certificates", s.ssl.ReportAgentCertificates)
	r.GET("/api/agent/ssl/files", s.ssl.ListAgentFiles)
	r.PUT("/api/agent/ssl/files", s.ssl.ReportAgentFiles)
	r.GET("/api/agent/monitoring", s.monitoring.ListAgentMonitoring)
	r.PUT("/api/agent/monitoring", s.monitoring.ReportAgentMonitoring)
	r.GET("/api/agent/alert-emails", s.alertEmail.ListAgentEmails)
	r.PUT("/api/agent/alert-emails", s.alertEmail.ReportAgentEmails)
	r.GET("/api/agent/firewall", s.firewall.ListAgentFirewall)
	r.PUT("/api/agent/firewall", s.firewall.ReportAgentFirewall)
	r.GET("/api/agent/ssh", s.ssh.ListAgentSSH)
	r.PUT("/api/agent/ssh", s.ssh.ReportAgentSSH)
}
