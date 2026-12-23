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

// FirewallStatus.State 的三种状态：运行中、已安装但未运行、不可用（未安装或无法查询）。
const (
	FirewallStateRunning     = "running"
	FirewallStateStopped     = "stopped"
	FirewallStateUnavailable = "unavailable"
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
	State       string         `json:"state"`
	DefaultZone string         `json:"default_zone,omitempty"`
	Zone        string         `json:"zone,omitempty"`
	Zones       []string       `json:"zones"`
	Rules       []FirewallRule `json:"rules"`
}

type FirewallChange struct {
	Zone      string           `json:"zone"`
	Operation string           `json:"operation"`
	Rule      FirewallRuleSpec `json:"rule"`
}

type AgentFirewallRequest struct {
	ID              string          `json:"id"`
	Zone            string          `json:"zone,omitempty"`
	Change          *FirewallChange `json:"change,omitempty"`
	RemainingMillis int64           `json:"remaining_millis"`
}

type AgentFirewallResult struct {
	ID     string         `json:"id"`
	OK     bool           `json:"ok"`
	Status FirewallStatus `json:"status"`
	Code   int            `json:"code,omitempty"`
	Error  string         `json:"error,omitempty"`
}
