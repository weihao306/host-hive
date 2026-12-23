// 本文件封装 firewall-cmd 的调用：状态检测、区域与规则读取、规则添加与移除。
// 所有命令都用 exec 参数数组执行、不经过 shell；本进程内的读改写由一把互斥锁
// 串行化，避免并发请求在「读取现有规则」与「写入」之间交错而误判。每条命令
// 都接收调用方的 context：排队拿到锁之后与每次实际写入之前都会检查，过期后
// 不再开始新的写入；命令超时取 context 剩余时间与单命令上限的更短者。命令因
// 超时或取消被终止时可能已经生效，这类失败一律按「状态不确定，请刷新」处理，
// 不断言未修改。
package firewall

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"host-hive/pkg/types"
)

// firewalldTimeout 是单条 firewall-cmd 命令的超时上限；调用方 context 的剩余
// 时间更短时取更短者。firewall-cmd 通常亚秒级返回，卡住时只阻塞本进程的防火墙
// 操作，不影响其他功能。
const firewalldTimeout = 10 * time.Second

// Error 是一次可预期的失败：Code 建议控制中心直接用作 HTTP 状态码（400/404/
// 422/502/503/504 等），Message 是给用户的中文说明；无法确认是否生效的失败在
// 说明里明确标注「状态不确定，请刷新」，让页面刷新后以 firewalld 的实际状态为准。
// Agent 端把它转成回报的 code/error，控制中心原样写回浏览器。
type Error struct {
	Code    int
	Message string
}

func (e *Error) Error() string { return e.Message }

// commandFailure 是一条 firewall-cmd 执行失败；output 保存 firewalld 的原始输出
// （优先 stderr），供拼进面向用户的说明，便于定位真实原因。
type commandFailure struct {
	err    error
	output string
}

func (f *commandFailure) Error() string { return f.err.Error() }

// Client 执行 firewall-cmd 命令。mu 串行化本进程内所有读改写：控制台的本机路径
// 与 Agent 的节点路径可能并发到达，list 与 add/remove 交错会导致误删或漏删。
type Client struct {
	mu  sync.Mutex
	run func(ctx context.Context, args ...string) (string, error)
}

// NewClient 返回调用真实 firewall-cmd 的客户端。
func NewClient() *Client {
	return &Client{run: runFirewallCmd}
}

// runFirewallCmd 以给定参数执行 firewall-cmd 并返回 stdout。参数原样传给
// exec.CommandContext，不经过 shell，值里的空格与引号不会改变命令结构。命令
// 超时取单命令上限与 context 剩余时间的更短者；命令因超时或取消被终止时，
// firewalld 可能已经完成写入，返回包装 context 错误的失败，由调用方按
// uncertainFailure 处理。
func runFirewallCmd(ctx context.Context, args ...string) (string, error) {
	timeout := firewalldTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if remaining := time.Until(deadline); remaining < timeout {
			timeout = remaining
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "firewall-cmd", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return stdout.String(), fmt.Errorf("firewall-cmd 执行被中断：%w", ctx.Err())
		}
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), &commandFailure{err: err, output: detail}
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

// uncertainFailure 判断一次执行失败是否「可能已经生效」：context 超时或取消后
// firewall-cmd 可能已完成写入才被终止，此时不能断言未修改，调用方必须按
// 「状态不确定，请刷新」处理。
func uncertainFailure(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled)
}

// commandDetail 提取执行错误里的 firewalld 原始输出，供拼进面向用户的说明。
func commandDetail(err error) string {
	var failure *commandFailure
	if errors.As(err, &failure) {
		return failure.output
	}
	return strings.TrimSpace(err.Error())
}

// readError 把读取类失败映射为客户端错误：超时或取消按 504 报告，其余失败按
// 502 报告并附上 firewalld 的原始说明。运行中的读取失败必须如实报错，
// 不能伪装成「没有规则」。
func readError(err error, what string) *Error {
	if uncertainFailure(err) {
		return &Error{Code: http.StatusGatewayTimeout, Message: "读取防火墙" + what + "超时，请重试"}
	}
	return &Error{Code: http.StatusBadGateway, Message: "无法读取防火墙" + what + "：" + commandDetail(err)}
}

// detectState 判断 firewalld 状态：--state 输出 running 且退出码 0 为运行中；
// 未运行时 firewall-cmd 输出 not running 并以非零退出；命令不存在或输出无法识别
// 时为不可用。
func (c *Client) detectState(ctx context.Context) string {
	out, err := c.run(ctx, "--state")
	text := strings.ToLower(strings.TrimSpace(out))
	if err == nil {
		if text == "running" {
			return types.FirewallStateRunning
		}
		return types.FirewallStateUnavailable
	}
	if errors.Is(err, exec.ErrNotFound) {
		return types.FirewallStateUnavailable
	}
	if strings.Contains(text, "not running") || strings.Contains(strings.ToLower(commandDetail(err)), "not running") {
		return types.FirewallStateStopped
	}
	return types.FirewallStateUnavailable
}

// Status 返回防火墙状态：zone 为空时使用默认区域。firewalld 未安装或无法查询时
// state 为 unavailable 且不报错；已安装但未运行时 firewall-cmd 的区域与规则查询
// 依赖运行中的 daemon，直接返回 stopped 与空区域、空规则，不尝试读取；运行中的
// 读取失败如实报错。区域不存在返回 Code 404 的 *Error。
func (c *Client) Status(ctx context.Context, zone string) (types.FirewallStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return types.FirewallStatus{}, &Error{Code: http.StatusGatewayTimeout, Message: "读取防火墙状态被中断（请求超时或已取消），请重试"}
	}
	return c.status(ctx, zone)
}

func (c *Client) status(ctx context.Context, zone string) (types.FirewallStatus, error) {
	status := types.FirewallStatus{State: c.detectState(ctx), Zones: []string{}, Rules: []types.FirewallRule{}}
	switch status.State {
	case types.FirewallStateRunning:
	case types.FirewallStateStopped:
		// 区域与规则查询依赖运行中的 daemon：停止时只如实返回 stopped，
		// 区域与规则为空，不读取也不报错。
		return status, nil
	default:
		return status, nil
	}
	zones, defaultZone, err := c.zoneInfo(ctx)
	if err != nil {
		return status, err
	}
	status.Zones, status.DefaultZone = zones, defaultZone
	target := strings.TrimSpace(zone)
	if target == "" {
		target = defaultZone
	}
	if target == "" {
		return status, &Error{Code: http.StatusBadGateway, Message: "无法确定默认区域"}
	}
	if !slices.Contains(zones, target) {
		return status, &Error{Code: http.StatusNotFound, Message: "区域 " + target + " 不存在"}
	}
	status.Zone = target
	rules, err := c.listRules(ctx, target)
	if err != nil {
		return status, err
	}
	status.Rules = rules
	return status, nil
}

// zoneInfo 返回区域列表与默认区域。
func (c *Client) zoneInfo(ctx context.Context) ([]string, string, error) {
	zonesOut, err := c.run(ctx, "--get-zones")
	if err != nil {
		return nil, "", readError(err, "区域列表")
	}
	zones := strings.Fields(zonesOut)
	if zones == nil {
		zones = []string{}
	}
	defaultOut, err := c.run(ctx, "--get-default-zone")
	if err != nil {
		return nil, "", readError(err, "默认区域")
	}
	return zones, strings.TrimSpace(defaultOut), nil
}

// listOption 返回读取某类规则的 firewall-cmd 选项。
func listOption(kind string) string {
	switch kind {
	case types.FirewallRuleSources:
		return "--list-rich-rules"
	case types.FirewallRuleForwards:
		return "--list-forward-ports"
	default:
		return "--list-ports"
	}
}

// kindLabel 是规则类型的中文标签，用于错误说明。
func kindLabel(kind string) string {
	switch kind {
	case types.FirewallRuleSources:
		return "IP"
	case types.FirewallRuleForwards:
		return "转发"
	default:
		return "端口"
	}
}

// listRules 读取区域三类规则并按归一化结果合并：Runtime 表示运行时配置包含该
// 规则，Permanent 表示持久配置包含它。解析不了或无法归一化的条目（例如带高级
// 选项的 rich rule）被跳过，不会出现在返回列表里，因此也永远不会被当作删除
// 候选。任何一层读取失败都如实报错，不伪装成「没有规则」。
func (c *Client) listRules(ctx context.Context, zone string) ([]types.FirewallRule, error) {
	merged := make(map[types.FirewallRuleSpec]*types.FirewallRule)
	addLayer := func(kind, output string, isRuntime bool) {
		for spec := range parseRules(kind, output) {
			rule := merged[spec]
			if rule == nil {
				rule = &types.FirewallRule{FirewallRuleSpec: spec}
				merged[spec] = rule
			}
			if isRuntime {
				rule.Runtime = true
			} else {
				rule.Permanent = true
			}
		}
	}
	for _, kind := range []string{types.FirewallRulePorts, types.FirewallRuleSources, types.FirewallRuleForwards} {
		option := listOption(kind)
		runtimeOut, err := c.run(ctx, "--zone="+zone, option)
		if err != nil {
			return nil, readError(err, kindLabel(kind)+"规则")
		}
		addLayer(kind, runtimeOut, true)
		permanentOut, err := c.run(ctx, "--permanent", "--zone="+zone, option)
		if err != nil {
			return nil, readError(err, "持久"+kindLabel(kind)+"规则")
		}
		addLayer(kind, permanentOut, false)
	}
	return sortRules(merged), nil
}

// sortRules 把合并结果排成稳定顺序：先按规则类型，再按端口、协议、来源、动作、
// 目标端口与目标地址，保证同一状态多次读取的返回一致（来源规则在同一来源地址
// 下可能同时存在允许、丢弃、拒绝多条，必须按动作继续区分）。
func sortRules(rules map[types.FirewallRuleSpec]*types.FirewallRule) []types.FirewallRule {
	list := make([]types.FirewallRule, 0, len(rules))
	for _, rule := range rules {
		list = append(list, *rule)
	}
	kindOrder := map[string]int{types.FirewallRulePorts: 0, types.FirewallRuleSources: 1, types.FirewallRuleForwards: 2}
	sort.Slice(list, func(i, j int) bool {
		a, b := list[i].FirewallRuleSpec, list[j].FirewallRuleSpec
		if kindOrder[a.Kind] != kindOrder[b.Kind] {
			return kindOrder[a.Kind] < kindOrder[b.Kind]
		}
		if a.Port != b.Port {
			return a.Port < b.Port
		}
		if a.Protocol != b.Protocol {
			return a.Protocol < b.Protocol
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.Action != b.Action {
			return a.Action < b.Action
		}
		if a.ToPort != b.ToPort {
			return a.ToPort < b.ToPort
		}
		return a.ToAddress < b.ToAddress
	})
	return list
}

// layerTokens 是某一类规则在运行时与持久层的原始配置条目。删除只能用这里读到的
// 原始条目执行，保证列表外的规则（例如带高级选项的 rich rule）不会被误删。
type layerTokens struct {
	runtime   []string
	permanent []string
}

// currentTokens 读取区域内某类规则的原始条目，按归一化后的规则取对应条目。
// rule 必须已经 NormalizeChange 归一化，才能与 parseRules 的键一致。
func (c *Client) currentTokens(ctx context.Context, zone string, rule types.FirewallRuleSpec) (layerTokens, error) {
	var result layerTokens
	option := listOption(rule.Kind)
	runtimeOut, err := c.run(ctx, "--zone="+zone, option)
	if err != nil {
		return result, readError(err, "当前规则")
	}
	permanentOut, err := c.run(ctx, "--permanent", "--zone="+zone, option)
	if err != nil {
		return result, readError(err, "当前持久规则")
	}
	result.runtime = parseRules(rule.Kind, runtimeOut)[rule]
	result.permanent = parseRules(rule.Kind, permanentOut)[rule]
	return result, nil
}

// runtimeTokenStandalone 重新读取运行时层该类规则的原始条目，确认本次写入的条目
// 仍然以独立条目存在。firewalld 可能把相邻或重叠的端口范围合并成一条，此时本次
// 写入的条目不再独立存在；只有确认独立存在才允许删除，避免连带删除原本就存在
// 的规则。
func (c *Client) runtimeTokenStandalone(ctx context.Context, zone, kind, token string) (bool, error) {
	out, err := c.run(ctx, "--zone="+zone, listOption(kind))
	if err != nil {
		return false, err
	}
	for _, entry := range rawEntries(kind, out) {
		if entry == token {
			return true, nil
		}
	}
	return false, nil
}

// Apply 在目标节点执行一次规则变更：先确认 firewalld 正在运行，再把规则写入
// 运行时与持久两层。添加时只补缺失的层，已存在的层保持不动；移除时逐条删除读
// 到的原始条目。排队拿到锁之后与每次实际写入之前都检查 context：过期后不再
// 开始新的写入。命令因超时或取消被终止时可能已经生效，这类失败与无法完全恢复
// 的失败一样，错误说明明确标注状态不确定、需要刷新，不断言未修改；能确认未做
// 任何修改时才如实说明。成功返回变更后的最新状态（重新读取的实际状态）。
func (c *Client) Apply(ctx context.Context, change types.FirewallChange) (types.FirewallStatus, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change, err := NormalizeChange(change)
	if err != nil {
		return types.FirewallStatus{}, &Error{Code: http.StatusBadRequest, Message: err.Error()}
	}
	if err := ctx.Err(); err != nil {
		return types.FirewallStatus{}, &Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行任何防火墙修改"}
	}
	status := types.FirewallStatus{State: c.detectState(ctx), Zones: []string{}, Rules: []types.FirewallRule{}}
	switch status.State {
	case types.FirewallStateRunning:
	case types.FirewallStateStopped:
		return status, &Error{Code: http.StatusUnprocessableEntity, Message: "firewalld 未运行，无法修改防火墙规则；请先启动 firewalld"}
	default:
		return status, &Error{Code: http.StatusServiceUnavailable, Message: "该节点上的 firewalld 不可用（未安装或无法查询），无法修改防火墙规则"}
	}
	zones, defaultZone, err := c.zoneInfo(ctx)
	if err != nil {
		return status, err
	}
	status.Zones, status.DefaultZone = zones, defaultZone
	zone := change.Zone
	if zone == "" {
		zone = defaultZone
	}
	if !slices.Contains(zones, zone) {
		return status, &Error{Code: http.StatusNotFound, Message: "区域 " + zone + " 不存在"}
	}
	status.Zone = zone

	current, err := c.currentTokens(ctx, zone, change.Rule)
	if err != nil {
		return status, err
	}
	if change.Operation == types.FirewallOperationAdd {
		err = c.addRule(ctx, zone, change.Rule, current)
	} else {
		err = c.removeRule(ctx, zone, change.Rule, current)
	}
	if err != nil {
		return status, err
	}
	return c.status(ctx, zone)
}

// notStartedError 是「还没有执行任何写入就过期」的错误：可以如实断言未修改。
func notStartedError() *Error {
	return &Error{Code: http.StatusGatewayTimeout, Message: "请求剩余时间不足，未执行任何防火墙修改"}
}

// interruptedError 是命令已经启动后被中断（超时或取消）的错误：firewalld 可能
// 已完成写入，绝不能断言未修改，统一要求刷新后以实际状态为准。
func interruptedError(prefix string, err error) *Error {
	return &Error{Code: http.StatusBadGateway, Message: prefix + "；状态不确定，请刷新后核对：" + commandDetail(err)}
}

// addRule 把规则添加到缺失的层：两层都已存在时直接返回（幂等）；运行时层成功
// 而持久层失败时，只有确认本次写入的运行时条目仍以独立条目存在才回滚它
// （firewalld 可能把相邻/重叠的端口范围合并，此时回滚会连带删除原有规则，
// 必须跳过并明确标注不确定）。命令被中断的失败可能已经生效，一律按不确定
// 处理，不断言未修改。
func (c *Client) addRule(ctx context.Context, zone string, rule types.FirewallRuleSpec, current layerTokens) error {
	option, value := ruleArgument(rule)
	inRuntime, inPermanent := len(current.runtime) > 0, len(current.permanent) > 0
	if inRuntime && inPermanent {
		return nil
	}
	wroteRuntime := false
	if !inRuntime {
		if err := ctx.Err(); err != nil {
			return notStartedError()
		}
		if _, err := c.run(ctx, "--zone="+zone, "--add-"+option+"="+value); err != nil {
			if uncertainFailure(err) {
				return interruptedError("添加运行时规则时执行被中断，规则可能已生效", err)
			}
			return &Error{Code: http.StatusBadGateway, Message: "添加运行时规则失败：" + commandDetail(err)}
		}
		wroteRuntime = true
	}
	if inPermanent {
		return nil
	}
	if err := ctx.Err(); err != nil {
		if wroteRuntime {
			return &Error{Code: http.StatusBadGateway, Message: "运行时配置已写入本次修改，但持久配置未写入；状态不确定，请刷新后核对"}
		}
		return notStartedError()
	}
	if _, err := c.run(ctx, "--permanent", "--zone="+zone, "--add-"+option+"="+value); err != nil {
		detail := commandDetail(err)
		if uncertainFailure(err) {
			// 持久写入可能被中断：无法判断是否已生效；也不回滚运行时，
			// 避免破坏可能已经写入一致的持久配置。
			return interruptedError("写入持久配置时执行被中断，规则可能已写入", err)
		}
		if !wroteRuntime {
			return &Error{Code: http.StatusBadGateway, Message: "写入持久配置失败，未做任何修改：" + detail}
		}
		return c.rollbackRuntimeAdd(ctx, zone, rule, option, value, detail)
	}
	return nil
}

// rollbackRuntimeAdd 回滚添加操作写入的运行时改动。只有重新读取后确认本次写入
// 的条目仍独立存在才删除它；条目可能被 firewalld 合并或无法确认时不回滚，
// 明确标注状态不确定，不承诺恢复原样。
func (c *Client) rollbackRuntimeAdd(ctx context.Context, zone string, rule types.FirewallRuleSpec, option, value, detail string) error {
	standalone, err := c.runtimeTokenStandalone(ctx, zone, rule.Kind, value)
	if err != nil {
		return &Error{Code: http.StatusBadGateway, Message: "写入持久配置失败，且无法确认运行时状态以便回滚；状态不确定，请刷新后核对：" + detail}
	}
	if !standalone {
		return &Error{Code: http.StatusBadGateway, Message: "写入持久配置失败；运行时规则可能已被 firewalld 合并，为避免误删原有规则未回滚；状态不确定，请刷新后核对：" + detail}
	}
	if _, err := c.run(ctx, "--zone="+zone, "--remove-"+option+"="+value); err != nil {
		return &Error{Code: http.StatusBadGateway, Message: "写入持久配置失败，且回滚失败；状态不确定，请刷新后核对：" + detail}
	}
	return &Error{Code: http.StatusBadGateway, Message: "写入持久配置失败，已恢复运行时配置，未做任何修改：" + detail}
}

// removeRule 从存在的层移除规则：任何层都不存在时返回 422（不执行误删）；每条
// 删除都使用读取到的原始条目。命令被中断或部分移除后失败时，可能已经生效的
// 部分无法撤销，错误说明明确标注状态不确定、需要刷新；一条都没删成功时才如实
// 说明未做任何修改。
func (c *Client) removeRule(ctx context.Context, zone string, rule types.FirewallRuleSpec, current layerTokens) error {
	if len(current.runtime) == 0 && len(current.permanent) == 0 {
		return &Error{Code: http.StatusUnprocessableEntity, Message: "该规则不存在，无需移除"}
	}
	option, _ := ruleArgument(rule)
	layers := []struct {
		permanent bool
		tokens    []string
	}{
		{false, current.runtime},
		{true, current.permanent},
	}
	removed := 0
	for _, layer := range layers {
		for _, token := range layer.tokens {
			if err := ctx.Err(); err != nil {
				if removed > 0 {
					return &Error{Code: http.StatusBadGateway, Message: "规则仅部分移除；状态不确定，请刷新后核对"}
				}
				return notStartedError()
			}
			args := make([]string, 0, 4)
			if layer.permanent {
				args = append(args, "--permanent")
			}
			args = append(args, "--zone="+zone, "--remove-"+option+"="+token)
			if _, err := c.run(ctx, args...); err != nil {
				detail := commandDetail(err)
				if uncertainFailure(err) {
					if removed > 0 {
						return interruptedError("规则移除被中断，可能仅部分生效", err)
					}
					return interruptedError("规则移除被中断，该规则可能已被移除", err)
				}
				if removed > 0 {
					return &Error{Code: http.StatusBadGateway, Message: "规则仅部分移除；状态不确定，请刷新后核对：" + detail}
				}
				return &Error{Code: http.StatusBadGateway, Message: "移除规则失败，未做任何修改：" + detail}
			}
			removed++
		}
	}
	return nil
}
