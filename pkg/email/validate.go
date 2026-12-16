// 本文件是告警邮件测试发送的共享部分：发送参数校验（控制台与 Agent 在
// 各自的入口调用同一实现）、测试邮件的主题与正文、以及可直接展示的成功
// 结果说明，保证两个执行位置产出完全一致的邮件和文案。测试发送的完整流程
// （解析发送参数、提交、生成通知日志条目）在 alerttest.go。
package email

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// 校验上限：单个地址、收件人数量与整个列表的字符长度。
const (
	maxAddressLength = 255
	maxRecipients    = 100
	maxRecipientList = 1024
)

// addressPattern 是常见邮箱地址的宽松校验：本地段允许的字符、带点的域名，
// 不做 DNS 级别的验证。
var addressPattern = regexp.MustCompile(`^[A-Za-z0-9.!#$%&'*+/=?^_\x60{|}~-]+@[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)+$`)

// hostPattern 允许主机名或 IP 字面量，不允许空白与端口号。
var hostPattern = regexp.MustCompile(`^[A-Za-z0-9._:\[\]\-]+$`)

// DefaultPort 返回加密方式的默认端口：隐式 TLS 465、STARTTLS 587、明文 25。
func DefaultPort(security string) int {
	switch security {
	case SecurityNone:
		return 25
	case SecurityStartTLS:
		return 587
	default:
		return 465
	}
}

// SecurityLabel 返回加密方式的中文说明，用于响应与测试记录文案。
func SecurityLabel(security string) string {
	switch security {
	case SecurityStartTLS:
		return "STARTTLS"
	case SecurityNone:
		return "无加密"
	default:
		return "TLS"
	}
}

// Validate 检查提交参数，错误信息面向控制台直接展示。Security 为空按 tls。
func (t Target) Validate() error {
	if t.Host == "" {
		return fmt.Errorf("SMTP 服务器地址不能为空")
	}
	if len(t.Host) > maxAddressLength || !hostPattern.MatchString(t.Host) {
		return fmt.Errorf("SMTP 服务器地址不合法")
	}
	if t.Port < 1 || t.Port > 65535 {
		return fmt.Errorf("SMTP 端口需要在 1 到 65535 之间")
	}
	switch t.Security {
	case "", SecurityTLS, SecurityStartTLS, SecurityNone:
	default:
		return ErrUnsupportedSecurity
	}
	if len(t.Username) > maxAddressLength {
		return fmt.Errorf("账号长度超出限制")
	}
	if t.From == "" || len(t.From) > maxAddressLength || !addressPattern.MatchString(t.From) {
		return fmt.Errorf("发信地址不是合法的邮箱地址")
	}
	if len(t.To) == 0 {
		return fmt.Errorf("收信地址不能为空")
	}
	if len(t.To) > maxRecipients {
		return fmt.Errorf("收信地址最多 %d 个", maxRecipients)
	}
	total := 0
	for _, to := range t.To {
		if len(to) > maxAddressLength || !addressPattern.MatchString(to) {
			return fmt.Errorf("收信地址 %s 不是合法的邮箱地址", to)
		}
		total += len(to)
	}
	if total+len(t.To)-1 > maxRecipientList {
		return fmt.Errorf("收信地址列表长度超出限制")
	}
	return nil
}

// TestSubject 生成测试邮件主题；configName 是配置名称。
func TestSubject(configName string) string {
	return fmt.Sprintf("Host Hive 测试邮件 - %s", configName)
}

// TestBody 生成测试邮件正文。nodeDescription 描述发出邮件的节点，由调用方按
// NodeDescription 生成（控制中心有主机名，Agent 只有节点 ID）；sentAt 为发送时间，
// 按 UTC 展示。
func TestBody(nodeDescription, configName string, t Target, sentAt time.Time) string {
	var b strings.Builder
	b.WriteString("这是一封来自 Host Hive 的告警邮件测试。\n")
	b.WriteString("告警邮件由产生事件的节点直接发出，收到本邮件表示该节点的告警邮件通道可以工作。\n\n")
	fmt.Fprintf(&b, "节点：%s\n", nodeDescription)
	fmt.Fprintf(&b, "邮件配置：%s\n", configName)
	fmt.Fprintf(&b, "发信地址：%s\n", t.From)
	fmt.Fprintf(&b, "收信地址：%s\n", strings.Join(t.To, ", "))
	fmt.Fprintf(&b, "SMTP 服务器：%s:%d（%s）\n", t.Host, t.Port, SecurityLabel(t.Security))
	if t.Username != "" {
		fmt.Fprintf(&b, "认证账号：%s\n", t.Username)
	}
	fmt.Fprintf(&b, "发送时间：%s\n", sentAt.UTC().Format(time.RFC3339))
	return b.String()
}

// Summary 返回一次提交的可展示成功说明，响应与测试记录共用同一文案。
func Summary(t Target) string {
	return fmt.Sprintf("测试邮件已发送至 %s（%s:%d，%s）", strings.Join(t.To, ", "), t.Host, t.Port, SecurityLabel(t.Security))
}
