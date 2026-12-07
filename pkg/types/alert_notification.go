package types

import "time"

// 通知日志是节点侧的告警邮件发送记录：每发送一次（无论成功失败）写一行，
// 保留最近 30 天。当前只有手动测试发送会写入日志；事件与触发对象字段是
// 自动告警的预留形状，接入新事件时不需要再改结构。事件名称在写入时保存
// 快照，配置改名或删除后日志仍按当时的名称显示。
const (
	// AlertEventTest 是手动测试发送的事件代码。
	AlertEventTest = "test"
	// AlertEventTestLabel 是测试事件在日志中显示的名称。
	AlertEventTestLabel = "测试邮件"
)

// 通知日志的发送状态，同时也是列表接口 status 筛选的取值。
const (
	AlertNotificationStatusSent   = "sent"
	AlertNotificationStatusFailed = "failed"
)

// AlertNotificationInput 是写入一条通知日志的入口。Event 与 EventLabel 必填；
// TriggeredAt 为空按发送时间填写；Attempts 小于 1 按 1 次处理；Success 为 false
// 时 Detail 是失败原因，为 true 时 Detail 是可直接展示的成功说明。
type AlertNotificationInput struct {
	Event       string     `json:"event"`
	EventLabel  string     `json:"event_label"`
	ConfigID    string     `json:"config_id,omitempty"`
	ConfigName  string     `json:"config_name,omitempty"`
	Recipients  string     `json:"recipients,omitempty"`
	Object      string     `json:"object,omitempty"`
	TriggeredAt *time.Time `json:"triggered_at,omitempty"`
	Attempts    int        `json:"attempts,omitempty"`
	Success     bool       `json:"success"`
	Detail      string     `json:"detail,omitempty"`
	Summary     string     `json:"summary,omitempty"`
}

// AlertNotification 是一条通知日志记录。Status 是 sent 或 failed；Detail 在失败时
// 是失败原因原文，成功时是发送结果说明；Summary 是通知内容摘要。
type AlertNotification struct {
	ID          string    `json:"id"`
	Event       string    `json:"event"`
	EventLabel  string    `json:"event_label"`
	ConfigID    string    `json:"config_id,omitempty"`
	ConfigName  string    `json:"config_name,omitempty"`
	Recipients  string    `json:"recipients,omitempty"`
	Object      string    `json:"object,omitempty"`
	TriggeredAt time.Time `json:"triggered_at"`
	Attempts    int       `json:"attempts"`
	Status      string    `json:"status"`
	Detail      string    `json:"detail"`
	Summary     string    `json:"summary"`
	CreatedAt   time.Time `json:"created_at"`
}

// AlertNotificationOption 是某节点日志中出现过的事件（事件代码、名称快照与条数），
// 供列表页的事件筛选下拉使用；未出现过的事件不会出现在选项里。
type AlertNotificationOption struct {
	Event string `json:"event"`
	Label string `json:"label"`
	Count int64  `json:"count"`
}

// AlertNotificationList 是一页通知日志、筛选命中总数、保留天数和事件选项。
type AlertNotificationList struct {
	Logs          []AlertNotification       `json:"logs"`
	Total         int64                     `json:"total"`
	Page          int                       `json:"page"`
	PageSize      int                       `json:"page_size"`
	RetentionDays int                       `json:"retention_days"`
	Events        []AlertNotificationOption `json:"events"`
}

// AlertNotificationQuery 是通知日志的筛选条件。Range 取 24h、7d、30d（其他值按
// 7d）；Event 为空表示全部事件；Status 取 sent 或 failed；Search 匹配事件名称、
// 收件人、说明和摘要；ConfigID 非空时只看某个邮件配置的发送记录（邮件配置编辑区
// 用它读取自己最近的结果）。Page 从 1 开始。Agent 节点的查询由控制中心归一化后
// 随请求下发，节点按同一语义执行。
type AlertNotificationQuery struct {
	Range    string `json:"range,omitempty"`
	Event    string `json:"event,omitempty"`
	Status   string `json:"status,omitempty"`
	Search   string `json:"search,omitempty"`
	ConfigID string `json:"config_id,omitempty"`
	Page     int    `json:"page,omitempty"`
	PageSize int    `json:"page_size,omitempty"`
}
