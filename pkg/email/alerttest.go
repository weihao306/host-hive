// 本文件是告警邮件测试发送的共享实现：发送参数的解析（已保存配置加请求覆盖，或
// 纯请求参数）、测试邮件的生成与提交、以及通知日志条目。控制中心与 Agent 只保留
// 各自的入口（HTTP 响应或 pull channel 回报）与写入位置，不再各写一份解析、发送与
// 记录逻辑；两条执行路径的归一化规则、默认值与文案因此必然一致。
package email

import (
	"context"
	"fmt"
	"strings"
	"time"

	"host-hive/pkg/types"
)

// UnsavedConfigName 是尚未保存的配置（测试请求没有 config_id，也没有填写名称）在
// 邮件主题、正文与通知记录里使用的占位名称。
const UnsavedConfigName = "未保存配置"

// SendFunc 抽象一次带主题与正文的 SMTP 提交，便于调用方测试注入替身；默认实现是 Send。
type SendFunc func(ctx context.Context, t Target, subject, body string) error

// SplitRecipients 拆分逗号分隔的收件人列表，去除空白与空项。
func SplitRecipients(raw string) []string {
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}

// TargetFromInput 归一化并校验一份完整的发送参数：加密方式为空按 tls，端口为空取该
// 加密方式的默认端口，各处去除空白，收件人拆分。Name 不属于发送参数。
func TargetFromInput(in types.AlertEmailInput) (Target, error) {
	security := strings.ToLower(strings.TrimSpace(in.Security))
	if security == "" {
		security = SecurityTLS
	}
	port := in.SMTPPort
	if port == 0 {
		port = DefaultPort(security)
	}
	target := Target{
		Host:     strings.TrimSpace(in.SMTPHost),
		Port:     port,
		Security: security,
		Username: strings.TrimSpace(in.Username),
		Password: in.Password,
		From:     strings.TrimSpace(in.From),
		To:       SplitRecipients(in.To),
	}
	if err := target.Validate(); err != nil {
		return Target{}, err
	}
	return target, nil
}

// TargetFromSaved 返回已保存配置对应的发送参数，password 是该节点数据库解密后的明文
// 密码。库里的值在写入前都经过 TargetFromInput，这里不再校验。
func TargetFromSaved(saved types.AlertEmail, password string) Target {
	return Target{
		Host:     saved.SMTPHost,
		Port:     saved.SMTPPort,
		Security: saved.Security,
		Username: saved.Username,
		Password: password,
		From:     saved.From,
		To:       SplitRecipients(saved.To),
	}
}

// MergeTestOverrides 以已保存的发送参数为底，用测试请求中出现且非空的字段覆盖同名
// 值（Password 为空表示保留已保存的密码），再按 TargetFromInput 的同一规则归一化并
// 校验。saved 一般来自 TargetFromSaved。
func MergeTestOverrides(saved Target, in types.AlertEmailTestInput) (Target, error) {
	input := types.AlertEmailInput{
		SMTPHost: saved.Host,
		SMTPPort: saved.Port,
		Security: saved.Security,
		Username: saved.Username,
		Password: saved.Password,
		From:     saved.From,
		To:       strings.Join(saved.To, ", "),
	}
	if host := strings.TrimSpace(in.SMTPHost); host != "" {
		input.SMTPHost = host
	}
	if in.SMTPPort != 0 {
		input.SMTPPort = in.SMTPPort
	}
	if security := strings.ToLower(strings.TrimSpace(in.Security)); security != "" {
		input.Security = security
	}
	if username := strings.TrimSpace(in.Username); username != "" {
		input.Username = username
	}
	if from := strings.TrimSpace(in.From); from != "" {
		input.From = from
	}
	if to := strings.TrimSpace(in.To); to != "" {
		input.To = to
	}
	if password := in.Password; password != "" {
		input.Password = password
	}
	return TargetFromInput(input)
}

// TestConfigName 返回测试邮件主题、正文与通知记录使用的配置名称：请求中的名称优先
// （尚未保存的配置只有请求里的名称），否则用已保存配置的名称；两者都为空时用
// UnsavedConfigName。
func TestConfigName(in types.AlertEmailTestInput, savedName string) string {
	if name := strings.TrimSpace(in.Name); name != "" {
		return name
	}
	if name := strings.TrimSpace(savedName); name != "" {
		return name
	}
	return UnsavedConfigName
}

// NodeDescription 返回测试正文里描述发信节点的文本：有主机名时为「主机名（节点 ID）」，
// 否则只给节点 ID。
func NodeDescription(hostname, nodeID string) string {
	hostname = strings.TrimSpace(hostname)
	nodeID = strings.TrimSpace(nodeID)
	switch {
	case hostname != "" && nodeID != "":
		return fmt.Sprintf("%s（%s）", hostname, nodeID)
	case hostname != "":
		return hostname
	default:
		return nodeID
	}
}

// RunTest 生成测试邮件并用 send 提交（send 为空时用 Send），成功时返回可直接展示的
// 成功说明。target 应来自 TargetFromInput 或 MergeTestOverrides；这里仍校验一次，
// 保证调用方漏掉校验时也不会提交不完整的参数。
func RunTest(ctx context.Context, send SendFunc, target Target, nodeDescription, configName string) (string, error) {
	if send == nil {
		send = Send
	}
	if err := target.Validate(); err != nil {
		return "", err
	}
	if err := send(ctx, target, TestSubject(configName), TestBody(nodeDescription, configName, target, time.Now())); err != nil {
		return "", err
	}
	return Summary(target), nil
}

// TestNotificationEntry 生成一次测试发送的通知日志输入：事件固定为 test，尝试次数
// 固定为 1，失败时原因写在 Detail、成功时成功说明写在 Summary。configID 为空表示
// 未保存配置的临时测试，不写记录，返回 false。
func TestNotificationEntry(configID, configName string, target Target, sendErr error) (types.AlertNotificationInput, bool) {
	if configID == "" {
		return types.AlertNotificationInput{}, false
	}
	entry := types.AlertNotificationInput{
		Event:      types.AlertEventTest,
		EventLabel: types.AlertEventTestLabel,
		ConfigID:   configID,
		ConfigName: configName,
		Recipients: strings.Join(target.To, ", "),
		Object:     configName,
		Attempts:   1,
		Success:    sendErr == nil,
	}
	if sendErr != nil {
		entry.Detail = sendErr.Error()
	} else {
		entry.Summary = Summary(target)
	}
	return entry, true
}
