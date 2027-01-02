package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	systemssh "host-hive/internal/system/ssh"
	"host-hive/pkg/types"
)

// agentSSHReportReserve 为回报预留时间：执行截止比回报截止早这一段时间。
const agentSSHReportReserve = time.Second

// drainAgentSSH 拉取控制中心下发的 SSH 请求，在本机执行后逐条回报，直到控制
// 中心没有待执行请求。由 runtime.go 的 runAgentPullLoop/runAgentTaskLoop 驱动
// （共享唤醒/排空循环），旧版控制中心没有注册本通道（GET 返回 404）时静默跳过。
func drainAgentSSH(ctx context.Context, client *http.Client, base, credential string) error {
	endpoint := base + "/api/agent/ssh"
	api := systemssh.NewClient()
	for ctx.Err() == nil {
		var response struct {
			Requests []types.AgentSSHRequest `json:"requests"`
		}
		fetchStarted := time.Now()
		if err := getAgentJSON(ctx, client, endpoint, credential, &response); err != nil {
			var status *statusError
			if errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
				return nil
			}
			return fmt.Errorf("fetch ssh requests: %w", err)
		}
		if len(response.Requests) == 0 {
			return nil
		}
		var reportErr error
		for _, request := range response.Requests {
			if err := handleAgentSSH(ctx, client, endpoint, credential, fetchStarted, request, api); err != nil {
				reportErr = errors.Join(reportErr, err)
			}
		}
		if reportErr != nil {
			return fmt.Errorf("report ssh results: %w", reportErr)
		}
	}
	return ctx.Err()
}

// handleAgentSSH 执行一条请求并立即回报它的结果。remaining_millis 有效时，
// 执行与回报的截止都由 before-GET 时间推算；已经过期的请求不执行也不回报。
func handleAgentSSH(ctx context.Context, client *http.Client, endpoint, credential string, fetchStarted time.Time, request types.AgentSSHRequest, api *systemssh.Client) error {
	if request.RemainingMillis <= 0 {
		return nil
	}
	deadline := fetchStarted.Add(time.Duration(request.RemainingMillis) * time.Millisecond)
	if time.Until(deadline) <= 0 {
		return nil
	}
	reportCtx, cancelReport := context.WithDeadline(ctx, deadline)
	defer cancelReport()
	executeCtx, cancelExecute := context.WithDeadline(ctx, deadline.Add(-agentSSHReportReserve))
	defer cancelExecute()
	result, err := executeAgentSSH(executeCtx, api, request)
	if err != nil {
		result = types.AgentSSHResult{OK: false, Code: sshStatusCode(err), Error: err.Error()}
	}
	if result.ID == "" {
		result.ID = request.ID
	}
	return postAgentJSON(reportCtx, client, endpoint, credential, map[string]any{"results": []types.AgentSSHResult{result}}, nil)
}

func executeAgentSSH(ctx context.Context, api *systemssh.Client, request types.AgentSSHRequest) (types.AgentSSHResult, error) {
	switch request.Kind {
	case "status":
		status, err := api.Status(ctx)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		return types.AgentSSHResult{OK: true, Status: &status}, nil
	case "settings":
		settings, err := api.Settings(ctx)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		return types.AgentSSHResult{OK: true, Settings: &settings}, nil
	case "log_summary":
		summary, err := api.LogSummary(ctx)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		return types.AgentSSHResult{OK: true, Summary: &summary}, nil
	case "logs":
		logs, err := api.Logs(ctx, request.Range, request.Result, request.User, request.Source, request.Limit, request.Offset)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		if logs == nil {
			logs = []types.SSHLog{}
		}
		return types.AgentSSHResult{OK: true, Logs: logs}, nil
	case "accounts":
		accounts, err := api.Accounts(ctx)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		if accounts == nil {
			accounts = []types.SSHAccount{}
		}
		return types.AgentSSHResult{OK: true, Accounts: accounts}, nil
	case "account_keys":
		keys, _, err := api.AccountKeys(ctx, request.User)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		if keys == nil {
			keys = []types.SSHKey{}
		}
		return types.AgentSSHResult{OK: true, Keys: keys}, nil
	case "import_key":
		key, err := api.ImportKey(ctx, request.User, request.Key)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		return types.AgentSSHResult{OK: true, Keys: []types.SSHKey{key}}, nil
	case "remove_key":
		if err := api.RemoveKey(ctx, request.User, request.Index); err != nil {
			return types.AgentSSHResult{}, err
		}
		return types.AgentSSHResult{OK: true}, nil
	case "start":
		status, err := api.Start(ctx)
		if err != nil {
			return types.AgentSSHResult{}, err
		}
		return types.AgentSSHResult{OK: true, Status: &status}, nil
	default:
		return types.AgentSSHResult{}, fmt.Errorf("未知 SSH 请求类型：%s", request.Kind)
	}
}

func sshStatusCode(err error) int {
	var se *systemssh.SSHError
	if errors.As(err, &se) {
		return se.Code
	}
	return http.StatusBadGateway
}
