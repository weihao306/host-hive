package schema

import (
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// 以下类型只用于 swag 注解引用的请求体和响应体建模，不参与运行时逻辑：
// 处理器中的请求体是就地声明的匿名结构体，响应多为 gin.H，
// 这里把它们显式写出来，使文档能给出真实字段而不是空的 object。

// ApiError 是统一的错误响应。
type ApiError = Error

// ApiErrorLine 是带定位行号的错误响应，例如 nginx -t 校验失败。
type ApiErrorLine struct {
	Error string `json:"error" example:"应用 Nginx 配置失败：nginx: configuration file test failed"`
	// Line 为 0 表示无法从 nginx 输出中解析出行号。
	Line int `json:"line" example:"12"`
} // @name server.apiErrorLine

// ApiStatus 是只返回操作结果的通用响应。
type ApiStatus struct {
	Status string `json:"status" example:"ok"`
} // @name server.apiStatus

// HealthResponse 是健康检查响应。
type HealthResponse struct {
	Status string `json:"status" example:"ok"`
} // @name server.healthResponse

// LoginRequest 是管理员登录请求体。
type LoginRequest struct {
	Username string `json:"username" example:"admin0001"`
	Password string `json:"password" example:"abcdefghijkl0123"`
} // @name server.loginRequest

// AuthStatusResponse 返回当前会话对应的管理员用户名。
type AuthStatusResponse struct {
	Username string `json:"username" example:"admin0001"`
} // @name server.authStatusResponse

// ChangeCredentialsRequest 是修改管理员用户名和密码的请求体；
// username 与 current_password 用于验证当前身份，新用户名须为 8 位、新密码须为 16 位 ASCII 字母或数字。
type ChangeCredentialsRequest struct {
	Username        string `json:"username" example:"admin0001"`
	CurrentPassword string `json:"current_password" example:"abcdefghijkl0123"`
	NewUsername     string `json:"new_username" example:"admin0002"`
	NewPassword     string `json:"new_password" example:"mnopqrstuvwx4567"`
} // @name server.changeCredentialsRequest

// NodeStatusRequest 是停用或启用节点的请求体；停用时同时结束该节点的终端会话并拒绝其后续上报。
type NodeStatusRequest struct {
	Disabled bool `json:"disabled" example:"true"`
} // @name server.nodeStatusRequest

// NginxConfirmedRequest 是 Nginx 服务操作的请求体；必须显式确认，否则返回 400。
type NginxConfirmedRequest struct {
	Confirmed bool `json:"confirmed" example:"true"`
} // @name server.nginxConfirmedRequest

// NginxOperationResponse 是本机 Nginx 操作成功后的响应，附带操作后的 Nginx 状态。
type NginxOperationResponse struct {
	Message string      `json:"message" example:"Nginx 已启动并设置为开机自启"`
	Nginx   types.Nginx `json:"nginx"`
} // @name server.nginxOperationResponse

// TaskAcceptedResponse 是 Agent 节点受理异步任务后的响应。
type TaskAcceptedResponse struct {
	Task storage.AgentTask `json:"task"`
} // @name server.taskAcceptedResponse

// AgentTaskResponse 是任务领取接口的响应；没有可领取任务时 task 为 null。
// Wake 为 true 表示长轮询因非任务事件（如证书文件读取请求）被唤醒后返回空结果，
// Agent 应立即拉取证书文件读取请求并重新领取，不必等待回退轮询间隔。
type AgentTaskResponse struct {
	Task *storage.AgentTask `json:"task"`
	Wake bool               `json:"wake,omitempty"`
} // @name server.agentTaskResponse

// TaskListStats 是节点全部任务的状态统计，不受分页和筛选条件影响。
type TaskListStats struct {
	Total     int64 `json:"total" example:"42"`
	Succeeded int64 `json:"succeeded" example:"30"`
	Failed    int64 `json:"failed" example:"4"`
	// Running 为排队中与执行中任务之和。
	Running int64 `json:"running" example:"8"`
} // @name server.taskListStats

// TaskListResponse 是一页任务记录、筛选命中总数和状态统计。
type TaskListResponse struct {
	Tasks    []TaskSummary `json:"tasks"`
	Total    int64         `json:"total" example:"42"`
	Page     int           `json:"page" example:"1"`
	PageSize int           `json:"page_size" example:"10"`
	Stats    TaskListStats `json:"stats"`
} // @name server.taskListResponse

// TaskDetailResponse 是任务详情响应，log 为从请求 offset 起的新增日志，log_offset 为下一次轮询应传入的偏移量。
type TaskDetailResponse struct {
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
} // @name server.taskDetailResponse

// TerminalUsersResponse 返回本机或已连接 Agent 的固定终端用户列表。
type TerminalUsersResponse struct {
	Users []TerminalUser `json:"users"`
} // @name server.terminalUsersResponse

// CreateEnrollmentRequest 是创建 Agent 注册凭据的请求体。
type CreateEnrollmentRequest struct {
	// TTLSeconds 为凭据有效期，取值 60 至 86400 秒。
	TTLSeconds int `json:"ttl_seconds" minimum:"60" maximum:"86400" example:"3600"`
	// Mode 为 single 时凭据只能注册一次，为 batch 时可重复注册直至过期或撤销；留空按 single 处理。
	Mode string `json:"mode" enums:"single,batch" example:"single"`
	// RequireApproval 为 true 时注册的节点进入待审批状态，接纳后才允许心跳上报。
	RequireApproval bool `json:"require_approval" example:"false"`
} // @name server.createEnrollmentRequest

// CreateEnrollmentResponse 是创建注册凭据的响应；token 只在此处明文返回一次，数据库只保存哈希。
type CreateEnrollmentResponse struct {
	ID              string `json:"id" example:"9f2c..."`
	Mode            string `json:"mode" enums:"single,batch" example:"single"`
	RequireApproval bool   `json:"require_approval" example:"false"`
	Token           string `json:"token" example:"d41d8cd98f00b204e9800998ecf8427e"`
	ExpiresAt       string `json:"expires_at" example:"2026-11-04T15:00:00Z"`
} // @name server.createEnrollmentResponse

// EnrollAgentRequest 是 Agent 用注册凭据换取节点凭据的请求体；node 至少需要 name 和 hostname。
type EnrollAgentRequest struct {
	Token string     `json:"token" example:"d41d8cd98f00b204e9800998ecf8427e"`
	Node  types.Node `json:"node"`
} // @name server.enrollAgentRequest

// EnrollAgentResponse 是注册成功的响应；credential 是该节点的专属凭据，只在此处明文返回一次。
type EnrollAgentResponse struct {
	NodeID     string `json:"node_id" example:"agent_1a2b3c"`
	Credential string `json:"credential" example:"7c9e66797425a1f0e0ef0e93b4e1c0a4"`
} // @name server.enrollAgentResponse

// AgentTaskResultRequest 是 Agent 上报任务执行结果的请求体。
type AgentTaskResultRequest struct {
	Status string `json:"status" enums:"running,succeeded,failed" example:"succeeded"`
	Error  string `json:"error" example:""`
} // @name server.agentTaskResultRequest

// AgentTaskLogRequest 是 Agent 追加任务日志的请求体；单次日志块上限 64 KiB。
type AgentTaskLogRequest struct {
	Chunk string `json:"chunk" example:"nginx: the configuration file syntax is ok"`
} // @name server.agentTaskLogRequest

// AgentWebsiteListResponse 返回凭据所属节点需要探测连通性的网站目标；
// 使用自定义配置的站点下发的是配置中实际生效的 proxy_pass 地址。
type AgentWebsiteListResponse struct {
	Websites []AgentWebsiteTarget `json:"websites"`
} // @name server.agentWebsiteListResponse

// ReachabilityReportRequest 是 Agent 上报探测结果的请求体；只能写入凭据所属节点自己的网站，
// 未知网站 ID 被忽略，单次超过 500 条返回 413。
type ReachabilityReportRequest struct {
	Results []types.WebsiteReachabilityReport `json:"results"`
} // @name server.reachabilityReportRequest

type TaskSummary struct {
	ID         string     `json:"id"`
	NodeID     string     `json:"node_id"`
	Type       string     `json:"type"`
	Method     string     `json:"method"`
	Status     string     `json:"status"`
	Dispatch   string     `json:"dispatch"`
	RunAt      *time.Time `json:"run_at,omitempty"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
} // @name server.taskSummary

type TerminalUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
} // @name server.terminalUser

type AgentWebsiteTarget struct {
	ID         string `json:"id"`
	TargetType string `json:"target_type"`
	Target     string `json:"target"`
} // @name server.agentWebsiteTarget

type SslIssueResponse struct {
	Certificate types.SSLCertificate `json:"certificate"`
	TaskID      string               `json:"task_id"`
} // @name server.sslIssueResponse

type SslTaskResponse struct {
	Status string `json:"status"`
	TaskID string `json:"task_id"`
} // @name server.sslTaskResponse

type SslSettingsResponse struct {
	Setting types.SSLSetting `json:"setting"`
	TaskID  string           `json:"task_id,omitempty"`
} // @name server.sslSettingsResponse
