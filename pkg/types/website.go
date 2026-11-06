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

// 「代理配置」分区各能力的默认值：站点未显式设置时使用，渲染出的指令与这里的取值一致。
const (
	// WebsiteCacheDefaultKey 是默认缓存键：协议 + 发送主机 + 完整请求 URI（含查询参数）。
	WebsiteCacheDefaultKey = "$scheme$proxy_host$request_uri"
	// WebsiteCacheDefaultZoneSize 是缓存键索引占用共享内存的默认大小。
	WebsiteCacheDefaultZoneSize = "10m"
	// WebsiteCacheDefaultMaxSize 是磁盘缓存的默认容量上限，超出后按 LRU 淘汰。
	WebsiteCacheDefaultMaxSize = "1g"
	// WebsiteCacheDefaultInactive 是缓存项未被再次访问时的默认过期时间。
	WebsiteCacheDefaultInactive = "10m"
	// WebsiteCacheDefaultDir 是默认缓存目录，相对 Nginx prefix；每个站点在其下按域名建子目录。
	WebsiteCacheDefaultDir = "cache/host-hive"
	// WebsiteCacheDefaultStaticExpires 是静态资源默认下发给浏览器的缓存时长。
	WebsiteCacheDefaultStaticExpires = "7d"
	// WebsiteGzipDefaultLevel 是默认压缩档位，WebsiteGzipDefaultMinLength 是触发压缩的最小响应长度。
	WebsiteGzipDefaultLevel     = 5
	WebsiteGzipDefaultMinLength = "1k"
	// WebsiteAuthDefaultRealm 是 HTTP 认证弹窗默认显示的领域名。
	WebsiteAuthDefaultRealm = "Restricted"
	// WebsiteWebSocketDefaultTimeout 是启用 WebSocket 后的默认读写超时（秒）：
	// 远大于 Nginx 默认的 60 秒，避免长连接在空闲时被断开。
	WebsiteWebSocketDefaultTimeout = 3600
)

// WebsiteGzipDefaultTypes 返回默认参与压缩的 MIME 类型；text/html 由 Nginx 始终压缩，
// 不在列表中，否则 nginx -t 会报重复 MIME 类型告警。
func WebsiteGzipDefaultTypes() []string {
	return []string{
		"text/css", "text/plain", "text/xml",
		"application/javascript", "application/json", "application/xml",
		"image/svg+xml",
	}
}

// WebsiteCacheStaticExtensions 返回常用的静态资源后缀，供页面预填。
func WebsiteCacheStaticExtensions() []string {
	return []string{"css", "js", "jpg", "jpeg", "png", "webp", "svg", "ico"}
}

// AgentTaskWebsiteCachePurge 是清除站点缓存的任务类型：本机节点由控制中心直接执行，
// Agent 节点排队后由 Agent 在自己的主机上删除缓存目录内容。
const AgentTaskWebsiteCachePurge = "website.cache_purge"

// WebsiteOpCachePurge 是清除缓存操作写入任务 Method 的操作名。
const WebsiteOpCachePurge = "purge"

// WebsiteSettings 是「代理配置」分区管理的站点级 Nginx 能力集合：缓存、内容压缩、
// 访问控制、HTTP 认证和 WebSocket。零值表示全部关闭，渲染时不产生任何附加指令。
type WebsiteSettings struct {
	Cache     WebsiteCacheSettings     `json:"cache"`
	Gzip      WebsiteGzipSettings      `json:"gzip"`
	Access    WebsiteAccessSettings    `json:"access"`
	Auth      WebsiteAuthSettings      `json:"auth"`
	WebSocket WebsiteWebSocketSettings `json:"websocket"`
}

// WebsiteCacheSettings 是站点的代理缓存配置，对应 proxy_cache_path 与 proxy_cache 系列指令。
type WebsiteCacheSettings struct {
	// Enabled 为 false 时其余字段只保存不生效，不渲染任何缓存指令。
	Enabled bool `json:"enabled"`
	// Key 是 proxy_cache_key；留空使用 WebsiteCacheDefaultKey。
	Key string `json:"key,omitempty"`
	// ZoneSize 是缓存键索引的共享内存大小，MaxSize 是磁盘容量上限，
	// Inactive 是缓存项未被访问时的过期时间，留空使用默认值。
	ZoneSize string `json:"zone_size,omitempty"`
	MaxSize  string `json:"max_size,omitempty"`
	Inactive string `json:"inactive,omitempty"`
	// Valid 是 proxy_cache_valid 的时长：留空表示只缓存上游明确允许缓存的响应
	//（带 Cache-Control/Expires），设置后 200/301/302 响应一律按该时长缓存。
	Valid string `json:"valid,omitempty"`
	// Path 是缓存目录；留空使用 WebsiteCacheDefaultDir 下按域名派生的子目录。
	Path string `json:"path,omitempty"`
	// IgnoreHeaders 是 proxy_ignore_headers 的响应头名，例如 Set-Cookie、Cache-Control。
	IgnoreHeaders []string `json:"ignore_headers,omitempty"`
	// StaticExtensions 是静态资源后缀（不含点）；非空时生成一个按扩展名匹配的正则 location，
	// 命中后走站点根代理目标并额外下发浏览器缓存时长。
	StaticExtensions []string `json:"static_extensions,omitempty"`
	// StaticExpires 是静态资源下发给浏览器的缓存时长（expires 指令），留空使用默认值。
	StaticExpires string `json:"static_expires,omitempty"`
}

// WebsiteGzipSettings 是站点的内容压缩配置，对应 gzip 系列指令。
type WebsiteGzipSettings struct {
	Enabled bool `json:"enabled"`
	// Level 是压缩档位 1-9，MinLength 是触发压缩的最小响应长度（如 1k）；0 与空值使用默认。
	Level     int    `json:"level,omitempty"`
	MinLength string `json:"min_length,omitempty"`
	// Types 是参与压缩的 MIME 类型；留空使用 WebsiteGzipDefaultTypes。
	Types []string `json:"types,omitempty"`
}

// WebsiteAccessSettings 是站点的访问控制配置，对应 allow/deny 指令。
type WebsiteAccessSettings struct {
	// Deny 是黑名单：命中的 IP 或网段返回 403。
	Deny []string `json:"deny,omitempty"`
	// Allow 是白名单：非空时列表内地址放行，其余全部拒绝（渲染为末尾的 deny all）。
	// 黑名单先于白名单渲染，因此同时出现在两个列表中的地址仍被拒绝。
	Allow []string `json:"allow,omitempty"`
}

// WebsiteAuthSettings 是站点的 HTTP Basic 认证配置，对应 auth_basic 指令与密码文件。
type WebsiteAuthSettings struct {
	Enabled bool `json:"enabled"`
	// Realm 是认证弹窗显示的领域名；留空使用 WebsiteAuthDefaultRealm。
	Realm string `json:"realm,omitempty"`
	// Users 是允许访问的账号；启用认证但列表为空时校验失败，避免把站点锁死。
	Users []WebsiteAuthUser `json:"users,omitempty"`
	// FilePath 是节点上密码文件的绝对路径，由节点在应用配置时解析，不持久化、不由调用方指定。
	FilePath string `json:"file_path,omitempty"`
}

// WebsiteAuthUser 是一个 Basic 认证账号。
type WebsiteAuthUser struct {
	Username string `json:"username"`
	// Password 只在请求中携带新设置的明文密码，服务端哈希后保存，不落库、不返回。
	Password string `json:"password,omitempty"`
	// Hash 是已保存的 $apr1$ 密码哈希（Apache MD5-crypt，Nginx 原生支持）。
	// 更新请求中留空且未提供 Password 时，服务端按用户名沿用现有哈希。
	Hash string `json:"hash,omitempty"`
	// HasPassword 只在响应中出现：表示该账号已保存密码哈希。管理端响应不带 Hash，
	// 页面据此提示「已设置密码，留空表示不修改」。
	HasPassword bool `json:"has_password,omitempty"`
}

// WebsiteWebSocketSettings 是站点的 WebSocket 支持配置：为代理 location 附加升级头与超时。
type WebsiteWebSocketSettings struct {
	Enabled bool `json:"enabled"`
	// ReadTimeout 与 SendTimeout 是 proxy_read_timeout/proxy_send_timeout 的秒数，
	// 0 表示使用 WebsiteWebSocketDefaultTimeout。
	ReadTimeout int `json:"read_timeout,omitempty"`
	SendTimeout int `json:"send_timeout,omitempty"`
}

// WebsiteCachePurge 是清除站点缓存任务的载荷：Path 为空表示使用默认缓存目录。
type WebsiteCachePurge struct {
	Domain string `json:"domain"`
	Path   string `json:"path,omitempty"`
}

// WebsiteCachePurgeResult 是清除缓存的响应：Removed 是本机节点删除的缓存文件数，
// Agent 节点异步执行，只返回受理的任务 ID。
type WebsiteCachePurgeResult struct {
	Removed int    `json:"removed"`
	TaskID  string `json:"task_id,omitempty"`
}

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
	// Settings 是「代理配置」分区管理的站点级能力：缓存、压缩、访问控制、认证与 WebSocket。
	Settings WebsiteSettings `json:"settings"`
	Note     string          `json:"note"`
	// LogEnabled 表示为该站点单独记录访问日志；LogPath 为日志文件的绝对路径，
	// 留空表示使用默认位置（nginx -V 解析出的日志目录 + 域名.log），在应用配置时解析。
	LogEnabled bool   `json:"log_enabled"`
	LogPath    string `json:"log_path,omitempty"`
	Enabled    bool   `json:"enabled"`
	// CustomConfig 是站点的自定义 Nginx 配置内容，原样写入该站点的配置文件；
	// 为空表示由 Host Hive 按网站字段自动生成 server 块。
	CustomConfig string `json:"custom_config,omitempty"`
	// SSL 是站点部署的 HTTPS 证书配置；Enabled 为 true 时渲染 443 监听与证书指令。
	SSL WebsiteSSL `json:"ssl"`
	// ChallengeRoot 非空时在 server 块写入 ACME HTTP 挑战的静态 location
	//（签发期间临时注入，不持久化到数据库）。
	ChallengeRoot string `json:"challenge_root,omitempty"`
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
	Redirects []WebsiteRedirect `json:"redirects"`
	// Settings 为 nil 表示调用方不修改站点能力（例如基础配置、URL 代理分区），
	// 提交对象表示整体替换「代理配置」分区的全部设置。
	Settings   *WebsiteSettings `json:"settings"`
	Note       string           `json:"note"`
	LogEnabled bool             `json:"log_enabled"`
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
