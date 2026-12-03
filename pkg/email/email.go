// Package email 提供告警邮件使用的最小 SMTP 提交客户端：直接连接目标服务器
// 完成 MAIL FROM / RCPT TO / DATA 流程，不依赖本机 MTA。支持三种连接方式：
// 隐式 TLS（默认端口 465）、STARTTLS 升级和明文直连，与告警邮件配置的加密
// 方式一一对应。
package email

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"strings"
	"time"
)

// 告警邮件配置的三种 SMTP 加密方式。
const (
	SecurityTLS      = "tls"
	SecurityStartTLS = "starttls"
	SecurityNone     = "none"
)

// SendTimeout 限制一次提交的全部网络往返（连接、TLS 握手、SMTP 会话与
// 各 15 秒内的读取等待由整体截止控制）。控制端的 Agent 等待上限必须大于它。
const SendTimeout = 15 * time.Second

// Target 是一封邮件的提交参数；Security 为空按 tls。
type Target struct {
	Host     string
	Port     int
	Security string
	Username string
	Password string
	From     string
	To       []string
}

// ErrTimeout 表示 SMTP 服务器在截止时间内没有完成响应。
var ErrTimeout = errors.New("smtp server did not respond in time")

// ErrUnsupportedSecurity 表示加密方式不在支持的三种之内。
var ErrUnsupportedSecurity = errors.New("unsupported smtp security")

// Send 把 subject/body 作为 UTF-8 纯文本邮件提交给目标服务器。拨号和 SMTP
// 会话共用 SendTimeout 与调用方截止时间中较早的一个。
func Send(ctx context.Context, t Target, subject, body string) error {
	return send(ctx, t, subject, body, &tls.Config{ServerName: t.Host, MinVersion: tls.VersionTLS12})
}

func send(ctx context.Context, t Target, subject, body string, config *tls.Config) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, SendTimeout)
	defer cancel()
	security := t.Security
	if security == "" {
		security = SecurityTLS
	}
	if t.Port <= 0 || t.Port > 65535 {
		return fmt.Errorf("SMTP 端口 %d 无效", t.Port)
	}
	addr := net.JoinHostPort(t.Host, fmt.Sprint(t.Port))
	deadline, _ := ctx.Deadline()
	dialer := &net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("连接 %s 失败：%s", addr, dialError(err))
	}
	defer conn.Close()
	if err := conn.SetDeadline(deadline); err != nil {
		return ioError(err)
	}
	// DialContext 只在拨号期间监听取消，连接建立后由这里中断阻塞的读写。
	socket := conn
	stop := context.AfterFunc(ctx, func() { _ = socket.SetDeadline(time.Now()) })
	defer stop()

	if security == SecurityTLS {
		conn, err = startTLS(conn, config)
		if err != nil {
			return err
		}
	} else if security != SecurityStartTLS && security != SecurityNone {
		return ErrUnsupportedSecurity
	}

	client := textproto.NewConn(conn)
	if _, _, err := client.ReadResponse(220); err != nil {
		return protocolError("SMTP 服务器问候失败", err)
	}
	ehlo, err := hello(client, t.Host)
	if err != nil {
		return err
	}
	if security == SecurityStartTLS {
		if !strings.Contains(strings.ToUpper(ehlo), "STARTTLS") {
			return errors.New("SMTP 服务器不支持 STARTTLS")
		}
		if err := smtpCommand(client, 220, "STARTTLS"); err != nil {
			return protocolError("STARTTLS 握手失败", err)
		}
		conn, err = startTLS(conn, config)
		if err != nil {
			return err
		}
		client = textproto.NewConn(conn)
		ehlo, err = hello(client, t.Host)
		if err != nil {
			return err
		}
	}
	if t.Username != "" {
		if !strings.Contains(strings.ToUpper(ehlo), "AUTH") {
			return errors.New("SMTP 服务器不支持认证")
		}
		if err := authLogin(client, t.Username, t.Password); err != nil {
			return err
		}
	}
	if err := smtpCommand(client, 250, "MAIL FROM:<%s>", t.From); err != nil {
		return protocolError("发信地址被拒绝", err)
	}
	for _, to := range t.To {
		if err := smtpCommand(client, 250, "RCPT TO:<%s>", to); err != nil {
			return protocolError(fmt.Sprintf("收信地址 %s 被拒绝", to), err)
		}
	}
	if err := smtpCommand(client, 354, "DATA"); err != nil {
		return protocolError("SMTP 服务器不接受邮件数据", err)
	}
	w := client.DotWriter()
	for _, line := range messageLines(t, subject, body) {
		if _, err := fmt.Fprintln(w, line); err != nil {
			return ioError(err)
		}
	}
	if err := w.Close(); err != nil {
		return ioError(err)
	}
	if _, _, err := client.ReadResponse(250); err != nil {
		return protocolError("SMTP 服务器拒绝了这封邮件", err)
	}
	_, _ = client.Cmd("QUIT")
	return nil
}

// startTLS 在既有连接上完成 TLS 客户端握手。
func startTLS(conn net.Conn, config *tls.Config) (net.Conn, error) {
	tlsConn := tls.Client(conn, config)
	if err := tlsConn.Handshake(); err != nil {
		return nil, fmt.Errorf("TLS 握手失败：%s", ioError(err))
	}
	return tlsConn, nil
}

// hello 发送 EHLO 并返回服务器能力列表（用于 STARTTLS 与 AUTH 判断）。
func hello(client *textproto.Conn, host string) (string, error) {
	hostname, err := os.Hostname()
	if err != nil || strings.TrimSpace(hostname) == "" {
		hostname = "localhost"
	}
	_, err = client.Cmd("EHLO %s", hostname)
	if err != nil {
		return "", protocolError("SMTP 服务器握手失败", err)
	}
	_, message, err := client.ReadResponse(250)
	if err != nil {
		// 老式服务器不认识 EHLO 时退回 HELO。
		if _, err = client.Cmd("HELO %s", hostname); err == nil {
			_, message, err = client.ReadResponse(250)
		}
		if err != nil {
			return "", protocolError("SMTP 服务器握手失败", err)
		}
	}
	return message, nil
}

// authLogin 执行 AUTH LOGIN 的两步 base64 挑战。
func authLogin(client *textproto.Conn, username, password string) error {
	if err := smtpCommand(client, 334, "AUTH LOGIN"); err != nil {
		return protocolError("SMTP 认证开始失败", err)
	}
	if err := smtpCommand(client, 334, "%s", base64.StdEncoding.EncodeToString([]byte(username))); err != nil {
		return protocolError("SMTP 用户名被拒绝", err)
	}
	if err := smtpCommand(client, 235, "%s", base64.StdEncoding.EncodeToString([]byte(password))); err != nil {
		return protocolError("SMTP 密码被拒绝", err)
	}
	return nil
}

// messageLines 生成头部与正文的行列表：头部值按需 RFC 2047 编码，正文按
// dot-stuffing 转义，不含结尾的 “.” 终止行。
func messageLines(t Target, subject, body string) []string {
	recipients := make([]string, 0, len(t.To))
	for _, rcpt := range t.To {
		recipients = append(recipients, headerEncode(rcpt))
	}
	lines := []string{
		"From: " + headerEncode(t.From),
		"To: " + strings.Join(recipients, ", "),
		"Subject: " + headerEncode(subject),
		"Date: " + time.Now().UTC().Format("Mon, 02 Jan 2006 15:04:05 -0000"),
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=utf-8",
		"Content-Transfer-Encoding: 8bit",
		"",
	}
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		lines = append(lines, line)
	}
	return lines
}

// dotStuff 在正文行首的 “.” 前追加一个 “.”，避免被误认为数据结束。
func dotStuff(line string) string {
	if strings.HasPrefix(line, ".") {
		return "." + line
	}
	return line
}

// headerEncode 对含非 ASCII 或控制字符的头部值做 RFC 2047 Q 编码，按 52 字
// 符分片，片段之间以空格连接。
func headerEncode(value string) string {
	if isASCIIPrintable(value) {
		return value
	}
	var out []string
	for _, word := range splitRunes(value, 52) {
		out = append(out, "=?UTF-8?Q?"+qEncode(word)+"?=")
	}
	return strings.Join(out, " ")
}

func isASCIIPrintable(value string) bool {
	for _, r := range value {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}
	return true
}

func splitRunes(value string, size int) []string {
	var parts []string
	current := make([]rune, 0, size)
	count := 0
	for _, r := range value {
		current = append(current, r)
		count++
		if count == size {
			parts = append(parts, string(current))
			current = current[:0]
			count = 0
		}
	}
	if len(current) > 0 {
		parts = append(parts, string(current))
	}
	return parts
}

func qEncode(word string) string {
	var b strings.Builder
	for _, r := range []rune(word) {
		if r == ' ' {
			b.WriteByte('_')
			continue
		}
		if r < 0x80 {
			if r == '=' || r == '?' || r == '_' || r < 0x21 || r == 0x7f {
				fmt.Fprintf(&b, "=%02X", byte(r))
				continue
			}
			b.WriteByte(byte(r))
			continue
		}
		for _, byteValue := range []byte(string(r)) {
			fmt.Fprintf(&b, "=%02X", byteValue)
		}
	}
	return b.String()
}

func smtpCommand(client *textproto.Conn, code int, format string, args ...any) error {
	if _, err := client.Cmd(format, args...); err != nil {
		return err
	}
	_, _, err := client.ReadResponse(code)
	return err
}

// protocolError 把 SMTP 响应错误整理成展示文本。
func protocolError(prefix string, err error) error {
	var proto *textproto.ProtocolError
	if errors.As(err, &proto) {
		return fmt.Errorf("%s：%s", prefix, strings.TrimSpace(string(*proto)))
	}
	return ioError(err)
}

// ioError 把网络/截止错误整理成展示文本，超时统一为 ErrTimeout 说明。
func ioError(err error) error {
	if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w（%s）", ErrTimeout, SendTimeout)
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return fmt.Errorf("%w（%s）", ErrTimeout, SendTimeout)
	}
	return fmt.Errorf("%v", err)
}

func dialError(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return ErrTimeout.Error()
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return ErrTimeout.Error()
	}
	return fmt.Sprintf("%v", err)
}
