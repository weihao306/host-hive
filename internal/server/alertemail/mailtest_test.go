// 本文件覆盖本机节点测试发送的入口：参数或配置有问题时的状态码、发送失败也留下
// 通知记录、临时配置不留下记录、成功响应里的结果说明来自 pkg/email。解析与发送的
// 规则本身在 pkg/email/alerttest_test.go 覆盖，这里不重复。
package alertemail

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

// sendCapture 记录注入的 SMTP 替身收到的参数与它返回的结果。
type sendCapture struct {
	target  email.Target
	subject string
	body    string
	calls   int
	err     error
}

// savedTestConfig 是测试里「已保存」的邮件配置；密码只在存储返回值里出现，
// 请求不带密码时测试发送必须沿用它。
func savedTestConfig() types.AlertEmail {
	return types.AlertEmail{ID: "eml_1", Name: "运维告警", SMTPHost: "smtp.example.com", SMTPPort: 465, Security: email.SecurityTLS, Username: "alert@example.com", From: "alert@example.com", To: "ops@example.com, oncall@example.com"}
}

// newTestSendTest 组装只测本机测试发送的处理器：SMTP 提交用替身，不触达真实网络。
func newTestSendTest(t *testing.T, sendErr error) (*gin.Engine, *stubStore, *sendCapture) {
	t.Helper()
	handler, router, _ := newChannelTest(t, 2*time.Second)
	store := handler.store.(*stubStore)
	store.emailConfig, store.emailPass = savedTestConfig(), "saved-pass"
	capture := &sendCapture{err: sendErr}
	handler.sendTest = func(_ context.Context, target email.Target, subject, body string) error {
		capture.calls++
		capture.target, capture.subject, capture.body = target, subject, body
		return capture.err
	}
	return router, store, capture
}

func postTest(t *testing.T, router *gin.Engine, body string) *httptest.ResponseRecorder {
	t.Helper()
	return consoleRequest(router, http.MethodPost, "/api/nodes/local/alert-emails/test", body)
}

func TestLocalTestSendUsesSavedConfigAndRecordsSuccess(t *testing.T) {
	router, store, capture := newTestSendTest(t, nil)
	recorder := postTest(t, router, `{"config_id":"eml_1"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("test send = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	var status types.AlertEmailTestStatus
	if err := json.Unmarshal(recorder.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode status: %v", err)
	}
	wantTarget := email.Target{Host: "smtp.example.com", Port: 465, Security: email.SecurityTLS, Username: "alert@example.com", Password: "saved-pass", From: "alert@example.com", To: []string{"ops@example.com", "oncall@example.com"}}
	if capture.calls != 1 {
		t.Fatalf("smtp calls = %d, want one", capture.calls)
	}
	if status.Status != "ok" || status.Message != email.Summary(wantTarget) {
		t.Fatalf("status = %+v, want the shared success summary", status)
	}
	if capture.target.Password != "saved-pass" || capture.subject != email.TestSubject("运维告警") {
		t.Fatalf("submitted with %+v and subject %q", capture.target, capture.subject)
	}
	if len(store.recorded) != 1 {
		t.Fatalf("recorded rows = %d, want one", len(store.recorded))
	}
	entry := store.recorded[0]
	if entry.nodeID != "local" || entry.entry.ConfigID != "eml_1" || entry.entry.ConfigName != "运维告警" || !entry.entry.Success || entry.entry.Summary != email.Summary(wantTarget) {
		t.Fatalf("recorded entry = %+v, want a successful test row for the local node", entry)
	}
}

func TestLocalTestSendRecordsFailure(t *testing.T) {
	failure := errors.New("smtp 认证失败")
	router, store, _ := newTestSendTest(t, failure)
	recorder := postTest(t, router, `{"config_id":"eml_1"}`)
	if recorder.Code != http.StatusBadGateway {
		t.Fatalf("test send = %d %s, want 502", recorder.Code, recorder.Body.String())
	}
	if len(store.recorded) != 1 {
		t.Fatalf("recorded rows = %d, want the failed attempt recorded", len(store.recorded))
	}
	entry := store.recorded[0].entry
	if entry.Success || entry.Detail != failure.Error() || entry.Summary != "" || entry.Event != types.AlertEventTest || entry.Attempts != 1 {
		t.Fatalf("recorded entry = %+v, want the failure reason", entry)
	}
}

func TestLocalTestSendWithTemporaryConfigDoesNotRecord(t *testing.T) {
	router, store, capture := newTestSendTest(t, nil)
	recorder := postTest(t, router, `{"name":" 临时测试 ","smtp_host":"smtp.example.com","smtp_port":2525,"security":"none","from":"alert@example.com","to":"ops@example.com, oncall@example.com"}`)
	if recorder.Code != http.StatusOK {
		t.Fatalf("test send = %d %s, want 200", recorder.Code, recorder.Body.String())
	}
	if capture.calls != 1 || capture.subject != email.TestSubject("临时测试") {
		t.Fatalf("calls = %d subject = %q, want the trimmed name from the request", capture.calls, capture.subject)
	}
	if capture.target.Password != "" || capture.target.Port != 2525 {
		t.Fatalf("submitted with %+v, want the request parameters", capture.target)
	}
	if len(store.recorded) != 0 {
		t.Fatalf("recorded rows = %d, want none for an unsaved config", len(store.recorded))
	}
}

func TestLocalTestSendRejectsBadRequestsBeforeSending(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"malformed json", `{"config_id":`, http.StatusBadRequest},
		{"unknown saved config", `{"config_id":"missing"}`, http.StatusNotFound},
		{"invalid temporary parameters", `{"smtp_host":"smtp.example.com","from":"alert@example.com"}`, http.StatusBadRequest},
		{"invalid override on a saved config", `{"config_id":"eml_1","to":"not-an-address"}`, http.StatusBadRequest},
	}
	for _, tc := range cases {
		router, store, capture := newTestSendTest(t, nil)
		recorder := postTest(t, router, tc.body)
		if recorder.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", tc.name, recorder.Code, recorder.Body.String(), tc.want)
		}
		if capture.calls != 0 || len(store.recorded) != 0 {
			t.Errorf("%s: smtp calls = %d, recorded rows = %d, want nothing sent or recorded", tc.name, capture.calls, len(store.recorded))
		}
	}
}

// TestLocalTestSendReportsStorageFailure 覆盖读取已保存配置失败：不是输入问题，
// 返回 500 且不提交邮件。
func TestLocalTestSendReportsStorageFailure(t *testing.T) {
	router, store, capture := newTestSendTest(t, nil)
	store.emailErr = errors.New("database is locked")
	recorder := postTest(t, router, `{"config_id":"eml_1"}`)
	if recorder.Code != http.StatusInternalServerError {
		t.Fatalf("test send = %d %s, want 500", recorder.Code, recorder.Body.String())
	}
	if capture.calls != 0 || len(store.recorded) != 0 {
		t.Fatalf("smtp calls = %d, recorded rows = %d, want none", capture.calls, len(store.recorded))
	}
}
