package types

import "time"

const (
	WebsiteTargetURL     = "url"
	WebsiteTargetUNIX    = "unix"
	WebsiteStatePending  = "pending"
	WebsiteStateApplied  = "applied"
	WebsiteStateDisabled = "disabled"
	WebsiteStateError    = "error"
)

// 网站代理目标的连通性探测结果状态。探测只建立传输层连接（TCP 或 UNIX Socket），
// 不发送任何应用层请求，因此结果只表示 ip:port 是否可连接，不代表上游服务本身正常。
const (
	// WebsiteReachUnknown 表示尚未探测，或探测无法进行（例如无权限访问 UNIX Socket）。
	WebsiteReachUnknown = "unknown"
	// WebsiteReachOK 表示传输层连接成功。
	WebsiteReachOK = "ok"
	// WebsiteReachUnreachable 表示连接失败：被拒绝、超时、地址无法解析等。
	WebsiteReachUnreachable = "unreachable"
)

// WebsiteReachability 是代理目标最近一次连通性探测的结果，随网站一起返回给前端。
type WebsiteReachability struct {
	Status    string     `json:"status"`
	Error     string     `json:"error,omitempty"`
	LatencyMS int64      `json:"latency_ms,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

// WebsiteReachabilityReport 是一次探测结果的上报载荷：本机节点由控制中心探测后直接写入，
// Agent 节点由 Agent 在本机探测后上报。探测时间统一由控制中心写入，避免 Agent 时钟偏差。
type WebsiteReachabilityReport struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	LatencyMS int64  `json:"latency_ms,omitempty"`
}

// AgentTaskWebsiteApply 是控制中心下发给 Agent 的网站配置任务类型。
const AgentTaskWebsiteApply = "website.apply"

// website.apply 任务的操作来源，与域名一起写入任务 Method，供任务日志展示中文任务名。
const (
	WebsiteOpCreate = "create"
	WebsiteOpUpdate = "update"
	WebsiteOpDelete = "delete"
)

// WebsiteTaskMethod 生成 website.apply 任务的 Method 值，格式为 "<操作>:<域名>"。
func WebsiteTaskMethod(op, domain string) string {
	return op + ":" + domain
}

// Website describes one HTTP reverse-proxy site managed on a node.
type Website struct {
	ID         string           `json:"id"`
	NodeID     string           `json:"node_id"`
	Domain     string           `json:"domain"`
	TargetType string           `json:"target_type"`
	Target     string           `json:"target"`
	ProxyHost  string           `json:"proxy_host"`
	Rewrites   []WebsiteRewrite `json:"rewrites"`
	Note       string           `json:"note"`
	// LogEnabled 表示为该站点单独记录访问日志；LogPath 为日志文件的绝对路径，
	// 留空表示使用默认位置（nginx -V 解析出的日志目录 + 域名.log），在应用配置时解析。
	LogEnabled bool      `json:"log_enabled"`
	LogPath    string    `json:"log_path,omitempty"`
	Enabled    bool      `json:"enabled"`
	State      string    `json:"state"`
	Error      string    `json:"error,omitempty"`
	UpdatedAt  time.Time `json:"updated_at"`
	// Reachability 是代理目标的最近一次连通性探测结果；
	// 本机节点由控制中心探测，Agent 节点由 Agent 探测后上报。
	Reachability WebsiteReachability `json:"reachability"`
	// TaskID 只在响应中出现：远程节点保存后返回受理的 Agent 任务，
	// 前端据此进入轮询；不参与持久化。
	TaskID string `json:"task_id,omitempty"`
}

type WebsiteRewrite struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type WebsiteInput struct {
	Domain     string           `json:"domain"`
	TargetType string           `json:"target_type"`
	Target     string           `json:"target"`
	ProxyHost  string           `json:"proxy_host"`
	Rewrites   []WebsiteRewrite `json:"rewrites"`
	Note       string           `json:"note"`
	LogEnabled bool             `json:"log_enabled"`
	// LogPath 是站点访问日志文件的绝对路径；留空表示使用默认位置
	//（nginx -V 日志目录 + 域名.log），由节点在应用配置时解析。
	LogPath string `json:"log_path,omitempty"`
	Enabled *bool  `json:"enabled"`
}
