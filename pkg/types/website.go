package types

import "time"

const (
	WebsiteTargetURL     = "url"
	WebsiteTargetUNIX    = "unix"
	WebsiteStateApplied  = "applied"
	WebsiteStateDisabled = "disabled"
	WebsiteStateError    = "error"
)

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
