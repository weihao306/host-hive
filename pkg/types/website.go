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
	Enabled    bool             `json:"enabled"`
	State      string           `json:"state"`
	Error      string           `json:"error,omitempty"`
	UpdatedAt  time.Time        `json:"updated_at"`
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
	Enabled    *bool            `json:"enabled"`
}
