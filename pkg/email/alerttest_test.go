// 本文件覆盖告警邮件测试发送的共享实现（pkg/email/alerttest.go）：控制中心与
// Agent 都调用同一份解析、发送与记录逻辑，所以这里一处测清两条执行路径的行为。
package email

import (
	"context"
	"errors"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

func savedConfig() types.AlertEmail {
	return types.AlertEmail{ID: "cfg-1", Name: "运维组", SMTPHost: "smtp.example.com", SMTPPort: 465, Security: SecurityTLS, Username: "alert@example.com", From: "alert@example.com", To: "ops@example.com, oncall@example.com"}
}

func TestTargetFromInputAppliesDefaultsAndSplitsRecipients(t *testing.T) {
	cases := []struct {
		name     string
		input    types.AlertEmailInput
		wantPort int
		wantSec  string
		wantTo   []string
	}{
		{"empty security uses tls", types.AlertEmailInput{SMTPHost: "smtp.example.com", From: "a@example.com", To: "b@example.com"}, 465, SecurityTLS, []string{"b@example.com"}},
		{"starttls default port", types.AlertEmailInput{SMTPHost: "smtp.example.com", Security: " STARTTLS ", From: "a@example.com", To: "b@example.com"}, 587, SecurityStartTLS, []string{"b@example.com"}},
		{"no encryption default port", types.AlertEmailInput{SMTPHost: "smtp.example.com", Security: "None", From: "a@example.com", To: "b@example.com"}, 25, SecurityNone, []string{"b@example.com"}},
		{"explicit port wins", types.AlertEmailInput{SMTPHost: "smtp.example.com", SMTPPort: 2525, Security: "none", From: "a@example.com", To: "b@example.com"}, 2525, SecurityNone, []string{"b@example.com"}},
		{"recipients trimmed and empty entries dropped", types.AlertEmailInput{SMTPHost: " smtp.example.com ", Username: " alert@example.com ", From: " a@example.com ", To: " b@example.com ,, c@example.com ,"}, 465, SecurityTLS, []string{"b@example.com", "c@example.com"}},
	}
	for _, tc := range cases {
		target, err := TargetFromInput(tc.input)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if target.Port != tc.wantPort || target.Security != tc.wantSec {
			t.Errorf("%s: got port %d security %q, want %d %q", tc.name, target.Port, target.Security, tc.wantPort, tc.wantSec)
		}
		if target.Host != strings.TrimSpace(tc.input.SMTPHost) {
			t.Errorf("%s: host %q not trimmed", tc.name, target.Host)
		}
		if strings.Join(target.To, ",") != strings.Join(tc.wantTo, ",") {
			t.Errorf("%s: recipients %v, want %v", tc.name, target.To, tc.wantTo)
		}
	}
}

func TestTargetFromInputRejectsInvalidInput(t *testing.T) {
	if _, err := TargetFromInput(types.AlertEmailInput{SMTPHost: "smtp.example.com", From: "a@example.com"}); err == nil {
		t.Fatal("expected error for empty recipients")
	}
	if _, err := TargetFromInput(types.AlertEmailInput{SMTPHost: "smtp.example.com", Security: "quic", From: "a@example.com", To: "b@example.com"}); !errors.Is(err, ErrUnsupportedSecurity) {
		t.Fatalf("expected unsupported security error, got %v", err)
	}
}

func TestMergeTestOverridesKeepsSavedValues(t *testing.T) {
	saved := TargetFromSaved(savedConfig(), "saved-password")
	if saved.Password != "saved-password" || len(saved.To) != 2 {
		t.Fatalf("saved target not built from the stored config: %+v", saved)
	}
	target, err := MergeTestOverrides(saved, types.AlertEmailTestInput{})
	if err != nil {
		t.Fatal(err)
	}
	if target.Host != saved.Host || target.Port != saved.Port || target.Security != saved.Security || target.Username != saved.Username || target.Password != saved.Password {
		t.Errorf("empty overrides changed the saved parameters: %+v", target)
	}
}

func TestMergeTestOverridesNormalizesAppliedValues(t *testing.T) {
	saved := TargetFromSaved(savedConfig(), "saved-password")
	target, err := MergeTestOverrides(saved, types.AlertEmailTestInput{AlertEmailInput: types.AlertEmailInput{
		SMTPHost: " backup.example.com ",
		SMTPPort: 2525,
		Security: " StartTLS ",
		Username: " backup@example.com ",
		From:     " bounce@example.com ",
		To:       " duty@example.com , other@example.com ",
	}})
	if err != nil {
		t.Fatal(err)
	}
	if target.Host != "backup.example.com" || target.Port != 2525 || target.Security != SecurityStartTLS || target.Username != "backup@example.com" || target.From != "bounce@example.com" {
		t.Errorf("overrides not applied or not normalized: %+v", target)
	}
	if strings.Join(target.To, ",") != "duty@example.com,other@example.com" {
		t.Errorf("recipients override not split: %v", target.To)
	}
	if target.Password != "saved-password" {
		t.Errorf("empty password must keep the saved password, got %q", target.Password)
	}
	target, err = MergeTestOverrides(saved, types.AlertEmailTestInput{AlertEmailInput: types.AlertEmailInput{Password: "temp"}})
	if err != nil || target.Password != "temp" {
		t.Fatalf("password override: %+v, %v", target, err)
	}
}

func TestMergeTestOverridesRejectsInvalidOverride(t *testing.T) {
	saved := TargetFromSaved(savedConfig(), "saved-password")
	if _, err := MergeTestOverrides(saved, types.AlertEmailTestInput{AlertEmailInput: types.AlertEmailInput{To: "not-an-address"}}); err == nil {
		t.Fatal("expected error for an invalid recipient override")
	}
	if _, err := MergeTestOverrides(saved, types.AlertEmailTestInput{AlertEmailInput: types.AlertEmailInput{SMTPPort: 70000}}); err == nil {
		t.Fatal("expected error for a port override outside the valid range")
	}
}

func TestTestConfigNamePrefersRequestName(t *testing.T) {
	if got := TestConfigName(types.AlertEmailTestInput{AlertEmailInput: types.AlertEmailInput{Name: " 临时测试 "}}, "运维组"); got != "临时测试" {
		t.Errorf("got %q, want the trimmed request name", got)
	}
	if got := TestConfigName(types.AlertEmailTestInput{}, "运维组"); got != "运维组" {
		t.Errorf("got %q, want the saved config name", got)
	}
	if got := TestConfigName(types.AlertEmailTestInput{}, " "); got != UnsavedConfigName {
		t.Errorf("got %q, want %q", got, UnsavedConfigName)
	}
}

func TestNodeDescription(t *testing.T) {
	if got := NodeDescription("web-01", "local"); got != "web-01（local）" {
		t.Errorf("got %q", got)
	}
	if got := NodeDescription("", "agent_local"); got != "agent_local" {
		t.Errorf("got %q, want the node ID alone", got)
	}
}

func TestRunTestSubmitsTestMailAndReportsSummary(t *testing.T) {
	target, err := TargetFromInput(types.AlertEmailInput{SMTPHost: "smtp.example.com", Security: "none", From: "alert@example.com", To: "ops@example.com, oncall@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	var gotSubject, gotBody string
	var gotTarget Target
	summary, err := RunTest(context.Background(), func(_ context.Context, tgt Target, subject, body string) error {
		gotTarget, gotSubject, gotBody = tgt, subject, body
		return nil
	}, target, "web-01（local）", "运维组")
	if err != nil {
		t.Fatal(err)
	}
	if summary != Summary(target) {
		t.Errorf("summary %q, want %q", summary, Summary(target))
	}
	if gotSubject != TestSubject("运维组") {
		t.Errorf("subject %q", gotSubject)
	}
	for _, want := range []string{"web-01（local）", "运维组", "alert@example.com", "ops@example.com, oncall@example.com", "smtp.example.com:25"} {
		if !strings.Contains(gotBody, want) {
			t.Errorf("body missing %q:\n%s", want, gotBody)
		}
	}
	if gotTarget.Password != target.Password || gotTarget.Host != target.Host {
		t.Errorf("mail submitted with different parameters: %+v", gotTarget)
	}
}

func TestRunTestReportsFailureAndRejectsInvalidTarget(t *testing.T) {
	target, err := TargetFromInput(types.AlertEmailInput{SMTPHost: "smtp.example.com", Security: "none", From: "alert@example.com", To: "ops@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	sent := errors.New("smtp server closed the connection")
	summary, err := RunTest(context.Background(), func(context.Context, Target, string, string) error { return sent }, target, "local", "运维组")
	if err != sent || summary != "" {
		t.Fatalf("got %q, %v; want the send error", summary, err)
	}
	called := false
	invalid := Target{Host: "smtp.example.com", Port: 25, Security: SecurityNone, From: "alert@example.com"}
	summary, err = RunTest(context.Background(), func(context.Context, Target, string, string) error {
		called = true
		return nil
	}, invalid, "local", "运维组")
	if err == nil || called || summary != "" {
		t.Fatalf("invalid target must not be submitted: called=%v err=%v", called, err)
	}
}

func TestTestNotificationEntry(t *testing.T) {
	target, err := TargetFromInput(types.AlertEmailInput{SMTPHost: "smtp.example.com", Security: "none", From: "alert@example.com", To: "ops@example.com, oncall@example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := TestNotificationEntry("", "运维组", target, nil); ok {
		t.Error("a test without a saved config must not write a notification row")
	}
	failed, ok := TestNotificationEntry("cfg-1", "运维组", target, errors.New("auth failed"))
	if !ok {
		t.Fatal("expected a notification entry for a saved config")
	}
	if failed.Event != types.AlertEventTest || failed.EventLabel != types.AlertEventTestLabel || failed.ConfigID != "cfg-1" || failed.ConfigName != "运维组" || failed.Object != "运维组" || failed.Attempts != 1 {
		t.Errorf("entry fields: %+v", failed)
	}
	if failed.Success || failed.Detail != "auth failed" || failed.Summary != "" {
		t.Errorf("failed entry: %+v", failed)
	}
	if failed.Recipients != "ops@example.com, oncall@example.com" {
		t.Errorf("recipients %q", failed.Recipients)
	}
	sent, _ := TestNotificationEntry("cfg-1", "运维组", target, nil)
	if !sent.Success || sent.Detail != "" || sent.Summary != Summary(target) {
		t.Errorf("sent entry: %+v", sent)
	}
}
