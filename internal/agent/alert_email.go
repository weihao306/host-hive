package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

// Leave time to report the result before the control center stops waiting.
const agentAlertEmailReportReserve = time.Second

// 通知日志查询的分页边界；控制中心已经归一化，这里只防御旧版控制中心或
// 缺省字段，取值与 storage 的默认值一致。
const (
	agentNotificationDefaultPageSize = 25
	agentNotificationMaxPageSize     = 100
)

// Wake on task-poll returns, but keep SMTP work out of the task loop.
func runAgentAlertEmailLoop(ctx context.Context, client *http.Client, base, credential, nodeID string, store *storage.Store, wake <-chan struct{}, logger *slog.Logger) {
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case <-wake:
			if err := drainAgentAlertEmails(ctx, client, base, credential, nodeID, store); err != nil && ctx.Err() == nil {
				logger.Warn("alert email request drain failed", "error", err)
			}
		}
	}
}

func drainAgentAlertEmails(ctx context.Context, client *http.Client, base, credential, nodeID string, store *storage.Store) error {
	endpoint := base + "/api/agent/alert-emails"
	for ctx.Err() == nil {
		var response struct {
			Requests []types.AgentAlertEmailRequest `json:"requests"`
		}
		fetchStarted := time.Now()
		if err := getAgentJSON(ctx, client, endpoint, credential, &response); err != nil {
			return fmt.Errorf("fetch alert email requests: %w", err)
		}
		if len(response.Requests) == 0 {
			return nil
		}
		var reportErr error
		for _, request := range response.Requests {
			if err := handleAgentAlertEmail(ctx, client, endpoint, credential, nodeID, store, fetchStarted, request); err != nil {
				reportErr = errors.Join(reportErr, err)
			}
		}
		if reportErr != nil {
			return fmt.Errorf("report alert email results: %w", reportErr)
		}
	}
	return ctx.Err()
}

func handleAgentAlertEmail(ctx context.Context, client *http.Client, endpoint, credential, nodeID string, store *storage.Store, fetchStarted time.Time, request types.AgentAlertEmailRequest) error {
	executeCtx, reportCtx := ctx, ctx
	if request.RemainingMillis != nil {
		// Measuring from before the GET accounts for time spent in transit without
		// comparing wall clocks on different hosts.
		deadline := fetchStarted.Add(time.Duration(*request.RemainingMillis) * time.Millisecond)
		if time.Until(deadline) <= 0 {
			return nil
		}
		var cancelReport, cancelExecute context.CancelFunc
		reportCtx, cancelReport = context.WithDeadline(ctx, deadline)
		defer cancelReport()
		executeCtx, cancelExecute = context.WithDeadline(ctx, deadline.Add(-agentAlertEmailReportReserve))
		defer cancelExecute()
	}
	result := executeAgentAlertEmail(executeCtx, store, nodeID, request)
	return postAgentJSON(reportCtx, client, endpoint, credential, map[string]any{"results": []types.AgentAlertEmailResult{result}}, nil)
}

func executeAgentAlertEmail(ctx context.Context, store *storage.Store, nodeID string, request types.AgentAlertEmailRequest) types.AgentAlertEmailResult {
	result := types.AgentAlertEmailResult{ID: request.ID, Kind: request.Kind, OK: true}
	if store == nil {
		return failedAlertEmailResult(result, "Agent 本地数据库不可用，请检查数据库路径和 Agent 日志")
	}
	if ctx.Err() != nil {
		return failedAlertEmailResult(result, "告警邮件请求的剩余时间不足，未执行")
	}
	switch request.Kind {
	case types.AgentAlertEmailConfigs:
		configs, err := store.ListAlertEmails(ctx, nodeID)
		result.Configs, result.OK, result.Error = configs, err == nil, errorText(err)
	case types.AgentAlertEmailConfigCreate:
		if request.Input == nil {
			return failedAlertEmailResult(result, "missing config input")
		}
		config, err := createAgentAlertEmail(ctx, store, nodeID, *request.Input)
		result.Config, result.OK, result.Error = &config, err == nil, errorText(err)
	case types.AgentAlertEmailConfigUpdate:
		if request.Input == nil {
			return failedAlertEmailResult(result, "missing config input")
		}
		config, err := updateAgentAlertEmail(ctx, store, nodeID, request.ConfigID, *request.Input)
		result.Config, result.OK, result.Error = &config, err == nil, errorText(err)
	case types.AgentAlertEmailConfigDelete:
		err := store.DeleteAlertEmail(ctx, nodeID, request.ConfigID)
		result.OK, result.Error = err == nil, errorText(err)
	case types.AgentAlertEmailNotifications:
		filter, err := agentNotificationFilter(request.List)
		if err != nil {
			return failedAlertEmailResult(result, err.Error())
		}
		list, err := store.ListAlertNotifications(ctx, nodeID, filter)
		result.Notifications, result.OK, result.Error = &list, err == nil, errorText(err)
	case types.AgentAlertEmailLogs:
		logs, err := store.ListAlertEmailTests(ctx, nodeID, request.ConfigID)
		result.Tests, result.OK, result.Error = logs, err == nil, errorText(err)
	case types.AgentAlertEmailNotification:
		record, err := store.GetAlertNotification(ctx, nodeID, request.NotificationID)
		if errors.Is(err, storage.ErrAlertNotificationNotFound) {
			// 记录不存在时回报 ok=true 且不带详情，控制中心据此返回 404。
			return result
		}
		result.Notification, result.OK, result.Error = &record, err == nil, errorText(err)
	case types.AgentAlertEmailTest:
		if request.Test == nil {
			return failedAlertEmailResult(result, "missing test input")
		}
		result.Message, result.OK, result.Error = sendAgentAlertEmailTest(ctx, store, nodeID, *request.Test)
	default:
		return failedAlertEmailResult(result, "unsupported alert email request")
	}
	return result
}

// agentNotificationFilter 把控制中心下发的归一化查询换算成本节点数据库的筛选
// 条件：窗口取值与分页默认值与控制中心共用 storage 的同一份定义，起点用
// 节点本地时钟计算。
func agentNotificationFilter(query *types.AlertNotificationQuery) (storage.AlertNotificationFilter, error) {
	var empty storage.AlertNotificationFilter
	if query == nil {
		query = &types.AlertNotificationQuery{}
	}
	window, err := storage.AlertNotificationWindow(query.Range)
	if err != nil {
		return empty, err
	}
	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize <= 0 || pageSize > agentNotificationMaxPageSize {
		pageSize = agentNotificationDefaultPageSize
	}
	return storage.AlertNotificationFilter{
		Since:    time.Now().UTC().Add(-window),
		Event:    query.Event,
		Status:   query.Status,
		Query:    query.Search,
		ConfigID: query.ConfigID,
		Offset:   (page - 1) * pageSize,
		Limit:    pageSize,
	}, nil
}

func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func failedAlertEmailResult(result types.AgentAlertEmailResult, message string) types.AgentAlertEmailResult {
	result.OK, result.Error = false, message
	return result
}

func createAgentAlertEmail(ctx context.Context, store *storage.Store, nodeID string, input types.AlertEmailInput) (types.AlertEmail, error) {
	return store.CreateAlertEmail(ctx, nodeID, input, input.Password)
}

func updateAgentAlertEmail(ctx context.Context, store *storage.Store, nodeID, id string, input types.AlertEmailInput) (types.AlertEmail, error) {
	return store.UpdateAlertEmail(ctx, nodeID, id, input, input.Password)
}

func sendAgentAlertEmailTest(ctx context.Context, store *storage.Store, nodeID string, input types.AlertEmailTestInput) (string, bool, string) {
	var target email.Target
	var configName string
	if input.ConfigID != "" {
		saved, password, err := store.GetAlertEmail(ctx, nodeID, input.ConfigID)
		if err != nil {
			return "", false, err.Error()
		}
		configName = saved.Name
		target = email.Target{Host: saved.SMTPHost, Port: saved.SMTPPort, Security: saved.Security, Username: saved.Username, Password: password, From: saved.From, To: splitAlertRecipients(saved.To)}
		if input.SMTPHost != "" {
			target.Host = input.SMTPHost
		}
		if input.SMTPPort != 0 {
			target.Port = input.SMTPPort
		}
		if input.Security != "" {
			target.Security = input.Security
		}
		if input.Username != "" {
			target.Username = input.Username
		}
		if input.Password != "" {
			target.Password = input.Password
		}
		if input.From != "" {
			target.From = input.From
		}
		if input.To != "" {
			target.To = splitAlertRecipients(input.To)
		}
	} else {
		var err error
		security := input.Security
		if security == "" {
			security = email.SecurityTLS
		}
		port := input.SMTPPort
		if port == 0 {
			port = email.DefaultPort(security)
		}
		target = email.Target{Host: strings.TrimSpace(input.SMTPHost), Port: port, Security: security, Username: strings.TrimSpace(input.Username), Password: input.Password, From: strings.TrimSpace(input.From), To: splitAlertRecipients(input.To)}
		if err = target.Validate(); err != nil {
			return "", false, err.Error()
		}
		configName = input.Name
	}
	if err := target.Validate(); err != nil {
		return "", false, err.Error()
	}
	subject := email.TestSubject(configName)
	body := email.TestBody(nodeID, configName, target, time.Now())
	err := email.Send(ctx, target, subject, body)
	recordAgentAlertTest(ctx, store, nodeID, input.ConfigID, configName, target, err)
	if err != nil {
		return "", false, err.Error()
	}
	return email.Summary(target), true, ""
}

// recordAgentAlertTest 记录已保存配置的测试发送结果；写入失败不影响测试回报。
func recordAgentAlertTest(ctx context.Context, store *storage.Store, nodeID, configID, configName string, target email.Target, sendErr error) {
	if configID == "" {
		return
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
		entry.Summary = email.Summary(target)
	}
	_ = store.RecordAlertNotification(ctx, nodeID, entry)
}

func splitAlertRecipients(raw string) []string {
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			result = append(result, part)
		}
	}
	return result
}
