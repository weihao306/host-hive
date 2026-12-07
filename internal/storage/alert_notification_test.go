package storage

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"
)

// recordTest is a small helper writing one test-send notification so the tests
// below stay readable; it fails the test on any storage error.
func recordTest(t *testing.T, store *Store, nodeID string, entry types.AlertNotificationInput) {
	t.Helper()
	if entry.Event == "" {
		entry.Event = types.AlertEventTest
	}
	if entry.EventLabel == "" {
		entry.EventLabel = types.AlertEventTestLabel
	}
	if err := store.RecordAlertNotification(context.Background(), nodeID, entry); err != nil {
		t.Fatalf("record notification: %v", err)
	}
}

// allWindow uses the full retention window.
func allWindow() AlertNotificationFilter {
	return AlertNotificationFilter{Limit: 100}
}

func TestAlertNotificationRecordsAndPrunesRetentionWindow(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	cutoff := time.Now().UTC().Add(-time.Duration(AlertNotificationRetention())*24*time.Hour - time.Hour)
	if err := store.db.Create(&AlertNotificationLog{
		ID:          "mail_old",
		NodeID:      "local",
		Event:       types.AlertEventTest,
		EventLabel:  types.AlertEventTestLabel,
		TriggeredAt: Timestamp{Time: cutoff},
		Attempts:    1,
		CreatedAt:   Timestamp{Time: cutoff},
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := store.db.Create(&AlertNotificationLog{
		ID:          "mail_other_old",
		NodeID:      "agent_1",
		SortKey:     cutoff.UnixNano(),
		Event:       types.AlertEventTest,
		EventLabel:  types.AlertEventTestLabel,
		TriggeredAt: Timestamp{Time: cutoff},
		CreatedAt:   Timestamp{Time: cutoff},
	}).Error; err != nil {
		t.Fatal(err)
	}

	recordTest(t, store, "local", types.AlertNotificationInput{Recipients: "ops@example.com", Success: true})

	list, err := store.ListAlertNotifications(ctx, "local", allWindow())
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Logs) != 1 {
		t.Fatalf("total = %d logs = %+v, want only the new row on this node", list.Total, list.Logs)
	}
	if list.RetentionDays != AlertNotificationRetention() {
		t.Fatalf("retention_days = %d, want %d", list.RetentionDays, AlertNotificationRetention())
	}
	// Pruning is per node; another node's aged row is untouched.
	var otherCount int64
	if err := store.db.Model(&AlertNotificationLog{}).Where("id = ?", "mail_other_old").Count(&otherCount).Error; err != nil || otherCount != 1 {
		t.Fatalf("aged row on other node: count = %d, err = %v", otherCount, err)
	}
	other, err := store.ListAlertNotifications(ctx, "agent_1", AlertNotificationFilter{Since: time.Now().Add(-alertNotificationRetention), Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if other.Total != 0 || len(other.Logs) != 0 || len(other.Events) != 0 {
		t.Fatalf("30-day list includes an expired row: %+v", other)
	}
	if _, err := store.GetAlertNotification(ctx, "agent_1", "mail_other_old"); !errors.Is(err, ErrAlertNotificationNotFound) {
		t.Fatalf("expired detail error = %v, want not found", err)
	}
}

func TestAlertNotificationListFiltersAndEvents(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	recordTest(t, store, "local", types.AlertNotificationInput{
		ConfigID: "eml_1", ConfigName: "运维告警", Recipients: "ops@example.com",
		Summary: "测试邮件已发送至 ops@example.com", Success: true,
	})
	recordTest(t, store, "local", types.AlertNotificationInput{
		ConfigID:   "eml_1",
		ConfigName: "运维告警",
		Recipients: "ops@example.com",
		Detail:     "SMTP 认证失败",
	})
	recordTest(t, store, "local", types.AlertNotificationInput{
		Event: "cert.expiring", EventLabel: "SSL 证书即将到期", ConfigID: "eml_2", ConfigName: "证书通知",
		Object: "www.example.com", Recipients: "oncall@example.com", Summary: "剩余 12 天", Success: true,
	})
	// An aged row stays out of short windows but is visible in the whole retention window.
	aged := time.Now().UTC().Add(-26 * time.Hour)
	if err := store.db.Create(&AlertNotificationLog{
		ID: "mail_aged", NodeID: "local", Event: "node.task_failed", EventLabel: "节点任务失败",
		Recipients: "ops@example.com", Detail: "Nginx 重载失败", TriggeredAt: Timestamp{Time: aged},
		CreatedAt: Timestamp{Time: aged}, SortKey: aged.UnixNano(),
	}).Error; err != nil {
		t.Fatal(err)
	}

	list, err := store.ListAlertNotifications(ctx, "local", allWindow())
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 4 || len(list.Logs) != 4 {
		t.Fatalf("total = %d, want every row in the retention window", list.Total)
	}
	// Newest first: the certificate send, the failed test, the successful test,
	// then the aged row written 26 h ago.
	if list.Logs[0].Event != "cert.expiring" {
		t.Fatalf("first row = %+v, want the most recent send", list.Logs[0])
	}
	if list.Logs[1].Status != types.AlertNotificationStatusFailed || list.Logs[2].Status != types.AlertNotificationStatusSent {
		t.Fatalf("statuses = %q %q, want failed then sent", list.Logs[1].Status, list.Logs[2].Status)
	}
	if list.Logs[3].ID != "mail_aged" {
		t.Fatalf("last row = %s, want the aged row last", list.Logs[3].ID)
	}
	if list.Logs[0].TriggeredAt.IsZero() {
		t.Fatalf("first row has no triggered_at: %+v", list.Logs[0])
	}
	if len(list.Events) != 3 {
		t.Fatalf("events = %+v, want one option per distinct event", list.Events)
	}
	wantEvents := []string{"cert.expiring", "node.task_failed", types.AlertEventTest}
	for i, want := range wantEvents {
		if list.Events[i].Event != want || list.Events[i].Count == 0 || list.Events[i].Label == "" {
			t.Fatalf("event option %d = %+v, want event %q with its label and a count", i, list.Events[i], want)
		}
	}

	window, err := AlertNotificationWindow("24h")
	if err != nil {
		t.Fatal(err)
	}
	short, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{
		Since: time.Now().UTC().Add(-window), Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if short.Total != 3 {
		t.Fatalf("24h total = %d, want the aged row excluded", short.Total)
	}

	failed, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{
		Since: time.Now().UTC().Add(-7 * 24 * time.Hour), Status: types.AlertNotificationStatusFailed, Limit: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Two rows failed: the test send and the aged task failure, newest first.
	if failed.Total != 2 || failed.Logs[0].Detail != "SMTP 认证失败" || failed.Logs[1].ID != "mail_aged" {
		t.Fatalf("failed filter = %+v, want only the failed sends newest first", failed.Logs)
	}

	byEvent, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{Event: "cert.expiring", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if byEvent.Total != 1 || byEvent.Logs[0].EventLabel != "SSL 证书即将到期" || byEvent.Logs[0].Object != "www.example.com" {
		t.Fatalf("event filter = %+v, want the certificate row", byEvent.Logs)
	}

	byConfig, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{ConfigID: "eml_1", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if byConfig.Total != 2 {
		t.Fatalf("config filter total = %d, want the two sends of eml_1", byConfig.Total)
	}

	search, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{Query: "认证", Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	if search.Total != 1 || search.Logs[0].Detail != "SMTP 认证失败" {
		t.Fatalf("search = %+v, want the row whose detail matches", search.Logs)
	}

	page1, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{Limit: 2, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	page2, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{Limit: 2, Offset: 2})
	if err != nil {
		t.Fatal(err)
	}
	if page1.Total != 4 || page2.Total != 4 || len(page1.Logs) != 2 || len(page2.Logs) != 2 {
		t.Fatalf("pages = %d/%d rows %d/%d, want the same total on every page", page1.Total, page2.Total, len(page1.Logs), len(page2.Logs))
	}
	if page1.Logs[0].ID == page2.Logs[0].ID {
		t.Fatalf("pages overlap: %s", page1.Logs[0].ID)
	}
}

func TestAlertNotificationSearchStaysOnNode(t *testing.T) {
	store, _ := openTestStore(t)
	recordTest(t, store, "local", types.AlertNotificationInput{Detail: "SMTP timeout"})
	recordTest(t, store, "agent_1", types.AlertNotificationInput{Recipients: "timeout@example.com"})
	list, err := store.ListAlertNotifications(context.Background(), "local", AlertNotificationFilter{Query: "timeout", Limit: 10})
	if err != nil || list.Total != 1 || len(list.Logs) != 1 || list.Logs[0].Detail != "SMTP timeout" {
		t.Fatalf("search result = %+v, err = %v", list, err)
	}
}

func TestAlertNotificationGetAndMissing(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	recordTest(t, store, "local", types.AlertNotificationInput{ConfigID: "eml_1", ConfigName: "运维告警", Recipients: "ops@example.com", Summary: "已发送", Success: true})

	list, err := store.ListAlertNotifications(ctx, "local", allWindow())
	if err != nil || len(list.Logs) != 1 {
		t.Fatalf("list = %+v err = %v", list.Logs, err)
	}
	id := list.Logs[0].ID
	record, err := store.GetAlertNotification(ctx, "local", id)
	if err != nil {
		t.Fatal(err)
	}
	if record.ID != id || record.ConfigName != "运维告警" || record.Status != types.AlertNotificationStatusSent {
		t.Fatalf("record = %+v", record)
	}
	if record.TriggeredAt.IsZero() || record.CreatedAt.IsZero() {
		t.Fatalf("record timestamps = %+v, want both filled", record)
	}
	if _, err := store.GetAlertNotification(ctx, "local", "mail_missing"); !errors.Is(err, ErrAlertNotificationNotFound) {
		t.Fatalf("missing record error = %v, want ErrAlertNotificationNotFound", err)
	}
	// Another node cannot read this record.
	if _, err := store.GetAlertNotification(ctx, "agent_1", id); !errors.Is(err, ErrAlertNotificationNotFound) {
		t.Fatalf("other node error = %v, want ErrAlertNotificationNotFound", err)
	}
}

func TestAlertNotificationRejectsMissingEventAndTruncatesLongFields(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	if err := store.RecordAlertNotification(ctx, "local", types.AlertNotificationInput{Detail: "no event"}); err == nil {
		t.Fatal("expected an error when the event is empty")
	}
	long := strings.Repeat("详情", 4000)
	recordTest(t, store, "local", types.AlertNotificationInput{Detail: long, EventLabel: strings.Repeat("事件", 100)})
	list, err := store.ListAlertNotifications(ctx, "local", allWindow())
	if err != nil || len(list.Logs) != 1 {
		t.Fatalf("list = %+v err = %v", list.Logs, err)
	}
	got := list.Logs[0]
	if len([]rune(got.Detail)) != MaxNotificationTextLength+1 || !strings.HasSuffix(got.Detail, "…") {
		t.Fatalf("detail length = %d, want it truncated to the column limit with an ellipsis", len([]rune(got.Detail)))
	}
	if len([]rune(got.EventLabel)) != MaxNotificationLabelLength+1 {
		t.Fatalf("event label length = %d", len([]rune(got.EventLabel)))
	}
	if got.Event != types.AlertEventTest {
		t.Fatalf("event = %q, want the event code kept whole", got.Event)
	}
}

// TestAlertNotificationBackfillsLegacyTestLogs 覆盖旧测试记录表的一次性迁移：
// 行搬进通知日志、成功说明变成摘要、失败原因保留在说明里，旧表删除。
func TestAlertNotificationBackfillsLegacyTestLogs(t *testing.T) {
	store, _ := openTestStore(t)
	db := store.db
	if err := db.Exec(`CREATE TABLE alert_email_test_log (
		id TEXT PRIMARY KEY, node_id TEXT, config_id TEXT, config_name TEXT,
		success INTEGER, message TEXT, created_at TEXT
	)`).Error; err != nil {
		t.Fatal(err)
	}
	insertLegacy := func(id, configID, configName string, success bool, message, createdAt string) error {
		return db.Exec(`INSERT INTO alert_email_test_log (id, node_id, config_id, config_name, success, message, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			id, "local", configID, configName, success, message, createdAt).Error
	}
	when := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339Nano)
	if err := insertLegacy("emltest_1", "eml_1", "运维告警", true, "测试邮件已发送至 ops@example.com", when); err != nil {
		t.Fatal(err)
	}
	if err := insertLegacy("emltest_2", "eml_1", "运维告警", false, "连接 smtp.example.com:465 超时", when); err != nil {
		t.Fatal(err)
	}

	migrated, err := backfillAlertNotificationLogs(db)
	if err != nil {
		t.Fatal(err)
	}
	if migrated != 2 {
		t.Fatalf("migrated = %d, want 2", migrated)
	}
	if db.Migrator().HasTable("alert_email_test_log") {
		t.Fatal("legacy table still present after backfill")
	}
	logs, err := store.ListAlertNotifications(context.Background(), "local", allWindow())
	if err != nil {
		t.Fatal(err)
	}
	if logs.Total != 2 {
		t.Fatalf("total = %d, want both migrated rows", logs.Total)
	}
	var successRow, failedRow *types.AlertNotification
	for i := range logs.Logs {
		if logs.Logs[i].ID == "emltest_1" {
			successRow = &logs.Logs[i]
		}
		if logs.Logs[i].ID == "emltest_2" {
			failedRow = &logs.Logs[i]
		}
	}
	if successRow == nil || failedRow == nil {
		t.Fatalf("migrated rows = %+v, want both original ids", logs.Logs)
	}
	if successRow.Status != types.AlertNotificationStatusSent || successRow.Summary == "" || successRow.Detail != "" {
		t.Fatalf("success row = %+v, want the message as a summary", successRow)
	}
	if failedRow.Status != types.AlertNotificationStatusFailed || failedRow.Detail != "连接 smtp.example.com:465 超时" {
		t.Fatalf("failed row = %+v, want the failure reason kept in detail", failedRow)
	}
	if successRow.Event != types.AlertEventTest || successRow.ConfigID != "eml_1" {
		t.Fatalf("migrated row = %+v, want the test event and its config", successRow)
	}
	// A second start does nothing: no legacy table, no error.
	if migrated, err := backfillAlertNotificationLogs(db); err != nil || migrated != 0 {
		t.Fatalf("second backfill = %d, %v, want 0, nil", migrated, err)
	}
}

func TestAlertNotificationRangeWindows(t *testing.T) {
	for _, value := range AlertNotificationRangeValues() {
		window, err := AlertNotificationWindow(value)
		if err != nil {
			t.Fatalf("range %q: %v", value, err)
		}
		if window <= 0 {
			t.Fatalf("range %q window = %v", value, window)
		}
	}
	if window, err := AlertNotificationWindow(""); err != nil || window != AlertNotificationDefaultRangeWindow() {
		t.Fatalf("empty range = %v, %v, want the default window", window, err)
	}
	if _, err := AlertNotificationWindow("90d"); err == nil {
		t.Fatal("expected an error for an unknown range")
	}
	if AlertNotificationRetention() != 30 {
		t.Fatalf("retention = %d days, want the documented 30", AlertNotificationRetention())
	}
}

// AlertNotificationDefaultRangeWindow exposes the default window for the test
// assertion without copying the literal.
func AlertNotificationDefaultRangeWindow() time.Duration {
	window, _ := AlertNotificationWindow(AlertNotificationDefaultRange)
	return window
}

// TestAlertNotificationLogsSurviveConfigDeletion 锁定日志作为发送审计的边界：删除
// 邮件配置只让它之后的发送不再产生记录，已有记录保留并继续带着发送当时的配置名。
func TestAlertNotificationLogsSurviveConfigDeletion(t *testing.T) {
	ctx := context.Background()
	store, _ := openTestStore(t)
	input := types.AlertEmailInput{Name: "ops-smtp", SMTPHost: "smtp.example.com", SMTPPort: 465, Security: "tls", From: "alerts@example.com", To: "ops@example.com"}
	created, err := store.CreateAlertEmail(ctx, "local", input, "secret-pass")
	if err != nil {
		t.Fatalf("create config: %v", err)
	}
	recordTest(t, store, "local", types.AlertNotificationInput{
		ConfigID: created.ID, ConfigName: created.Name, Recipients: input.To,
		Object: created.Name, Attempts: 1, Success: false, Detail: "连接超时",
	})

	if err := store.DeleteAlertEmail(ctx, "local", created.ID); err != nil {
		t.Fatalf("delete config: %v", err)
	}
	list, err := store.ListAlertNotifications(ctx, "local", allWindow())
	if err != nil {
		t.Fatal(err)
	}
	if list.Total != 1 || len(list.Logs) != 1 {
		t.Fatalf("total = %d logs = %+v, want the row kept after the config is gone", list.Total, list.Logs)
	}
	row := list.Logs[0]
	if row.ConfigID != created.ID || row.ConfigName != created.Name {
		t.Fatalf("row = %+v, want the config id and name as sent", row)
	}

	// 只读该配置的记录时，删除配置后按 id 查询仍能取到这条历史。
	byConfig, err := store.ListAlertNotifications(ctx, "local", AlertNotificationFilter{ConfigID: created.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if byConfig.Total != 1 {
		t.Fatalf("config filter total = %d, want the historical row still reachable", byConfig.Total)
	}
}
