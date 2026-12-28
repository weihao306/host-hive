package types

// 节点防火墙（firewalld）功能的共享数据结构与协议常量。规则只保存在目标节点的
// firewalld 里：本机节点由控制中心直接读写，Agent 节点经 pull channel 在目标
// 节点执行，控制中心不保存任何副本。

// 防火墙规则类型（FirewallChange.Rule.Kind / FirewallRuleSpec.Kind），控制中心、
// Agent 与 internal/system/firewall 三端引用同一份取值。
const (
	FirewallRulePorts    = "ports"    // 开放端口或端口范围
	FirewallRuleSources  = "sources"  // 来源 IP 允许、丢弃或拒绝
	FirewallRuleForwards = "forwards" // 端口转发
)

// 防火墙规则操作：add 添加（运行时与持久层都写入缺失的层）、remove 移除。
const (
	FirewallOperationAdd    = "add"
	FirewallOperationRemove = "remove"
)

// 端口与转发规则支持的传输层协议。
const (
	FirewallProtocolTCP = "tcp"
	FirewallProtocolUDP = "udp"
)

// IP 来源规则的动作：允许、丢弃或拒绝。
const (
	FirewallActionAccept = "accept"
	FirewallActionDrop   = "drop"
	FirewallActionReject = "reject"
)

// FirewallStatus.State 的四种状态：运行中、已安装但未运行、未安装、不可用（无法查询）。
const (
	FirewallStateRunning      = "running"
	FirewallStateStopped      = "stopped"
	FirewallStateNotInstalled = "not_installed"
	FirewallStateUnavailable  = "unavailable"
)

type FirewallRuleSpec struct {
	Kind      string `json:"kind"`
	Port      string `json:"port,omitempty"`
	Protocol  string `json:"protocol,omitempty"`
	Source    string `json:"source,omitempty"`
	Action    string `json:"action,omitempty"`
	ToPort    string `json:"to_port,omitempty"`
	ToAddress string `json:"to_address,omitempty"`
}

type FirewallRule struct {
	FirewallRuleSpec
	Runtime   bool `json:"runtime"`
	Permanent bool `json:"permanent"`
}

type FirewallStatus struct {
	State         string         `json:"state"`
	DefaultZone   string         `json:"default_zone,omitempty"`
	Zone          string         `json:"zone,omitempty"`
	Zones         []string       `json:"zones"`
	Rules         []FirewallRule `json:"rules"`
	CanSetRunning bool           `json:"can_set_running"`
	// ObservedAt 是状态观测时间（RFC3339，UTC）：view=state 回报最近一次观测
	// 的时间，实时读取回报本次读取时间。旧契约与实时规则响应省略该字段。
	ObservedAt string `json:"observed_at,omitempty"`
	// NeedsRefresh 表示观测已过期（超过两个采样周期），页面据此显示「待刷新」
	// 并重新查询；缺省为 false。
	NeedsRefresh bool `json:"needs_refresh,omitempty"`
}

type FirewallStateChange struct {
	Running *bool `json:"running"`
}

type FirewallChange struct {
	Zone      string           `json:"zone"`
	Operation string           `json:"operation"`
	Rule      FirewallRuleSpec `json:"rule"`
}

// Firewall view modes for GET /api/nodes/:id/firewall. An empty value keeps
// the legacy contract (a live read of zones and rules); state returns the
// latest observed state; rules reads zones and rules live. The fresh flag
// (AgentFirewallRequest.Fresh) verifies the state view live, bypassing the
// observation cache.
const (
	FirewallViewAll   = ""
	FirewallViewState = "state"
	FirewallViewRules = "rules"
)

// AgentFirewallRequest is the pending request format for firewall pull channel.
// Zone is optional: when empty the Agent reads the default zone. Change is
// applied only when Running is non-nil; it is nil for a pure state query.
// View selects the query mode (see Firewall view modes); it is ignored when a
// write accompanies the request and by Agents without the firewall-view
// capability, which keep the legacy full-status response.
type AgentFirewallRequest struct {
	ID      string          `json:"id"`
	Zone    string          `json:"zone,omitempty"`
	Change  *FirewallChange `json:"change,omitempty"`
	Running *bool           `json:"running,omitempty"`
	View    string          `json:"view,omitempty"`
	// Fresh marks a live verification for view=state: the Agent bypasses the
	// observation cache and probes the state directly. Only meaningful together
	// with View=state; ignored by other modes and by Agents without the
	// firewall-state-fresh capability.
	Fresh           bool  `json:"fresh,omitempty"`
	RemainingMillis int64 `json:"remaining_millis"`
}

type AgentFirewallResult struct {
	ID     string         `json:"id"`
	OK     bool           `json:"ok"`
	Status FirewallStatus `json:"status"`
	Code   int            `json:"code,omitempty"`
	Error  string         `json:"error,omitempty"`
}
