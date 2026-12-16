// Package storage 中的本文件保存节点级告警邮件的通知日志（设计稿
// docs/mockups/security/node-alert-logs.svg）：一次发送一行，成功与失败都记录，
// 新的在前，按节点保留最近 30 天（写入时顺带清理更旧的行，不需要额外调度）。
// 日志与邮件配置一样保存在节点自己的 SQLite 数据库里：本机节点即控制中心主库，
// Agent 节点即该节点的本地库，控制中心不留副本。
//
// 事件名称与邮件配置名称都是写入时的快照，配置改名或删除后日志仍按当时的名称
// 显示。当前只有手动测试发送会写入日志；event 与 object 是自动告警的预留字段。
package storage

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

// alertNotificationRetention 是通知日志的保留窗口；写入时清理窗口外的行。
const alertNotificationRetention = 30 * 24 * time.Hour

// MaxNotificationEventLength 等是通知日志各列的长度上限，与表结构一致；
// 写入时超出部分截断，接口层用同一组常量在请求阶段就拒绝过长的筛选值。
const (
	MaxNotificationEventLength      = 32
	MaxNotificationLabelLength      = 64
	MaxNotificationConfigIDLength   = 64
	MaxNotificationRecipientsLength = 1024
	MaxNotificationObjectLength     = 255
	MaxNotificationTextLength       = 4000
)

// ErrAlertNotificationNotFound 表示指定节点下不存在这条通知日志。
var ErrAlertNotificationNotFound = errors.New("alert notification log not found")

// AlertNotificationRetention 返回固定的保留天数，接口与页面用它显示「保留最近
// N 天」，不在调用方复制字面量。
func AlertNotificationRetention() int {
	return int(alertNotificationRetention / (24 * time.Hour))
}

// alertNotificationRanges 是列表接口接受的时间窗口，最大窗口即保留窗口；
// 控制中心把归一化后的 range 下发给 Agent 节点，两侧用同一份取值表，
// 各自按本地时钟计算窗口起点。
var alertNotificationRanges = map[string]time.Duration{
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": alertNotificationRetention,
}

// AlertNotificationDefaultRange 是未提供 range 时使用的窗口。
const AlertNotificationDefaultRange = "7d"

// AlertNotificationDefaultPageSize 与 AlertNotificationMaxPageSize 是通知日志分页的
// 默认页大小与上限：控制中心归一化查询时用它拒绝越界的 page_size，Agent 只补默认值
// （查询由控制中心归一化后下发，两侧用同一份取值才不会在不同版本间错位）。
const (
	AlertNotificationDefaultPageSize = 25
	AlertNotificationMaxPageSize     = 100
)

// AlertNotificationRangeValues 返回按窗口从短到长排列的 range 取值，供文档与
// 页面构造筛选选项。
func AlertNotificationRangeValues() []string {
	return []string{"24h", "7d", "30d"}
}

// AlertNotificationWindow 返回 range 参数对应的时间窗口；空值按默认窗口，
// 未知值返回错误。
func AlertNotificationWindow(rangeValue string) (time.Duration, error) {
	if strings.TrimSpace(rangeValue) == "" {
		return alertNotificationRanges[AlertNotificationDefaultRange], nil
	}
	window, ok := alertNotificationRanges[rangeValue]
	if !ok {
		return 0, fmt.Errorf("range 必须是 %s", strings.Join(AlertNotificationRangeValues(), "、"))
	}
	return window, nil
}

// AlertNotificationLog 是一条告警邮件发送记录。Success 为 false 时 Detail 是
// 失败原因，为 true 时 Detail 是可直接展示的成功说明；Summary 是通知内容摘要。
//
// SortKey 是 created_at 的 Unix 纳秒整数副本，时间窗口筛选与「新的在前」排序
// 都用它：created_at 是可变长度的 RFC3339Nano 文本，同一秒内是否带小数位会让
// 文本顺序与真实时间顺序不一致，而日志分页需要一个稳定、可走索引的全序。
type AlertNotificationLog struct {
	ID          string    `gorm:"primaryKey;size:64"`
	NodeID      string    `gorm:"column:node_id;size:64;not null;index:alert_notification_node_time,priority:1"`
	SortKey     int64     `gorm:"column:sort_key;not null;index:alert_notification_node_time,priority:2"`
	Event       string    `gorm:"size:32;not null"`
	EventLabel  string    `gorm:"column:event_label;size:64;not null"`
	ConfigID    string    `gorm:"column:config_id;size:64;not null;index"`
	ConfigName  string    `gorm:"column:config_name;size:64;not null"`
	Recipients  string    `gorm:"type:text;not null"`
	Object      string    `gorm:"size:255;not null"`
	TriggeredAt Timestamp `gorm:"column:triggered_at;type:text;not null"`
	Attempts    int       `gorm:"not null"`
	Success     bool      `gorm:"not null"`
	Detail      string    `gorm:"type:text;not null"`
	Summary     string    `gorm:"type:text;not null"`
	CreatedAt   Timestamp `gorm:"column:created_at;type:text;not null"`
}

// TableName 固定表名，避免 GORM 复数化与文档漂移。
func (AlertNotificationLog) TableName() string { return "alert_notification_log" }

// AlertNotificationFilter 描述通知日志的筛选与分页条件。Since 为零值时不限时间
// （即整个保留窗口）；Status 取 sent 或 failed，其他值按不筛选处理；ConfigID
// 非空时只看某个邮件配置的发送记录。
type AlertNotificationFilter struct {
	Since    time.Time
	Event    string
	Status   string
	Query    string
	ConfigID string
	Offset   int
	Limit    int
}

// RecordAlertNotification 写入一条通知日志，并把该节点更旧的记录裁剪掉。
// 日志是展示用审计，写入失败不应影响发送本身的响应，调用方可以忽略错误并记日志。
func (s *Store) RecordAlertNotification(ctx context.Context, nodeID string, entry types.AlertNotificationInput) error {
	event := strings.TrimSpace(entry.Event)
	if event == "" {
		return errors.New("notification event is required")
	}
	label := strings.TrimSpace(entry.EventLabel)
	if label == "" {
		label = event
	}
	now := Timestamp{Time: time.Now().UTC()}
	triggered := now
	if entry.TriggeredAt != nil && !entry.TriggeredAt.IsZero() {
		triggered = Timestamp{Time: entry.TriggeredAt.UTC()}
	}
	attempts := entry.Attempts
	if attempts < 1 {
		attempts = 1
	}
	suffix, err := randomCredential(6)
	if err != nil {
		return err
	}
	record := AlertNotificationLog{
		ID:          "mail_" + now.Format("20060102150405") + "_" + suffix,
		NodeID:      nodeID,
		Event:       truncateRunes(event, MaxNotificationEventLength),
		EventLabel:  truncateRunes(label, MaxNotificationLabelLength),
		ConfigID:    truncateRunes(strings.TrimSpace(entry.ConfigID), MaxNotificationConfigIDLength),
		ConfigName:  truncateRunes(strings.TrimSpace(entry.ConfigName), MaxNotificationLabelLength),
		Recipients:  truncateRunes(strings.TrimSpace(entry.Recipients), MaxNotificationRecipientsLength),
		Object:      truncateRunes(strings.TrimSpace(entry.Object), MaxNotificationObjectLength),
		TriggeredAt: triggered,
		Attempts:    attempts,
		Success:     entry.Success,
		Detail:      truncateRunes(strings.TrimSpace(entry.Detail), MaxNotificationTextLength),
		Summary:     truncateRunes(strings.TrimSpace(entry.Summary), MaxNotificationTextLength),
		CreatedAt:   now,
		SortKey:     now.UnixNano(),
	}
	return retryOnBusy(func() error {
		return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.WithContext(ctx).Create(&record).Error; err != nil {
				return fmt.Errorf("record alert notification: %w", err)
			}
			return s.pruneAlertNotificationsTx(ctx, tx, nodeID, time.Now().UTC())
		})
	})
}

// pruneAlertNotificationsTx 删除该节点保留窗口之外的通知日志。
func (s *Store) pruneAlertNotificationsTx(ctx context.Context, tx *gorm.DB, nodeID string, now time.Time) error {
	cutoff := now.Add(-alertNotificationRetention).UnixNano()
	if err := tx.WithContext(ctx).Where("node_id = ? AND sort_key < ?", nodeID, cutoff).Delete(&AlertNotificationLog{}).Error; err != nil {
		return fmt.Errorf("prune alert notifications: %w", err)
	}
	return nil
}

// ListAlertNotifications 按时间窗口、事件、发送结果和关键词筛选通知日志，新的
// 在前分页返回；同时返回保留窗口内出现过的事件选项，供页面枚举筛选下拉。
func (s *Store) ListAlertNotifications(ctx context.Context, nodeID string, filter AlertNotificationFilter) (types.AlertNotificationList, error) {
	result := types.AlertNotificationList{
		Logs:          []types.AlertNotification{},
		PageSize:      filter.Limit,
		RetentionDays: AlertNotificationRetention(),
		Events:        []types.AlertNotificationOption{},
	}
	now := time.Now().UTC()
	windowStart := now.Add(-alertNotificationRetention)
	since := windowStart
	if filter.Since.After(since) {
		since = filter.Since
	}
	filtered := func() *gorm.DB {
		query := s.db.WithContext(ctx).Model(&AlertNotificationLog{}).
			Where("node_id = ? AND sort_key >= ?", nodeID, since.UnixNano())
		if filter.Event != "" {
			query = query.Where("event = ?", filter.Event)
		}
		if filter.ConfigID != "" {
			query = query.Where("config_id = ?", filter.ConfigID)
		}
		switch filter.Status {
		case types.AlertNotificationStatusSent:
			query = query.Where("success = ?", true)
		case types.AlertNotificationStatusFailed:
			query = query.Where("success = ?", false)
		}
		if filter.Query != "" {
			like := "%" + escapeLikePattern(filter.Query) + "%"
			query = query.Where("(event_label LIKE ? ESCAPE '\\' OR recipients LIKE ? ESCAPE '\\' OR detail LIKE ? ESCAPE '\\' OR summary LIKE ? ESCAPE '\\' OR config_name LIKE ? ESCAPE '\\')", like, like, like, like, like)
		}
		return query
	}
	if err := filtered().Count(&result.Total).Error; err != nil {
		return result, fmt.Errorf("count alert notifications: %w", err)
	}
	var records []AlertNotificationLog
	list := filtered().Order("sort_key DESC").Order("id DESC")
	if filter.Limit > 0 {
		list = list.Offset(filter.Offset).Limit(filter.Limit)
	}
	if err := list.Find(&records).Error; err != nil {
		return result, fmt.Errorf("list alert notifications: %w", err)
	}
	for _, record := range records {
		result.Logs = append(result.Logs, record.toTypes())
	}
	// 事件选项按整个保留窗口统计，不随当前筛选条件变化，避免下拉随筛选自己变空。
	var options []struct {
		Event string
		Label string
		Count int64
	}
	err := s.db.WithContext(ctx).Model(&AlertNotificationLog{}).
		Select("event", "MAX(event_label) AS label", "COUNT(*) AS count").
		Where("node_id = ? AND sort_key >= ?", nodeID, windowStart.UnixNano()).
		Group("event").Order("event").Scan(&options).Error
	if err != nil {
		return result, fmt.Errorf("list alert notification events: %w", err)
	}
	for _, option := range options {
		result.Events = append(result.Events, types.AlertNotificationOption{Event: option.Event, Label: option.Label, Count: option.Count})
	}
	return result, nil
}

// GetAlertNotification 返回单条通知日志；不存在返回 ErrAlertNotificationNotFound。
func (s *Store) GetAlertNotification(ctx context.Context, nodeID, id string) (types.AlertNotification, error) {
	var record AlertNotificationLog
	cutoff := time.Now().Add(-alertNotificationRetention).UnixNano()
	err := s.db.WithContext(ctx).Where("node_id = ? AND id = ? AND sort_key >= ?", nodeID, id, cutoff).Take(&record).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return types.AlertNotification{}, ErrAlertNotificationNotFound
	}
	if err != nil {
		return types.AlertNotification{}, fmt.Errorf("get alert notification: %w", err)
	}
	return record.toTypes(), nil
}

// ListAlertEmailTests projects notification rows into the legacy test history format.
func (s *Store) ListAlertEmailTests(ctx context.Context, nodeID, configID string) ([]types.AlertEmailTestLog, error) {
	var records []AlertNotificationLog
	cutoff := time.Now().Add(-alertNotificationRetention).UnixNano()
	err := s.db.WithContext(ctx).
		Where("node_id = ? AND config_id = ? AND event = ? AND sort_key >= ?", nodeID, configID, types.AlertEventTest, cutoff).
		Order("sort_key DESC").Order("id DESC").Limit(10).Find(&records).Error
	if err != nil {
		return nil, fmt.Errorf("list alert email tests: %w", err)
	}
	logs := make([]types.AlertEmailTestLog, 0, len(records))
	for _, record := range records {
		message := record.Detail
		if record.Success && record.Summary != "" {
			message = record.Summary
		}
		logs = append(logs, types.AlertEmailTestLog{
			ID: record.ID, ConfigName: record.ConfigName, Success: record.Success,
			Message: message, CreatedAt: record.CreatedAt.UTC(),
		})
	}
	return logs, nil
}

func (l AlertNotificationLog) toTypes() types.AlertNotification {
	status := types.AlertNotificationStatusFailed
	if l.Success {
		status = types.AlertNotificationStatusSent
	}
	return types.AlertNotification{
		ID:          l.ID,
		Event:       l.Event,
		EventLabel:  l.EventLabel,
		ConfigID:    l.ConfigID,
		ConfigName:  l.ConfigName,
		Recipients:  l.Recipients,
		Object:      l.Object,
		TriggeredAt: l.TriggeredAt.UTC(),
		Attempts:    l.Attempts,
		Status:      status,
		Detail:      l.Detail,
		Summary:     l.Summary,
		CreatedAt:   l.CreatedAt.UTC(),
	}
}

// legacyAlertEmailTestLog 是早期版本的测试发送记录表，只用于启动时把已有记录
// 迁移进通知日志；迁移完成后旧表删除。
type legacyAlertEmailTestLog struct {
	ID         string    `gorm:"primaryKey;size:64"`
	NodeID     string    `gorm:"column:node_id;size:64;not null"`
	ConfigID   string    `gorm:"column:config_id;size:64;not null"`
	ConfigName string    `gorm:"column:config_name;size:64;not null"`
	Success    bool      `gorm:"not null"`
	Message    string    `gorm:"type:text;not null"`
	CreatedAt  Timestamp `gorm:"column:created_at;type:text;not null"`
}

func (legacyAlertEmailTestLog) TableName() string { return "alert_email_test_log" }

// backfillAlertNotificationLogs 把旧测试记录表里的行搬进通知日志（事件固定为
// 测试邮件，触发时间取原记录时间），成功后删除旧表。返回迁移的行数；没有旧表
// 时返回 0。
func backfillAlertNotificationLogs(db *gorm.DB) (int64, error) {
	if !db.Migrator().HasTable("alert_email_test_log") {
		return 0, nil
	}
	var migrated int64
	err := db.Transaction(func(tx *gorm.DB) error {
		var legacy []legacyAlertEmailTestLog
		if err := tx.Order("created_at").Order("id").Find(&legacy).Error; err != nil {
			return fmt.Errorf("read legacy alert email tests: %w", err)
		}
		for _, record := range legacy {
			// 旧表只有 created_at，触发时间与排序键都取同一个时刻。
			if record.CreatedAt.IsZero() {
				record.CreatedAt = Timestamp{Time: time.Now().UTC()}
			}
			notification := AlertNotificationLog{
				ID:          record.ID,
				NodeID:      record.NodeID,
				Event:       types.AlertEventTest,
				EventLabel:  types.AlertEventTestLabel,
				ConfigID:    record.ConfigID,
				ConfigName:  record.ConfigName,
				Object:      record.ConfigName,
				TriggeredAt: record.CreatedAt,
				Attempts:    1,
				Success:     record.Success,
				Detail:      record.Message,
				CreatedAt:   record.CreatedAt,
				SortKey:     record.CreatedAt.UnixNano(),
			}
			if record.Success {
				// 旧记录只在成功时保存「已发送至 …」，作为摘要展示；失败原因留在说明列。
				notification.Summary = record.Message
				notification.Detail = ""
			}
			if err := tx.Create(&notification).Error; err != nil {
				return fmt.Errorf("backfill alert notification: %w", err)
			}
			if err := tx.Delete(&legacyAlertEmailTestLog{}, "id = ?", record.ID).Error; err != nil {
				return fmt.Errorf("remove legacy alert email test: %w", err)
			}
			migrated++
		}
		if err := tx.Migrator().DropTable("alert_email_test_log"); err != nil {
			return fmt.Errorf("drop legacy alert email test table: %w", err)
		}
		return nil
	})
	return migrated, err
}

// truncateRunes 按字符数截断，超出时保留前 limit 个字符并追加省略号；
// 记录写入不应因为一次异常的长文本而失败。
func truncateRunes(value string, limit int) string {
	if limit <= 0 {
		return value
	}
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit]) + "…"
}
