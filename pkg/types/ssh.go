package types

// SSHStatus 描述节点上 sshd 服务的运行状态、自启与实际监听地址。
type SSHStatus struct {
	State           string   `json:"state"` // running/stopped/not_installed/unavailable
	Autostart       *bool    `json:"autostart,omitempty"`
	ListenAddresses []string `json:"listen_addresses"`
	ObservedAt      string   `json:"observed_at"`
	CanStart        bool     `json:"can_start"`
}

// SSHSettings 是 sshd 当前生效配置（只读）。
type SSHSettings struct {
	Ports                  []int  `json:"ports"`
	PasswordAuthentication *bool  `json:"password_authentication,omitempty"`
	PubkeyAuthentication   *bool  `json:"pubkey_authentication,omitempty"`
	PermitRootLogin        string `json:"permit_root_login"`
	Source                 string `json:"source"`
	// Context 是生效值评估所用的连接上下文（如 root@localhost）；
	// 含 Match 规则时，不同账号/来源的生效值可能不同。
	Context string `json:"context,omitempty"`
}

// SSHLogSummary 是最近 24 小时登录结果汇总。
type SSHLogSummary struct {
	Success   int  `json:"success"`
	Failed    int  `json:"failed"`
	Total     int  `json:"total"`
	Available bool `json:"available"`
}

// SSHLog 是归一化的一条 SSH 登录记录。
type SSHLog struct {
	Time       string `json:"time"`
	Result     string `json:"result"` // success/failed
	User       string `json:"user"`
	Source     string `json:"source"`
	AuthMethod string `json:"auth_method"`
	Reason     string `json:"reason"`
}

// SSHAccount 是本地系统账号。
type SSHAccount struct {
	Name            string  `json:"name"`
	UID             int     `json:"uid"`
	GID             int     `json:"gid"`
	Home            string  `json:"home"`
	Shell           string  `json:"shell"`
	System          bool    `json:"system"`
	Locked          *bool   `json:"locked,omitempty"`
	KeyCount        *int    `json:"key_count,omitempty"`
	KeyFile         string  `json:"key_file"`
	KeyFileEditable bool    `json:"key_file_editable"`
	LastLogin       *string `json:"last_login,omitempty"`
}

// SSHKey 是 AuthorizedKeysFile 中的一条公钥。
type SSHKey struct {
	Fingerprint string `json:"fingerprint"`
	Type        string `json:"type"`
	Comment     string `json:"comment,omitempty"`
	Key         string `json:"key"`
}

// AgentSSHRequest 是控制中心下发到 Agent 节点的 SSH 请求。
type AgentSSHRequest struct {
	ID     string `json:"id"`
	Kind   string `json:"kind"` // status/settings/log_summary/logs/accounts/account_keys/import_key/remove_key/start
	User   string `json:"user,omitempty"`
	Key    string `json:"key,omitempty"`
	Index  int    `json:"index"`
	Range  string `json:"range,omitempty"`
	Result string `json:"result,omitempty"`
	Source string `json:"source,omitempty"`
	Limit  int    `json:"limit,omitempty"`
	Offset int    `json:"offset,omitempty"`
	// RemainingMillis 是控制中心下发时的剩余等待毫秒数，供 Agent 限制自身耗时。
	RemainingMillis int64 `json:"remaining_millis,omitempty"`
}

// AgentSSHResult 是 Agent 节点执行 SSH 请求后的回报。
type AgentSSHResult struct {
	ID       string         `json:"id"`
	OK       bool           `json:"ok"`
	Code     int            `json:"code,omitempty"`
	Error    string         `json:"error,omitempty"`
	Status   *SSHStatus     `json:"status,omitempty"`
	Settings *SSHSettings   `json:"settings,omitempty"`
	Summary  *SSHLogSummary `json:"summary,omitempty"`
	Logs     []SSHLog       `json:"logs"`
	Accounts []SSHAccount   `json:"accounts"`
	Keys     []SSHKey       `json:"keys"`
}
