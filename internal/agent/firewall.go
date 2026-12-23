// 本文件是 Agent 节点的防火墙 pull channel：控制中心对 Agent 节点的防火墙状态
// 读取与规则变更都通过 GET/PUT /api/agent/firewall 下发到目标节点，在本机
// firewalld 上执行后回报结果。防火墙请求有副作用（修改规则），控制中心的登记
// 表启用 claimed 语义：被领取后不再重复下发；执行失败时回报错误说明与建议
// 状态码，由控制中心原样写回浏览器，绝不伪造成功。执行与回报逐条进行：每条
// 请求以 before-GET 时间加 remaining_millis 计算截止，执行 context 比回报
// context 再留出回报预留时间，过期后不再开始新的写入（与告警邮件通道同形）。
package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	systemfirewall "host-hive/internal/system/firewall"
	"host-hive/pkg/types"
)

// agentFirewallReportReserve 为回报预留时间：执行截止比回报截止早这一段时间，
// 保证执行用满时间后仍有时间把结果回报给控制中心，而不是让控制台等到超时。
const agentFirewallReportReserve = time.Second

// agentFirewallAPI 是 Agent 使用的 firewalld 接口；测试用 stub 替换。ctx 携带
// 请求剩余时间预算，执行层据此避免过期后开始新的写入。
type agentFirewallAPI interface {
	Status(ctx context.Context, zone string) (types.FirewallStatus, error)
	Apply(ctx context.Context, change types.FirewallChange) (types.FirewallStatus, error)
}

// agentFirewall 是本节点真实的 firewalld 客户端；其内部锁串行化读改写，
// 并发的防火墙请求不会交错执行。
var agentFirewall agentFirewallAPI = systemfirewall.NewClient()

// drainAgentFirewall 拉取控制中心下发的防火墙请求，在本机 firewalld 上执行并
// 逐条回报，直到控制中心没有待执行请求。由 runtime.go 的 runAgentPullLoop
// 驱动（共享唤醒/排空循环），每轮任务长轮询返回后也会触发一次，页面不必等待
// 心跳周期。firewalld 不可用等执行失败只返回错误由调用方记录；旧版控制中心
// 没有注册本通道（GET 返回 404）时静默跳过，等下一轮唤醒再试。
func drainAgentFirewall(ctx context.Context, client *http.Client, base, credential string) error {
	endpoint := base + "/api/agent/firewall"
	for ctx.Err() == nil {
		var response struct {
			Requests []types.AgentFirewallRequest `json:"requests"`
		}
		// 记录 GET 之前的时间：控制中心回报的剩余时间以它发出响应的时刻为
		// 基准，从 GET 之前起算可以计入传输耗时，且不依赖两台主机的时钟同步。
		fetchStarted := time.Now()
		if err := getAgentJSON(ctx, client, endpoint, credential, &response); err != nil {
			var status *statusError
			if errors.As(err, &status) && status.StatusCode == http.StatusNotFound {
				return nil
			}
			return fmt.Errorf("fetch firewall requests: %w", err)
		}
		if len(response.Requests) == 0 {
			return nil
		}
		var reportErr error
		for _, request := range response.Requests {
			if err := handleAgentFirewall(ctx, client, endpoint, credential, fetchStarted, request); err != nil {
				reportErr = errors.Join(reportErr, err)
			}
		}
		if reportErr != nil {
			return fmt.Errorf("report firewall results: %w", reportErr)
		}
	}
	return ctx.Err()
}

// handleAgentFirewall 执行一条请求并立即回报它的结果。remaining_millis 有效时，
// 执行与回报的截止都由 before-GET 时间推算；已经过期的请求不执行也不回报
// （控制中心会自行超时），与告警邮件通道一致。
func handleAgentFirewall(ctx context.Context, client *http.Client, endpoint, credential string, fetchStarted time.Time, request types.AgentFirewallRequest) error {
	if request.RemainingMillis <= 0 {
		return nil
	}
	deadline := fetchStarted.Add(time.Duration(request.RemainingMillis) * time.Millisecond)
	if time.Until(deadline) <= 0 {
		return nil
	}
	var cancelReport, cancelExecute context.CancelFunc
	reportCtx, cancelReport := context.WithDeadline(ctx, deadline)
	defer cancelReport()
	executeCtx, cancelExecute := context.WithDeadline(ctx, deadline.Add(-agentFirewallReportReserve))
	defer cancelExecute()
	result := executeAgentFirewall(executeCtx, request)
	return postAgentJSON(reportCtx, client, endpoint, credential, map[string]any{"results": []types.AgentFirewallResult{result}}, nil)
}

// executeAgentFirewall 在本节点执行一条防火墙请求：Change 为空时读取状态，非空
// 时执行 add/remove。成功或失败都返回可回报的结果；失败时携带错误说明与建议
// 状态码，控制中心原样写回浏览器。ctx 过期时不开始新的执行。
func executeAgentFirewall(ctx context.Context, request types.AgentFirewallRequest) types.AgentFirewallResult {
	result := types.AgentFirewallResult{ID: request.ID, OK: true}
	if ctx.Err() != nil || request.RemainingMillis <= 0 {
		return failedFirewallResult(result, "防火墙请求的剩余时间不足，未执行")
	}
	if request.Change == nil {
		status, err := agentFirewall.Status(ctx, request.Zone)
		return fillFirewallResult(result, status, err)
	}
	status, err := agentFirewall.Apply(ctx, *request.Change)
	return fillFirewallResult(result, status, err)
}

// fillFirewallResult 把执行结果填入回报：成功时 ok=true 携带重新读取的最新
// 状态，失败时 ok=false 携带错误说明；*Error 的建议状态码原样回报，其余错误
// 按 502 回报。
func fillFirewallResult(result types.AgentFirewallResult, status types.FirewallStatus, err error) types.AgentFirewallResult {
	result.Status = status
	if err == nil {
		result.OK = true
		return result
	}
	result.OK, result.Error = false, err.Error()
	var apiErr *systemfirewall.Error
	if errors.As(err, &apiErr) && apiErr.Code >= 400 && apiErr.Code <= 599 {
		result.Code = apiErr.Code
	} else {
		result.Code = http.StatusBadGateway
	}
	return result
}

func failedFirewallResult(result types.AgentFirewallResult, message string) types.AgentFirewallResult {
	result.OK, result.Error = false, message
	return result
}
