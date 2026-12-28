// state.go 实现 firewalld 的启动与停止：复用 Client 的互斥锁、单命令超时和请求期限，
// 只执行 systemctl start/stop，不修改开机自启，也不在失败后自动反向操作。
package firewall

import (
	"context"
	"errors"
	"net/http"
	"os/exec"

	"host-hive/pkg/types"
)

// runSystemctlCmd 以参数数组执行 systemctl，不经过 shell。
func runSystemctlCmd(ctx context.Context, args ...string) (string, error) {
	return runSystemCommand(ctx, "systemctl", args...)
}

func stateNotStartedError() *Error {
	return &Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行任何防火墙启停操作"}
}

// SetRunning 将 firewalld 切换到 running 或 stopped。目标状态已经一致时不执行命令；
// 否则先重查 ctx，再执行固定的 systemctl --no-ask-password <start|stop> firewalld.service。
// 命令成功后必须重新读取状态：失败、超时或最终状态不符都不能假报成功，失败可能状态
// 不确定时明确要求刷新，启动后规则回读失败也不自动执行停止。
func (c *Client) SetRunning(ctx context.Context, running bool) (types.FirewallStatus, error) {
	return c.setRunning(ctx, running, false)
}

// SetRunningConfirm 是启停的仅确认模式：目标状态一致时直接返回；否则执行与
// SetRunning 相同的前置检查、固定 systemctl 命令与失败语义，但命令完成后只实时
// 核验目标状态，不读取区域与规则。返回的 FirewallStatus 只带 State（Zones/Rules
// 为空），调用方在确认后另行加载规则。核验被中断返回 504（结果待核对），最终状态
// 不符返回 502 并要求刷新，都不自动重发命令。
func (c *Client) SetRunningConfirm(ctx context.Context, running bool) (types.FirewallStatus, error) {
	return c.setRunning(ctx, running, true)
}

func (c *Client) setRunning(ctx context.Context, running, confirmOnly bool) (types.FirewallStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return types.FirewallStatus{}, stateNotStartedError()
	}
	state := c.detectState(ctx)
	if err := ctx.Err(); err != nil {
		return types.FirewallStatus{}, &Error{Code: http.StatusGatewayTimeout, Message: "读取防火墙状态被中断，未执行启停操作，请重试"}
	}
	if state == types.FirewallStateNotInstalled {
		return types.FirewallStatus{State: state, Zones: []string{}, Rules: []types.FirewallRule{}},
			&Error{Code: http.StatusServiceUnavailable, Message: "节点上的 firewalld 未安装，无法执行启停操作"}
	}
	if state == types.FirewallStateUnavailable {
		return types.FirewallStatus{State: state, Zones: []string{}, Rules: []types.FirewallRule{}},
			&Error{Code: http.StatusServiceUnavailable, Message: "节点上的 firewalld 不可用，无法确认并启停"}
	}

	targetState := types.FirewallStateStopped
	action := "stop"
	if running {
		targetState = types.FirewallStateRunning
		action = "start"
	}
	if (state == types.FirewallStateRunning) == running {
		if confirmOnly || state == types.FirewallStateStopped {
			return types.FirewallStatus{State: state, Zones: []string{}, Rules: []types.FirewallRule{}}, nil
		}
		status, err := c.status(ctx, "")
		return status, err
	}

	// 状态读取之后、执行前再次检查期限，避免已过期的请求启动新命令。
	if err := ctx.Err(); err != nil {
		return types.FirewallStatus{}, stateNotStartedError()
	}
	args := []string{"--no-ask-password", action, "firewalld.service"}
	if _, err := c.runSystemctl(ctx, args...); err != nil {
		code := http.StatusBadGateway
		message := "firewalld " + action + "命令失败；状态不确定，请刷新后核对：" + commandDetail(err)
		if errors.Is(err, exec.ErrNotFound) {
			code = http.StatusServiceUnavailable
			message = "systemctl 不可用，无法执行 firewalld " + action + "；状态不确定，请刷新后核对：" + commandDetail(err)
		}
		if uncertainFailure(err) || ctx.Err() != nil {
			code = http.StatusGatewayTimeout
		}
		return types.FirewallStatus{}, &Error{Code: code, Message: message}
	}

	if confirmOnly {
		if err := ctx.Err(); err != nil {
			return types.FirewallStatus{}, &Error{Code: http.StatusGatewayTimeout, Message: "firewalld " + action + "命令已完成，但最终状态核验被中断，请刷新后核对"}
		}
		state = c.detectState(ctx)
		if err := ctx.Err(); err != nil {
			return types.FirewallStatus{State: state, Zones: []string{}, Rules: []types.FirewallRule{}}, &Error{Code: http.StatusGatewayTimeout, Message: "firewalld " + action + "命令已完成，但最终状态核验被中断，请刷新后核对"}
		}
		if state != targetState {
			return types.FirewallStatus{State: state, Zones: []string{}, Rules: []types.FirewallRule{}}, &Error{Code: http.StatusBadGateway, Message: "firewalld " + action + "命令已完成，但最终状态为 " + state + "，不是目标状态 " + targetState + "；状态不确定，请刷新后核对"}
		}
		return types.FirewallStatus{State: state, Zones: []string{}, Rules: []types.FirewallRule{}}, nil
	}

	status, statusErr := c.status(ctx, "")
	if statusErr != nil {
		code := http.StatusBadGateway
		var apiErr *Error
		if errors.As(statusErr, &apiErr) {
			code = apiErr.Code
		}
		if uncertainFailure(statusErr) || ctx.Err() != nil {
			code = http.StatusGatewayTimeout
		}
		what := "最终状态回读失败"
		if running {
			what = "规则或状态回读失败"
		}
		return status, &Error{Code: code, Message: "firewalld " + action + "命令已完成，但" + what + "，请先刷新后核对：" + statusErr.Error()}
	}
	if status.State != targetState {
		return status, &Error{Code: http.StatusBadGateway, Message: "firewalld " + action + "命令已完成，但最终状态为 " + status.State + "，不是目标状态 " + targetState + "；状态不确定，请刷新后核对"}
	}
	return status, nil
}
