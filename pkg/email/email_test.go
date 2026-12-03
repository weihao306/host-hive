package email

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

func TestSendStartTLSUsesPostHandshakeAuth(t *testing.T) {
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer fixture.Close()
	roots := x509.NewCertPool()
	roots.AddCert(fixture.Certificate())
	target, done := smtpFixture(t, func(conn net.Conn) error {
		client := textproto.NewConn(conn)
		if err := client.PrintfLine("220 ready"); err != nil {
			return err
		}
		if err := smtpExchange(client, "EHLO ", "250-test\r\n250 STARTTLS"); err != nil {
			return err
		}
		if err := smtpExchange(client, "STARTTLS", "220 go ahead"); err != nil {
			return err
		}
		client = textproto.NewConn(tls.Server(conn, fixture.TLS))
		for _, step := range [][2]string{
			{"EHLO ", "250-test\r\n250 AUTH LOGIN"},
			{"AUTH LOGIN", "334 username"},
			{"dXNlcg==", "334 password"},
			{"cGFzcw==", "235 authenticated"},
			{"MAIL FROM:<sender@example.com>", "250 ok"},
			{"RCPT TO:<recipient@example.com>", "250 ok"},
			{"DATA", "354 send mail"},
		} {
			if err := smtpExchange(client, step[0], step[1]); err != nil {
				return err
			}
		}
		body, err := client.ReadDotBytes()
		if err != nil || !strings.Contains(string(body), "test body") {
			return fmt.Errorf("unexpected DATA body %q: %v", body, err)
		}
		if err := client.PrintfLine("250 accepted"); err != nil {
			return err
		}
		line, err := client.ReadLine()
		if err != nil || line != "QUIT" {
			return fmt.Errorf("expected QUIT, got %q: %v", line, err)
		}
		return nil
	})
	target.Security, target.Username, target.Password = SecurityStartTLS, "user", "pass"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := send(ctx, target, "test", "test body", &tls.Config{ServerName: target.Host, RootCAs: roots, MinVersion: tls.VersionTLS12}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// TestSendWithoutCallerDeadlineStillTimesOut 验证调用方没有截止时间时，拨号与 SMTP
// 会话仍然受 SendTimeout 约束；默认值与 README 描述的 15 秒保持一致。
func TestSendWithoutCallerDeadlineStillTimesOut(t *testing.T) {
	if SendTimeout != 15*time.Second {
		t.Fatalf("SendTimeout = %v, want 15s", SendTimeout)
	}
	if testing.Short() {
		t.Skip("等待默认发送截止需要 15 秒")
	}
	target, done := smtpFixtureHold(t, SendTimeout+10*time.Second, func(conn net.Conn) error {
		_, err := conn.Read(make([]byte, 1))
		return err
	})
	result := make(chan error, 1)
	go func() { result <- Send(context.Background(), target, "test", "test body") }()
	select {
	case err := <-result:
		if !errors.Is(err, ErrTimeout) {
			t.Fatalf("send without a caller deadline = %v, want SMTP timeout", err)
		}
	case <-time.After(SendTimeout + 5*time.Second):
		t.Fatalf("send did not stop within %v", SendTimeout+5*time.Second)
	}
	<-done
}

func TestSendHonorsDeadlineWhileWaitingForGreeting(t *testing.T) {
	target, done := smtpFixture(t, func(conn net.Conn) error {
		// Wait for the client to close without sending the greeting.
		_, err := conn.Read(make([]byte, 1))
		return err
	})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if err := Send(ctx, target, "test", "test body"); !errors.Is(err, ErrTimeout) {
		t.Fatalf("Send = %v, want SMTP timeout", err)
	}
	<-done
}

func smtpFixture(t *testing.T, serve func(net.Conn) error) (Target, <-chan error) {
	t.Helper()
	return smtpFixtureHold(t, 5*time.Second, serve)
}

// smtpFixtureHold 起一台只接受单个连接的本地 SMTP 服务器，hold 是服务器保持连接的时间。
func smtpFixtureHold(t *testing.T, hold time.Duration, serve func(net.Conn) error) (Target, <-chan error) {
	t.Helper()
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	done := make(chan error, 1)
	go func() {
		conn, err := l.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(hold))
		done <- serve(conn)
	}()
	return Target{Host: "127.0.0.1", Port: l.Addr().(*net.TCPAddr).Port, Security: SecurityNone, From: "sender@example.com", To: []string{"recipient@example.com"}}, done
}

func smtpExchange(client *textproto.Conn, prefix, response string) error {
	line, err := client.ReadLine()
	if err != nil || !strings.HasPrefix(line, prefix) {
		return fmt.Errorf("expected %q, got %q: %v", prefix, line, err)
	}
	return client.PrintfLine("%s", response)
}
