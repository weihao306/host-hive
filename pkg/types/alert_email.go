package types

import "time"

// AlertEmailSettings 是控制中心保存的预留开关。自动告警与主动推送尚未接入，
// 开关不影响手动测试。未保存时默认 Enabled true、PushEnabled false，UpdatedAt 为空。
type AlertEmailSettings struct {
	Enabled     bool   `json:"enabled"`
	PushEnabled bool   `json:"push_enabled"`
	UpdatedAt   string `json:"updated_at,omitempty"`
}

// AlertEmailSettingsInput 是开关更新请求体。Enabled 与 PushEnabled 都必须出现，
// 缺失或类型错误返回 400。
type AlertEmailSettingsInput struct {
	Enabled     *bool `json:"enabled"`
	PushEnabled *bool `json:"push_enabled"`
}

// AlertEmail 是节点级告警邮件配置（一个节点可有多个收件人方向独立的配置，
// 行保存在该节点自己的 SQLite 数据库里）。To 是逗号分隔的收件人字符串。
// SMTP 密码不序列化，响应只返回 HasPassword。
type AlertEmail struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Enabled     bool      `json:"enabled"`
	SMTPHost    string    `json:"smtp_host"`
	SMTPPort    int       `json:"smtp_port"`
	Security    string    `json:"security"`
	Username    string    `json:"username"`
	HasPassword bool      `json:"has_password"`
	From        string    `json:"from"`
	To          string    `json:"to"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// AlertEmailInput 是创建与更新邮件配置的请求体。Security 为空按 tls，
// SMTPPort 为 0 按加密方式取默认端口；To 是逗号分隔的收件人字符串。
// Password 为空：创建表示不设密码，更新表示保留已保存的密码。
// Enabled 缺失时创建按启用、更新按保留现有开关。
type AlertEmailInput struct {
	Name     string `json:"name"`
	Enabled  *bool  `json:"enabled"`
	SMTPHost string `json:"smtp_host"`
	SMTPPort int    `json:"smtp_port"`
	Security string `json:"security"`
	Username string `json:"username"`
	Password string `json:"password"`
	From     string `json:"from"`
	To       string `json:"to"`
}

// AlertEmailList 是邮件配置列表接口的响应体；无配置时 Configs 是空数组。
type AlertEmailList struct {
	Configs []AlertEmail `json:"configs"`
}

// AlertEmailTestInput 是测试发送请求体。ConfigID 为空时使用请求内的临时参数
// （用于尚未保存的新配置）；非空时先读取该节点自己数据库中保存的配置，
// 请求中出现且合法的字段覆盖同名保存值，Password 为空表示使用该节点已保存的
// 密码。覆盖语义下 Name 只用于测试记录与邮件主题，不参与发送参数校验。
type AlertEmailTestInput struct {
	AlertEmailInput
	ConfigID string `json:"config_id"`
}

// AlertEmailTestStatus 是测试发送的成功响应；Message 是可直接展示给操作者的结果说明。
type AlertEmailTestStatus struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}

// 测试发送的记录与其他告警邮件发送记录一样保存在通知日志里，见
// pkg/types/alert_notification.go。
type AlertEmailTestLog struct {
	ID         string    `json:"id"`
	ConfigName string    `json:"config_name"`
	Success    bool      `json:"success"`
	Message    string    `json:"message"`
	CreatedAt  time.Time `json:"created_at"`
}

// 告警邮件 pull channel 的请求 kind：邮件配置、通知日志和测试发送都保存在节点
// 自己的 SQLite 数据库中（本机即控制中心主库；Agent 即该节点的本地库），因此
// Agent 节点的全部配置读写、测试与日志都通过 pull channel 在目标节点上执行，
// 与监控历史的读取通道同形。预留开关单独保存在控制中心。
const (
	AgentAlertEmailConfigs       = "configs"
	AgentAlertEmailConfigCreate  = "config_create"
	AgentAlertEmailConfigUpdate  = "config_update"
	AgentAlertEmailConfigDelete  = "config_delete"
	AgentAlertEmailTest          = "test"
	AgentAlertEmailLogs          = "logs" // Configuration history, compatible with older agents and servers.
	AgentAlertEmailNotifications = "notifications"
	AgentAlertEmailNotification  = "notification"
)

// AgentAlertEmailRequest 是控制中心下发给 Agent 节点的告警邮件请求。
// 创建与更新携带完整输入（Password 为空：创建表示不设密码、更新表示保留
// 该节点数据库中已保存的密文，明文密码不再离开节点）；测试携带测试输入，
// 已保存配置的密码在节点本地解密，只有未保存配置的临时密码会随请求传递；
// 日志查询携带归一化后的筛选条件，单条详情携带日志 ID。
type AgentAlertEmailRequest struct {
	ID       string                  `json:"id"`
	Kind     string                  `json:"kind"`
	ConfigID string                  `json:"config_id,omitempty"`
	Input    *AlertEmailInput        `json:"input,omitempty"`
	Test     *AlertEmailTestInput    `json:"test,omitempty"`
	List     *AlertNotificationQuery `json:"list,omitempty"`
	// NotificationID 是单条通知日志的 ID，仅 kind 为 notification 时使用。
	NotificationID string `json:"notification_id,omitempty"`
	// RemainingMillis 为控制中心发出响应时的剩余等待时间，避免依赖节点时钟同步。
	// nil 表示连接到尚未提供此字段的旧版控制中心。
	RemainingMillis *int64 `json:"remaining_millis,omitempty"`
}

// AgentAlertEmailResult 是 Agent 在本节点数据库上执行告警邮件请求后的回报；
// OK 为 false 时 Error 说明失败原因，等待中的控制台请求以 502/504 携带该
// 原因返回。Configs/Config/Notifications/Notification/Message 按 kind 填写；
// 配置响应不携带密码。
type AgentAlertEmailResult struct {
	ID            string                 `json:"id"`
	Kind          string                 `json:"kind"`
	OK            bool                   `json:"ok"`
	Error         string                 `json:"error,omitempty"`
	Configs       []AlertEmail           `json:"configs,omitempty"`
	Config        *AlertEmail            `json:"config,omitempty"`
	Tests         []AlertEmailTestLog    `json:"tests,omitempty"`
	Notifications *AlertNotificationList `json:"notifications,omitempty"`
	Notification  *AlertNotification     `json:"notification,omitempty"`
	Message       string                 `json:"message,omitempty"`
}
