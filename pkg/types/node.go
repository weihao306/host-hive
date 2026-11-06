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
// UptimeSeconds 为系统运行时间（秒）。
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
}
