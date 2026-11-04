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
	// WebsiteOpConfig 表示直接编辑站点的 Nginx 配置文件。
	WebsiteOpConfig = "config"
)

// 重定向规则支持的 HTTP 状态码：301 用于永久迁移，302 用于临时跳转。
const (
	WebsiteRedirectPermanent = 301
	WebsiteRedirectTemporary = 302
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
	Aliases    []string         `json:"aliases"`
	TargetType string           `json:"target_type"`
	Target     string           `json:"target"`
	ProxyHost  string           `json:"proxy_host"`
	Rewrites   []WebsiteRewrite `json:"rewrites"`
	// Proxies 是路径级代理规则；每条规则在站点的 server 块中生成一个 location 块，
	// 与基础配置中的根路径代理共同生效。
	Proxies []WebsiteProxy `json:"proxies"`
	// Redirects 是路径级重定向规则；每条启用的规则在站点的 server 块中生成一个
	// 精确匹配的 location，以 return 301/302 跳转到目标地址。
	Redirects []WebsiteRedirect `json:"redirects"`
	Note      string            `json:"note"`
	// LogEnabled 表示为该站点单独记录访问日志；LogPath 为日志文件的绝对路径，
	// 留空表示使用默认位置（nginx -V 解析出的日志目录 + 域名.log），在应用配置时解析。
	LogEnabled bool   `json:"log_enabled"`
	LogPath    string `json:"log_path,omitempty"`
	Enabled    bool   `json:"enabled"`
	// CustomConfig 是站点的自定义 Nginx 配置内容，原样写入该站点的配置文件；
	// 为空表示由 Host Hive 按网站字段自动生成 server 块。
	CustomConfig string `json:"custom_config,omitempty"`
	// EffectiveTargetType 与 EffectiveTarget 是站点实际生效的转发地址：使用自定义配置时为
	// 从配置内容中解析出的第一个 proxy_pass，否则与 target_type/target 相同。两者只用于展示
	// 与连通性探测，不持久化，由服务端在返回网站时填充。
	EffectiveTargetType string    `json:"effective_target_type,omitempty"`
	EffectiveTarget     string    `json:"effective_target,omitempty"`
	State               string    `json:"state"`
	Error               string    `json:"error,omitempty"`
	UpdatedAt           time.Time `json:"updated_at"`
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

// WebsiteProxy 是一条路径级反向代理规则。
type WebsiteProxy struct {
	Path       string `json:"path"`
	TargetType string `json:"target_type"`
	Target     string `json:"target"`
	Note       string `json:"note"`
}

// WebsiteRedirect 是一条路径级重定向规则：源路径精确匹配后跳转到目标地址。
type WebsiteRedirect struct {
	// Path 是源路径，以 / 开头，按精确匹配生效，不能为根路径 /。
	Path string `json:"path"`
	// Target 是目标地址：http/https 绝对 URL（跨域名跳转）或以 / 开头的站内路径。
	Target string `json:"target"`
	// Code 是响应状态码，仅支持 301（永久）和 302（临时）。
	Code int `json:"code"`
	// PreserveQuery 表示把原始查询字符串追加到目标地址。
	PreserveQuery bool `json:"preserve_query"`
	// Enabled 为 false 时规则只保存在网站记录中，不写入 Nginx 配置。
	Enabled bool `json:"enabled"`
}

type WebsiteInput struct {
	Domain     string           `json:"domain"`
	Aliases    []string         `json:"aliases"`
	TargetType string           `json:"target_type"`
	Target     string           `json:"target"`
	ProxyHost  string           `json:"proxy_host"`
	Rewrites   []WebsiteRewrite `json:"rewrites"`
	// Proxies 为 nil 表示调用方不修改该字段（更新时保留现有规则），空数组表示清空。
	Proxies []WebsiteProxy `json:"proxies"`
	// Redirects 为 nil 表示调用方不修改该字段（更新时保留现有规则），空数组表示清空。
	Redirects  []WebsiteRedirect `json:"redirects"`
	Note       string            `json:"note"`
	LogEnabled bool              `json:"log_enabled"`
	// LogPath 是站点访问日志文件的绝对路径；留空表示使用默认位置
	//（nginx -V 日志目录 + 域名.log），由节点在应用配置时解析。
	LogPath string `json:"log_path,omitempty"`
	Enabled *bool  `json:"enabled"`
}

// 配置文件内容的来源，说明返回给前端的 content 是节点上的实际配置还是控制中心保存的期望配置。
const (
	// WebsiteConfigSourceFile 表示内容读取自节点上的配置文件（本机节点）。
	WebsiteConfigSourceFile = "file"
	// WebsiteConfigSourceSaved 表示内容来自控制中心保存的期望配置；
	// Agent 节点的配置文件在远端主机上，控制中心无法直接读取。
	WebsiteConfigSourceSaved = "saved"
	// WebsiteConfigSourcePreview 表示节点上还没有该站点的配置文件（站点停用或尚未应用），
	// 内容是按当前网站配置渲染出的预览。
	WebsiteConfigSourcePreview = "preview"
)

// WebsiteConfig 是站点 Nginx 配置文件的读取与保存响应。
// Path 为配置文件路径：本机节点是绝对路径，Agent 节点只有文件名（目录由 Agent 在本机解析）。
type WebsiteConfig struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	// Custom 表示当前保存的是用户自定义配置，而不是按网站字段自动生成的内容。
	Custom bool   `json:"custom"`
	Source string `json:"source"`
	State  string `json:"state"`
	// EffectiveTargetType 与 EffectiveTarget 是保存后实际生效的转发地址，
	// 前端据此同步页面提示与网站列表，无需重新拉取网站详情。
	EffectiveTargetType string `json:"effective_target_type,omitempty"`
	EffectiveTarget     string `json:"effective_target,omitempty"`
	// Error 是站点最近一次应用配置失败的错误信息，随网站记录返回。
	Error     string    `json:"error,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
	// TaskID 只在 Agent 节点保存后返回：控制中心受理的 website.apply 任务。
	TaskID string `json:"task_id,omitempty"`
}

// WebsiteConfigInput 是保存站点配置文件的请求体；Content 为空表示恢复自动生成。
type WebsiteConfigInput struct {
	Content string `json:"content"`
}
