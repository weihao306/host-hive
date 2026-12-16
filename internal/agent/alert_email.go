package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

// Leave time to report the result before the control center stops waiting.
const agentAlertEmailReportReserve = time.Second

// drainAgentAlertEmails keeps pulling and reporting until the center has no
// pending request. Driven by runAgentPullLoop in runtime.go (shared wake/drain
// loop, see newAgentWake); SMTP work stays out of the task loop.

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
	// 分页取值来自 storage（控制中心已归一化），这里只防御旧版控制中心或缺省字段。
	pageSize := query.PageSize
	if pageSize <= 0 || pageSize > storage.AlertNotificationMaxPageSize {
		pageSize = storage.AlertNotificationDefaultPageSize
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

// sendAgentAlertEmailTest 在该节点上完成一次测试发送：解析发送参数（已保存配置加
// 请求覆盖，或纯请求参数）、生成并提交测试邮件、写一条通知记录，全部复用 pkg/email
// 与本机路径同一份实现。返回成功说明、是否成功与失败原因。
func sendAgentAlertEmailTest(ctx context.Context, store *storage.Store, nodeID string, input types.AlertEmailTestInput) (string, bool, string) {
	var target email.Target
	savedName := ""
	if input.ConfigID == "" {
		resolved, err := email.TargetFromInput(input.AlertEmailInput)
		if err != nil {
			return "", false, err.Error()
		}
		target = resolved
	} else {
		saved, password, err := store.GetAlertEmail(ctx, nodeID, input.ConfigID)
		if err != nil {
			return "", false, err.Error()
		}
		savedName = saved.Name
		resolved, err := email.MergeTestOverrides(email.TargetFromSaved(saved, password), input)
		if err != nil {
			return "", false, err.Error()
		}
		target = resolved
	}
	// 该节点自己描述发信方：Agent 只有节点 ID，控制中心的本机路径另有主机名。
	configName := email.TestConfigName(input, savedName)
	summary, err := email.RunTest(ctx, email.Send, target, email.NodeDescription("", nodeID), configName)
	if entry, ok := email.TestNotificationEntry(input.ConfigID, configName, target, err); ok {
		_ = store.RecordAlertNotification(ctx, nodeID, entry)
	}
	if err != nil {
		return "", false, err.Error()
	}
	return summary, true, ""
}
