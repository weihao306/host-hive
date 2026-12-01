package agent

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/email"
	"host-hive/pkg/types"
)

func drainAgentAlertEmails(ctx context.Context, client *http.Client, base, credential, nodeID string, monitoring *AgentMonitoring) error {
	var response struct {
		Requests []types.AgentAlertEmailRequest `json:"requests"`
		Settings types.AlertEmailSettings `json:"settings"`
	}
	if err := getAgentJSON(ctx, client, base+"/api/agent/alert-emails", credential, &response); err != nil {
		return fmt.Errorf("fetch alert email requests: %w", err)
	}
	if len(response.Requests) == 0 {
		return nil
	}
	if monitoring == nil || monitoring.store == nil { return fmt.Errorf("alert email store unavailable") }
	store := monitoring.store
	results := make([]types.AgentAlertEmailResult, 0, len(response.Requests))
	for _, request := range response.Requests {
		results = append(results, executeAgentAlertEmail(ctx, store, nodeID, request))
	}
	if err := postAgentJSON(ctx, client, base+"/api/agent/alert-emails", credential, map[string]any{"results": results}, nil); err != nil {
		return fmt.Errorf("report alert email results: %w", err)
	}
	return nil
}

func executeAgentAlertEmail(ctx context.Context, store *storage.Store, nodeID string, request types.AgentAlertEmailRequest) types.AgentAlertEmailResult {
	result := types.AgentAlertEmailResult{ID: request.ID, Kind: request.Kind, OK: true}
	switch request.Kind {
	case types.AgentAlertEmailConfigs:
		configs, err := store.ListAlertEmails(ctx, nodeID)
		result.Configs, result.OK, result.Error = configs, err == nil, errorText(err)
	case types.AgentAlertEmailConfigCreate:
		if request.Input == nil { return failedAlertEmailResult(result, "missing config input") }
		config, err := createAgentAlertEmail(ctx, store, nodeID, *request.Input)
		result.Config, result.OK, result.Error = &config, err == nil, errorText(err)
	case types.AgentAlertEmailConfigUpdate:
		if request.Input == nil { return failedAlertEmailResult(result, "missing config input") }
		config, err := updateAgentAlertEmail(ctx, store, nodeID, request.ConfigID, *request.Input)
		result.Config, result.OK, result.Error = &config, err == nil, errorText(err)
	case types.AgentAlertEmailConfigDelete:
		err := store.DeleteAlertEmail(ctx, nodeID, request.ConfigID)
		result.OK, result.Error = err == nil, errorText(err)
	case types.AgentAlertEmailLogs:
		logs, err := store.ListAlertEmailTests(ctx, nodeID, request.ConfigID)
		result.Tests, result.OK, result.Error = logs, err == nil, errorText(err)
	case types.AgentAlertEmailTest:
		if request.Test == nil { return failedAlertEmailResult(result, "missing test input") }
		result.Message, result.OK, result.Error = sendAgentAlertEmailTest(ctx, store, nodeID, *request.Test)
	default:
		return failedAlertEmailResult(result, "unsupported alert email request")
	}
	return result
}

func errorText(err error) string {
	if err == nil { return "" }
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
		if err != nil { return "", false, err.Error() }
		configName = saved.Name
		target = email.Target{Host:saved.SMTPHost, Port:saved.SMTPPort, Security:saved.Security, Username:saved.Username, Password:password, From:saved.From, To:splitAlertRecipients(saved.To)}
		if input.SMTPHost != "" { target.Host = input.SMTPHost }
		if input.SMTPPort != 0 { target.Port = input.SMTPPort }
		if input.Security != "" { target.Security = input.Security }
		if input.Username != "" { target.Username = input.Username }
		if input.Password != "" { target.Password = input.Password }
		if input.From != "" { target.From = input.From }
		if input.To != "" { target.To = splitAlertRecipients(input.To) }
	} else {
		var err error
		security := input.Security
		if security == "" { security = email.SecurityTLS }
		port := input.SMTPPort
		if port == 0 { port = email.DefaultPort(security) }
		target = email.Target{Host: strings.TrimSpace(input.SMTPHost), Port: port, Security: security, Username: strings.TrimSpace(input.Username), Password: input.Password, From: strings.TrimSpace(input.From), To: splitAlertRecipients(input.To)}
		if err = target.Validate(); err != nil {
			return "", false, err.Error()
		}
		configName = input.Name
	}
	if err := target.Validate(); err != nil { return "", false, err.Error() }
	subject := email.TestSubject(configName)
	body := email.TestBody(nodeID, configName, target, time.Now())
	err := email.Send(ctx, target, subject, body)
	if input.ConfigID != "" {
		message := email.Summary(target)
		if err != nil { message = err.Error() }
		_ = store.RecordAlertEmailTest(ctx, nodeID, input.ConfigID, configName, err == nil, message)
	}
	if err != nil { return "", false, err.Error() }
	return email.Summary(target), true, ""
}

func splitAlertRecipients(raw string) []string {
	parts := strings.Split(raw, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts { if part = strings.TrimSpace(part); part != "" { result = append(result, part) } }
	return result
}
