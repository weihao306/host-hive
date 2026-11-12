package server

import (
	"time"

	// docs 是 swag 生成的 OpenAPI 规范包，init 时把规范注册给 gin-swagger 读取。
	_ "host-hive/docs"
	"host-hive/internal/storage"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// Host Hive 控制中心 HTTP API。
//
// 文档由 swag 从各处理器的注解生成，运行 make swagger 重新生成 docs/ 下的规范。
//
// @title Host Hive API
// @version 1.0
// @description Host Hive 控制中心的 HTTP API。接口分两类认证方式：
// @description - 管理接口（/api/auth、/api/nodes、/api/agents 等）使用登录后的会话 Cookie host_hive_session。
// @description   文档页与控制台同源，浏览器发起请求时会自动携带该 Cookie，因此可以直接使用 Try it out。
// @description - Agent 接口（/api/agent/*）使用 Authorization: Bearer <节点凭据>。凭据只在注册响应中明文返回一次，
// @description   需要点击右上角 Authorize 手工填入 AgentBearer。
// @description 除 /healthz 和 Agent 注册接口外，所有接口都要求已认证；未认证时页面请求跳转 /login，
// @description API 与文档资源返回 401。写操作还要求请求携带与 Host 一致的 Origin 头，浏览器会自动附带。
// @description 警告：Try it out 会真实执行请求。Nginx 安装与卸载、服务启停、删除节点、删除网站都会立即作用于
// @description 目标主机，删除类操作不可撤销；浏览生产环境的文档时不要执行写操作。
// @license.name AGPL-3.0
// @license.url https://www.gnu.org/licenses/agpl-3.0.txt
// @BasePath /
// @tag.name 系统
// @tag.description 健康检查
// @tag.name 认证
// @tag.description 管理员登录、会话与凭证管理
// @tag.name 节点
// @tag.description 本机与 Agent 节点的信息、指标和状态
// @tag.name Nginx
// @tag.description Nginx 安装与服务操作；本机节点同步执行且仅接受回环连接，Agent 节点排队固定任务
// @tag.name 网站
// @tag.description 反向代理站点的增删改查与站点配置文件编辑
// @tag.name 任务
// @tag.description Agent 固定任务的执行记录与日志
// @tag.name 终端
// @tag.description Web 终端的会话记录、可选用户和 WebSocket 连接
// @tag.name Agent 接入
// @tag.description 管理员会话使用的注册凭据、待审批节点和节点凭证管理
// @tag.name Agent 上报
// @tag.description Agent 使用节点凭据调用的注册、心跳、任务领取与结果上报接口
// @securityDefinitions.apikey AgentBearer
// @description Agent 节点凭据，请求头形如 Authorization: Bearer <credential>。凭据只在注册响应中明文返回一次。
// @in header
// @name Authorization

// registerSwaggerRoutes 在 /swagger 下挂载 API 文档页面。
// 文档完整枚举了控制台接口，因此与页面一样要求管理员会话；未认证时的响应方式见 requireDocsAuth。
func registerSwaggerRoutes(r *gin.Engine, s *Server) {
	r.GET("/swagger/*any", s.requireDocsAuth(), ginSwagger.WrapHandler(swaggerFiles.Handler))
}

// 以下类型只用于 swag 注解引用的请求体和响应体建模，不参与运行时逻辑：
// 处理器中的请求体是就地声明的匿名结构体，响应多为 gin.H，
// 这里把它们显式写出来，使文档能给出真实字段而不是空的 object。

// apiError 是统一的错误响应。
type apiError struct {
	Error string `json:"error" example:"错误说明"`
}

// apiErrorLine 是带定位行号的错误响应，例如 nginx -t 校验失败。
type apiErrorLine struct {
	Error string `json:"error" example:"应用 Nginx 配置失败：nginx: configuration file test failed"`
	// Line 为 0 表示无法从 nginx 输出中解析出行号。
	Line int `json:"line" example:"12"`
}

// apiStatus 是只返回操作结果的通用响应。
type apiStatus struct {
	Status string `json:"status" example:"ok"`
}

// healthResponse 是健康检查响应。
type healthResponse struct {
	Status string `json:"status" example:"ok"`
}

// loginRequest 是管理员登录请求体。
type loginRequest struct {
	Username string `json:"username" example:"admin0001"`
	Password string `json:"password" example:"abcdefghijkl0123"`
}

// authStatusResponse 返回当前会话对应的管理员用户名。
type authStatusResponse struct {
	Username string `json:"username" example:"admin0001"`
}

// changeCredentialsRequest 是修改管理员用户名和密码的请求体；
// username 与 current_password 用于验证当前身份，新用户名须为 8 位、新密码须为 16 位 ASCII 字母或数字。
type changeCredentialsRequest struct {
	Username        string `json:"username" example:"admin0001"`
	CurrentPassword string `json:"current_password" example:"abcdefghijkl0123"`
	NewUsername     string `json:"new_username" example:"admin0002"`
	NewPassword     string `json:"new_password" example:"mnopqrstuvwx4567"`
}

// nodeStatusRequest 是停用或启用节点的请求体；停用时同时结束该节点的终端会话并拒绝其后续上报。
type nodeStatusRequest struct {
	Disabled bool `json:"disabled" example:"true"`
}

// nginxConfirmedRequest 是 Nginx 服务操作的请求体；必须显式确认，否则返回 400。
type nginxConfirmedRequest struct {
	Confirmed bool `json:"confirmed" example:"true"`
}

// nginxOperationResponse 是本机 Nginx 操作成功后的响应，附带操作后的 Nginx 状态。
type nginxOperationResponse struct {
	Message string      `json:"message" example:"Nginx 已启动并设置为开机自启"`
	Nginx   types.Nginx `json:"nginx"`
}

// taskAcceptedResponse 是 Agent 节点受理异步任务后的响应。
type taskAcceptedResponse struct {
	Task storage.AgentTask `json:"task"`
}

// agentTaskResponse 是任务领取接口的响应；没有可领取任务时 task 为 null。
// Wake 为 true 表示长轮询因非任务事件（如证书文件读取请求）被唤醒后返回空结果，
// Agent 应立即拉取证书文件读取请求并重新领取，不必等待回退轮询间隔。
type agentTaskResponse struct {
	Task *storage.AgentTask `json:"task"`
	Wake bool               `json:"wake,omitempty"`
}

// taskListStats 是节点全部任务的状态统计，不受分页和筛选条件影响。
type taskListStats struct {
	Total     int64 `json:"total" example:"42"`
	Succeeded int64 `json:"succeeded" example:"30"`
	Failed    int64 `json:"failed" example:"4"`
	// Running 为排队中与执行中任务之和。
	Running int64 `json:"running" example:"8"`
}

// taskListResponse 是一页任务记录、筛选命中总数和状态统计。
type taskListResponse struct {
	Tasks    []taskSummary `json:"tasks"`
	Total    int64         `json:"total" example:"42"`
	Page     int           `json:"page" example:"1"`
	PageSize int           `json:"page_size" example:"10"`
	Stats    taskListStats `json:"stats"`
}

// taskDetailResponse 是任务详情响应，log 为从请求 offset 起的新增日志，log_offset 为下一次轮询应传入的偏移量。
type taskDetailResponse struct {
	ID         string     `json:"id" example:"task_1a2b3c"`
	NodeID     string     `json:"node_id" example:"local"`
	Type       string     `json:"type" example:"nginx.reload"`
	Method     string     `json:"method" example:"reload:example.com"`
	Status     string     `json:"status" enums:"queued,running,succeeded,failed,expired" example:"succeeded"`
	Dispatch   string     `json:"dispatch" enums:"immediate,background,scheduled" example:"immediate"`
	RunAt      *time.Time `json:"run_at"`
	Error      string     `json:"error"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at"`
	FinishedAt *time.Time `json:"finished_at"`
	Log        string     `json:"log" example:"nginx: the configuration file syntax is ok"`
	LogOffset  int        `json:"log_offset" example:"46"`
}

// terminalUsersResponse 返回本机或已连接 Agent 的固定终端用户列表。
type terminalUsersResponse struct {
	Users []terminalUser `json:"users"`
}

// createEnrollmentRequest 是创建 Agent 注册凭据的请求体。
type createEnrollmentRequest struct {
	// TTLSeconds 为凭据有效期，取值 60 至 86400 秒。
	TTLSeconds int `json:"ttl_seconds" minimum:"60" maximum:"86400" example:"3600"`
	// Mode 为 single 时凭据只能注册一次，为 batch 时可重复注册直至过期或撤销；留空按 single 处理。
	Mode string `json:"mode" enums:"single,batch" example:"single"`
	// RequireApproval 为 true 时注册的节点进入待审批状态，接纳后才允许心跳上报。
	RequireApproval bool `json:"require_approval" example:"false"`
}

// createEnrollmentResponse 是创建注册凭据的响应；token 只在此处明文返回一次，数据库只保存哈希。
type createEnrollmentResponse struct {
	ID              string `json:"id" example:"9f2c..."`
	Mode            string `json:"mode" enums:"single,batch" example:"single"`
	RequireApproval bool   `json:"require_approval" example:"false"`
	Token           string `json:"token" example:"d41d8cd98f00b204e9800998ecf8427e"`
	ExpiresAt       string `json:"expires_at" example:"2026-11-04T15:00:00Z"`
}

// enrollAgentRequest 是 Agent 用注册凭据换取节点凭据的请求体；node 至少需要 name 和 hostname。
type enrollAgentRequest struct {
	Token string     `json:"token" example:"d41d8cd98f00b204e9800998ecf8427e"`
	Node  types.Node `json:"node"`
}

// enrollAgentResponse 是注册成功的响应；credential 是该节点的专属凭据，只在此处明文返回一次。
type enrollAgentResponse struct {
	NodeID     string `json:"node_id" example:"agent_1a2b3c"`
	Credential string `json:"credential" example:"7c9e66797425a1f0e0ef0e93b4e1c0a4"`
}

// agentTaskResultRequest 是 Agent 上报任务执行结果的请求体。
type agentTaskResultRequest struct {
	Status string `json:"status" enums:"running,succeeded,failed" example:"succeeded"`
	Error  string `json:"error" example:""`
}

// agentTaskLogRequest 是 Agent 追加任务日志的请求体；单次日志块上限 64 KiB。
type agentTaskLogRequest struct {
	Chunk string `json:"chunk" example:"nginx: the configuration file syntax is ok"`
}

// agentWebsiteListResponse 返回凭据所属节点需要探测连通性的网站目标；
// 使用自定义配置的站点下发的是配置中实际生效的 proxy_pass 地址。
type agentWebsiteListResponse struct {
	Websites []agentWebsiteTarget `json:"websites"`
}

// reachabilityReportRequest 是 Agent 上报探测结果的请求体；只能写入凭据所属节点自己的网站，
// 未知网站 ID 被忽略，单次超过 500 条返回 413。
type reachabilityReportRequest struct {
	Results []types.WebsiteReachabilityReport `json:"results"`
}
