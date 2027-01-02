package ssh

import (
	"context"
	"strings"
	"time"

	"host-hive/pkg/types"
)

// parseJournalLine 把 journalctl -o short-iso 的一行归一化为 SSHLog；
// 非登录事件返回 ok=false。
func parseJournalLine(line string) (types.SSHLog, bool) {
	fields := strings.Fields(line)
	if len(fields) < 4 {
		return types.SSHLog{}, false
	}
	idx := strings.Index(line, "]: ")
	if idx < 0 {
		return types.SSHLog{}, false
	}
	msg := line[idx+3:]
	parts := strings.Fields(msg)
	if len(parts) == 0 {
		return types.SSHLog{}, false
	}
	switch parts[0] {
	case "Accepted":
		// Accepted <method> for <user> from <ip> port ...
		if len(parts) < 6 || parts[2] != "for" || parts[4] != "from" {
			return types.SSHLog{}, false
		}
		return types.SSHLog{
			Time:       fields[0],
			Result:     "success",
			User:       parts[3],
			Source:     parts[5],
			AuthMethod: normalizeAuthMethod(parts[1]),
			Reason:     "已登录",
		}, true
	case "Failed":
		if len(parts) < 6 || parts[2] != "for" || parts[4] != "from" {
			return types.SSHLog{}, false
		}
		reason := "认证失败"
		switch parts[1] {
		case "password":
			reason = "密码认证失败"
		case "publickey":
			reason = "公钥认证失败"
		case "none":
			reason = "认证方式未指定"
		}
		return types.SSHLog{
			Time:       fields[0],
			Result:     "failed",
			User:       parts[3],
			Source:     parts[5],
			AuthMethod: normalizeAuthMethod(parts[1]),
			Reason:     reason,
		}, true
	case "Invalid":
		// Invalid user <user> from <ip> ...
		if len(parts) < 5 || parts[3] != "from" {
			return types.SSHLog{}, false
		}
		return types.SSHLog{Time: fields[0], Result: "failed", User: parts[2], Source: parts[4], AuthMethod: "unknown", Reason: "无效用户"}, true
	case "Connection":
		// Connection closed/reset by <ip> port <port> [preauth]
		// 只统计认证前（preauth）的断开，认证后关闭不算登录失败。
		if len(parts) < 4 || parts[2] != "by" || strings.Trim(parts[len(parts)-1], "[]") != "preauth" {
			return types.SSHLog{}, false
		}
		reason := "连接被关闭（认证未完成）"
		if parts[1] == "reset" {
			reason = "连接被重置（认证未完成）"
		}
		return types.SSHLog{Time: fields[0], Result: "failed", User: "", Source: parts[3], AuthMethod: "unknown", Reason: reason}, true
	case "Did":
		// Did not receive identification string from <ip> port ...
		if len(parts) < 7 || parts[5] != "from" {
			return types.SSHLog{}, false
		}
		return types.SSHLog{Time: fields[0], Result: "failed", User: "", Source: parts[6], AuthMethod: "unknown", Reason: "未发送身份标识"}, true
	case "error:":
		return types.SSHLog{Time: fields[0], Result: "failed", User: "", Source: "", AuthMethod: "unknown", Reason: strings.TrimSpace(strings.TrimPrefix(msg, "error:"))}, true
	}
	return types.SSHLog{}, false
}

func normalizeAuthMethod(m string) string {
	switch m {
	case "publickey":
		return "publickey"
	case "password":
		return "password"
	case "keyboard-interactive", "keyboard-interactive/pam":
		return "keyboard-interactive"
	case "hostbased":
		return "hostbased"
	case "none":
		return "none"
	default:
		return m
	}
}

func (c *Client) readJournal(ctx context.Context, since string) ([]types.SSHLog, error) {
	unit, _, err := c.detectUnit(ctx)
	if err != nil {
		return nil, err
	}
	probeCtx, cancel := withTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := c.run(probeCtx, "journalctl", "-u", unit, "--since", since, "-o", "short-iso", "--no-pager")
	if err != nil {
		return nil, err
	}
	logs := []types.SSHLog{}
	for _, line := range strings.Split(out, "\n") {
		if log, ok := parseJournalLine(line); ok {
			logs = append(logs, log)
		}
	}
	// journal 按时间升序，页面按最近优先展示。
	for i, j := 0, len(logs)-1; i < j; i, j = i+1, j-1 {
		logs[i], logs[j] = logs[j], logs[i]
	}
	return logs, nil
}

func rangeSince(rangeStr string) string {
	switch rangeStr {
	case "7d":
		return "-7d"
	case "30d":
		return "-30d"
	default:
		return "-24h"
	}
}

// Logs 按时间窗口、结果、账号和来源筛选登录日志。
func (c *Client) Logs(ctx context.Context, rangeStr, result, user, source string, limit, offset int) ([]types.SSHLog, error) {
	logs, err := c.readJournal(ctx, rangeSince(rangeStr))
	if err != nil {
		return nil, err
	}
	filtered := make([]types.SSHLog, 0, len(logs))
	for _, log := range logs {
		if result != "" && result != "all" && log.Result != result {
			continue
		}
		if user != "" && log.User != user {
			continue
		}
		if source != "" && !strings.Contains(log.Source, source) {
			continue
		}
		filtered = append(filtered, log)
	}
	if offset > len(filtered) {
		offset = len(filtered)
	}
	if limit <= 0 {
		limit = 50
	}
	if offset+limit > len(filtered) {
		limit = len(filtered) - offset
	}
	return filtered[offset : offset+limit], nil
}

// LogSummary 汇总最近 24 小时的登录结果。
func (c *Client) LogSummary(ctx context.Context) (types.SSHLogSummary, error) {
	logs, err := c.readJournal(ctx, "-24h")
	if err != nil {
		return types.SSHLogSummary{Available: false}, nil
	}
	summary := types.SSHLogSummary{Available: true}
	for _, log := range logs {
		if log.Result == "success" {
			summary.Success++
		} else {
			summary.Failed++
		}
	}
	summary.Total = summary.Success + summary.Failed
	return summary, nil
}
