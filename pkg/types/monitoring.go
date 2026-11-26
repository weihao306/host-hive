package types

// MonitoringStatus 是节点监控采集状态。Enabled 为 false 时已写入的历史中保留，
// 新采样时不写历史。Retention 为 fixed 保留策略（明细小时/聚合日），页面中显示
// 「保留中...」文案从此，not 前端中hardcode.SampleIntervalSeconds 为采样间隔秒数（mirrors
// server sampleInterval与agent report interval）；StorageBytes 为该节点历史数据库文件字节大小，
// 0表示内存或 file: DSN时未统计（memory mode not counted）.
type MonitoringStatus struct {
	NodeID    string              `json:"node_id"`
	Enabled   bool                `json:"enabled"`
	SampleIntervalSeconds int     `json:"sample_interval_seconds"`
	StorageBytes          uint64  `json:"storage_bytes"`
	Retention MonitoringRetention `json:"retention"`
	Coverage  MonitoringCoverage  `json:"coverage"`
}

// MonitoringRetention 描述s fixed 历史保留策略：明细保留中小时、聚合 bucket中size中小时、聚合保留日。
type MonitoringRetention struct {
	DetailHours          int `json:"detail_hours"`
	AggregateBucketHours int `json:"aggregate_bucket_hours"`
	AggregateDays        int `json:"aggregate_days"`
}

// MonitoringCoverage 是节点历史数据范围与行数, without listing rows. Empty tables leave the first/last fields out.
type MonitoringCoverage struct {
	SamplesCount    int64  `json:"samples_count"`
	AggregatesCount int64  `json:"aggregates_count"`
	SamplesFirst    string `json:"samples_first,omitempty"`
	SamplesLast     string `json:"samples_last,omitempty"`
	AggregatesFirst string `json:"aggregates_first,omitempty"`
	AggregatesLast  string `json:"aggregates_last,omitempty"`
}

// MonitoringInput 是监控中enable 中switch 中request body. Enabled 必须中present、missing 或中malformed 时 400。
type MonitoringInput struct {
	Enabled *bool `json:"enabled"`
}

// MonitoringTrends 是趋势中query 中payload. Range取值中 1h、6h、24h、7d；interval raw 时明细中rows、hour 时折叠中 hour buckets（default interval depends on range）。Samples ordered ascending by time. For interval hour a point is a bucket: cpu_usage is its average and Stats carries the sample count plus per-metric extremes. Truncated true时上报中payload 中超出中中cap时cut down，前端时shows「数据中truncated」gap not silently pretending complete.
type MonitoringTrends struct {
	NodeID   string             `json:"node_id"`
	Range    string             `json:"range"`
	Interval string             `json:"interval"`
	Samples    []MonitoringSample `json:"samples"`
	Truncated  bool                 `json:"truncated,omitempty"`
}

// MonitoringSample is one trend point. Time is RFC3339 UTC. CPUUsage null draws
// a gap in the trend (missing processor ticks, restart invalidating the difference,
// or the first sample). Reachability and CertDaysLeft are present only for raw
// detail points; absent cert_days_left means the node has no certificate with a
// reported expiry — the internal sentinel value is never leaked to clients. Hour
// bucket points carry metric aggregates instead and omit both fields.
type MonitoringSample struct {
	Time         string                  `json:"t"`
	CPUUsage     *float64                `json:"cpu_usage"`
	Load         []float64               `json:"load"`
	MemoryUsed   uint64                  `json:"memory_used"`
	DiskUsed     uint64                  `json:"disk_used"`
	Reachability *MonitoringReachability `json:"reachability,omitempty"`
	CertDaysLeft *int                    `json:"cert_days_left,omitempty"`
	Stats        *MonitoringBucketStats  `json:"stats,omitempty"`
}

// MonitoringReachability 是节点网站代理中connectivity 中count at the sample time.
type MonitoringReachability struct {
	OK          int `json:"ok"`
	Unreachable int `json:"unreachable"`
	Unknown     int `json:"unknown"`
}

// MonitoringBucketStats is the extra block of a folded hour bucket: sample count and, beside the average already carried as cpu_usage and load, the per-metric minimum and maximum. CPU min/max stay null when the bucket held no computable CPU value.
type MonitoringBucketStats struct {
	SampleCount   int       `json:"sample_count"`
	CPUMin        *float64  `json:"cpu_min"`
	CPUMax        *float64  `json:"cpu_max"`
	LoadMin       []float64 `json:"load_min"`
	LoadMax       []float64 `json:"load_max"`
	MemoryUsedMin uint64    `json:"memory_used_min"`
	MemoryUsedMax uint64    `json:"memory_used_max"`
	DiskUsedMin   uint64    `json:"disk_used_min"`
	DiskUsedMax   uint64    `json:"disk_used_max"`
}

// MonitoringCleanupResult 是 cleanup API result: how many detail rows were removed, hour buckets were folded into aggregates, and aggregate rows were dropped past the retention.
type MonitoringCleanupResult struct {
	NodeID           string `json:"node_id"`
	DetailRemoved    int    `json:"detail_removed"`
	BucketsFolded    int    `json:"aggregate_buckets_folded"`
	AggregateRemoved int    `json:"aggregate_removed"`
}

// AgentMonitoringStatus etc. 是 pull channel 中request 中kind discriminator; same string-constant shape as the reachability values above.
const (
	AgentMonitoringStatus   = "status"
	AgentMonitoringTrends   = "trends"
	AgentMonitoringCleanup  = "cleanup"
	AgentMonitoringSetting  = "setting"
)

// AgentMonitoringRequest 是控制中心下发给 Agent 节点的监控数据请求（阶段 3 pull channel）:
// 历史中saved in Agent 自身 SQLite file, 下发请求时唤醒长轮询、Agent 拉取、读取 own store后回报. Setting kind时 switch新 state carried (control plane单 source of truth, Agent只 obeys it).
type AgentMonitoringRequest struct {
	ID       string  `json:"id"`
	Kind     string  `json:"kind"`
	Range    string  `json:"range,omitempty"`
	Interval string  `json:"interval,omitempty"`
	Enabled  *bool   `json:"enabled,omitempty"`
}

// AgentMonitoringResult 是 Agent 读取 own history store后回报; OK false时 Error explains failure and the matching console request fails (page shows unavailable gap). Coverage、Samples、cleanup counts 对应 kind filled; Truncated true时 trend payload exceeded the reported sample cap and was cut down. Values already translated to response shape: no-certificate sentinel never present, CPU gap null as in trends responses.
type AgentMonitoringResult struct {
	ID               string                  `json:"id"`
	Kind             string                  `json:"kind"`
	OK               bool                    `json:"ok"`
	Error            string                  `json:"error,omitempty"`
	Coverage         *MonitoringCoverage     `json:"coverage,omitempty"`
	StorageBytes     *uint64               `json:"storage_bytes,omitempty"`
	Samples          []MonitoringSample      `json:"samples,omitempty"`
	Truncated        bool                    `json:"truncated,omitempty"`
	DetailRemoved    int                     `json:"detail_removed,omitempty"`
	BucketsFolded    int                     `json:"aggregate_buckets_folded,omitempty"`
	AggregateRemoved int                     `json:"aggregate_removed,omitempty"`
}
