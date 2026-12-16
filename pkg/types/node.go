package types

// Node 是受管主机的通用 API 数据结构。调用方可根据 ConnectionType 和
// Capabilities 判断节点支持的连接方式与操作能力，不应假设所有节点都支持全部功能。
type Node struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	Hostname       string   `json:"hostname"`
	IP             string   `json:"ip,omitempty"`
	ConnectionType string   `json:"connection_type"`
	Status         string   `json:"status"`
	Disabled       bool     `json:"disabled,omitempty"`
	OS             string   `json:"os"`
	Arch           string   `json:"arch"`
	Capabilities   []string `json:"capabilities"`
	Metrics        Metrics  `json:"metrics"`
	Nginx          Nginx    `json:"nginx"`
	// Acme 是节点上 acme.sh 环境的检测结果，SSL 证书功能依赖它。
	Acme       AcmeStatus `json:"acme"`
	LastSeenAt string     `json:"last_seen_at,omitempty"`
}

// LocalNodeID 是控制中心所在节点的固定 ID：本机节点的 API 路径与数据库记录都用它。
const LocalNodeID = "local"

// Node.ConnectionType 取值：local 表示由控制中心直接在本机执行，agent 表示由该节点
// 自己的 Agent 进程上报并执行。两侧与数据库列共用同一份取值。
const (
	NodeConnectionLocal = "local"
	NodeConnectionAgent = "agent"
)

// Node.Status 取值：online 表示最近一次心跳在窗口内，warning 表示心跳延迟，failed
// 表示心跳中断（后三者由采样周期按最近心跳年龄换算），offline 表示已接纳或已启用但
// 尚无心跳，pending 表示注册后等待管理员接纳，disabled 表示被管理员停用。
const (
	NodeStatusOnline   = "online"
	NodeStatusOffline  = "offline"
	NodeStatusWarning  = "warning"
	NodeStatusFailed   = "failed"
	NodeStatusPending  = "pending"
	NodeStatusDisabled = "disabled"
)

// Agent 注册凭据的注册方式：single 的凭据只能注册一个节点，batch 可重复注册直到
// 过期或撤销。请求中留空按 single 处理。
const (
	AgentEnrollmentModeSingle = "single"
	AgentEnrollmentModeBatch  = "batch"
)

// Nginx describes Nginx availability on a node.
type Nginx struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Enabled   bool   `json:"enabled"`
	Version   string `json:"version,omitempty"`
	// LogDir 是从 nginx -V 构建参数解析出的访问日志目录
	//（--http-log-path/--error-log-path 所在目录），未安装或无法解析时为空。
	LogDir         string   `json:"log_dir,omitempty"`
	InstallMethods []string `json:"install_methods"`
}

const NginxInstallMethodPackageManager = "package_manager"

// Metrics 表示某一时刻的资源快照。内存和磁盘数值的单位为字节；CPUCount
// 表示当前进程可见的逻辑 CPU 数量；CPUModel 为 /proc/cpuinfo 报告的处理器
// 型号字符串，未提供该字段的平台为空字符串；CPUMHz 为解析出的处理器频率
// （MHz，无法确定时为 0）；LoadAverage 为 1、5、15 分钟平均负载；
// UptimeSeconds 为系统运行时间（秒）。CPUTicksTotal 与 CPUTicksIdle 是 /
// proc/stat 的 cpu 汇总行累计计数（单位百毫秒，idle 含 idle、非休眠 idle、
// wait 与低优先 wait 字段），用于两次采样差分计算 CPU 使用率；0 表示
// 平台未提供该数据或节点上报版本无此字段。
type Metrics struct {
	CPUCount      int       `json:"cpu_count"`
	CPUModel      string    `json:"cpu_model"`
	CPUMHz        float64   `json:"cpu_mhz"`
	LoadAverage   []float64 `json:"load_average"`
	UptimeSeconds uint64    `json:"uptime_seconds"`
	MemoryTotal   uint64    `json:"memory_total_bytes"`
	MemoryUsed    uint64    `json:"memory_used_bytes"`
	DiskTotal     uint64    `json:"disk_total_bytes"`
	DiskUsed      uint64    `json:"disk_used_bytes"`
	// CPUTicks* 是单调累计值，重启时回到小值；0 时视为未提供，见上文。
	CPUTicksTotal uint64 `json:"cpu_ticks_total"`
	CPUTicksIdle  uint64 `json:"cpu_ticks_idle"`
}
