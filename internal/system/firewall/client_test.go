package firewall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"host-hive/pkg/types"
)

// fakeFirewalld 模拟 firewall-cmd 的行为：状态、区域、三层规则存储与故障注入。
// 规则按「层|区域|类型」保存原始条目，add/remove 只修改对应条目，
// 与真实 firewalld 的运行时/持久双层语义一致。fail 注入执行失败；
// mergeAdjacent 打开时模拟 firewalld 把相邻/重叠的同协议端口范围合并成一条。
type fakeFirewalld struct {
	missing            bool // 未安装：命令不存在
	notRunning         bool // 已安装但未运行
	mergeAdjacent      bool // 添加端口时合并相邻/重叠范围
	zones              []string
	defaultZone        string
	rules              map[string][]string
	fail               func(args []string) error
	calls              [][]string
	systemctlFail      func(args []string) error
	systemctlKeepState bool
	systemctlCalls     [][]string
	stateHook          func()
	systemdView        string // systemctl show firewalld.service 的固定输出；为空时按 missing/notRunning 推导
	stateErr           error  // --state 查询失败的注入错误（模拟 D-Bus 等待超时等），优先于 missing/notRunning
}

func newFake(zones []string, defaultZone string) *fakeFirewalld {
	return &fakeFirewalld{zones: zones, defaultZone: defaultZone, rules: map[string][]string{}}
}

func (f *fakeFirewalld) key(layer, zone, kind string) string {
	return layer + "|" + zone + "|" + kind
}

func (f *fakeFirewalld) add(layer, zone, kind, token string) {
	k := f.key(layer, zone, kind)
	f.rules[k] = append(f.rules[k], token)
}

func (f *fakeFirewalld) remove(layer, zone, kind, token string) {
	k := f.key(layer, zone, kind)
	tokens := f.rules[k]
	for i, existing := range tokens {
		if existing == token {
			f.rules[k] = append(tokens[:i], tokens[i+1:]...)
			return
		}
	}
}

// listAll 按真实输出格式拼接指定层与区域的 --list-all 结果：区域头行、
// ports 与 forward-ports 内联分段、rich rules 分段加制表缩进条目。
func (f *fakeFirewalld) listAll(layer, zone string) string {
	lines := []string{zone + " (default, active)"}
	lines = append(lines, "  ports: "+strings.Join(f.rules[f.key(layer, zone, types.FirewallRulePorts)], " "))
	lines = append(lines, "  forward-ports: "+strings.Join(f.rules[f.key(layer, zone, types.FirewallRuleForwards)], " "))
	lines = append(lines, "  rich rules: ")
	for _, rule := range f.rules[f.key(layer, zone, types.FirewallRuleSources)] {
		lines = append(lines, "\t"+rule)
	}
	return strings.Join(lines, "\n")
}

// listOptionFor 在参数里找到读取规则的选项（客户端把 --zone 放在选项前面）。
func listOptionFor(args []string) string {
	for _, arg := range args {
		switch arg {
		case "--list-ports":
			return types.FirewallRulePorts
		case "--list-rich-rules":
			return types.FirewallRuleSources
		case "--list-forward-ports":
			return types.FirewallRuleForwards
		}
	}
	return ""
}

// mutationArg 在参数里找到 add/remove 选项（--permanent 可能排在前面），
// 返回与 listOptionFor 一致的类型键（ports/sources/forwards）。
func mutationArg(args []string) (arg, option string, ok bool) {
	kinds := []struct{ prefix, kind string }{
		{"--add-port=", types.FirewallRulePorts},
		{"--remove-port=", types.FirewallRulePorts},
		{"--add-rich-rule=", types.FirewallRuleSources},
		{"--remove-rich-rule=", types.FirewallRuleSources},
		{"--add-forward-port=", types.FirewallRuleForwards},
		{"--remove-forward-port=", types.FirewallRuleForwards},
	}
	for _, candidate := range args {
		for _, entry := range kinds {
			if strings.HasPrefix(candidate, entry.prefix) {
				return candidate, entry.kind, true
			}
		}
	}
	return "", "", false
}

// portRange 是一个端口范围条目：start-end（含）与协议，如 80/tcp、8080-8090/udp。
type portRange struct {
	start, end int
	protocol   string
}

func parsePortRange(token string) (portRange, bool) {
	body, protocol, found := strings.Cut(token, "/")
	if !found {
		return portRange{}, false
	}
	startText, endText, hasRange := strings.Cut(body, "-")
	if !hasRange {
		endText = startText
	}
	start, err1 := strconv.Atoi(startText)
	end, err2 := strconv.Atoi(endText)
	if err1 != nil || err2 != nil || start <= 0 || end < start {
		return portRange{}, false
	}
	return portRange{start: start, end: end, protocol: protocol}, true
}

func (r portRange) token() string {
	if r.start == r.end {
		return strconv.Itoa(r.start) + "/" + r.protocol
	}
	return strconv.Itoa(r.start) + "-" + strconv.Itoa(r.end) + "/" + r.protocol
}

// mergePortTokens 模拟 firewalld 对同协议相邻/重叠端口范围的自动合并：
// 合并后原条目不再独立存在；无法解析的条目原样保留，不参与合并。
func mergePortTokens(tokens []string, added string) []string {
	ranges := make([]portRange, 0, len(tokens)+1)
	kept := make([]string, 0, len(tokens))
	if merged, ok := parsePortRange(added); ok {
		ranges = append(ranges, merged)
	}
	for _, token := range tokens {
		if parsed, ok := parsePortRange(token); ok {
			ranges = append(ranges, parsed)
		} else {
			kept = append(kept, token)
		}
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].protocol != ranges[j].protocol {
			return ranges[i].protocol < ranges[j].protocol
		}
		return ranges[i].start < ranges[j].start
	})
	merged := make([]portRange, 0, len(ranges))
	for _, item := range ranges {
		if len(merged) == 0 {
			merged = append(merged, item)
			continue
		}
		last := &merged[len(merged)-1]
		if last.protocol == item.protocol && item.start <= last.end+1 {
			if item.start < last.start {
				last.start = item.start
			}
			if item.end > last.end {
				last.end = item.end
			}
			continue
		}
		merged = append(merged, item)
	}
	out := make([]string, 0, len(merged))
	for _, item := range merged {
		out = append(out, item.token())
	}
	return append(out, kept...)
}

func (f *fakeFirewalld) run(ctx context.Context, args ...string) (string, error) {
	// 模拟真实实现：context 已结束（取消或超时）时命令被中断，返回包装
	// context 错误的失败，而不是静默成功。
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("firewall-cmd 执行被中断：%w", err)
	}
	f.calls = append(f.calls, args)
	permanent := false
	zone := ""
	for _, arg := range args {
		switch {
		case arg == "--permanent":
			permanent = true
		case strings.HasPrefix(arg, "--zone="):
			zone = strings.TrimPrefix(arg, "--zone=")
		}
	}
	layer := "runtime"
	if permanent {
		layer = "permanent"
	}

	switch args[0] {
	case "--state":
		if f.stateHook != nil {
			f.stateHook()
		}
		if f.stateErr != nil {
			return "", f.stateErr
		}
		if f.missing {
			return "", fmt.Errorf("exec: %q not found: %w", "firewall-cmd", exec.ErrNotFound)
		}
		if f.notRunning {
			return "", errors.New("FirewallD is not running")
		}
		return "running\n", nil
	case "--get-zones":
		return strings.Join(f.zones, " "), nil
	case "--get-default-zone":
		return f.defaultZone, nil
	}
	if slices.Contains(args, "--list-all") {
		if f.fail != nil {
			if err := f.fail(args); err != nil {
				return "", err
			}
		}
		return f.listAll(layer, zone), nil
	}
	if kind := listOptionFor(args); kind != "" {
		if f.fail != nil {
			if err := f.fail(args); err != nil {
				return "", err
			}
		}
		return strings.Join(f.rules[f.key(layer, zone, kind)], "\n"), nil
	}
	if arg, option, ok := mutationArg(args); ok {
		if f.fail != nil {
			if err := f.fail(args); err != nil {
				return "", err
			}
		}
		value := arg[strings.Index(arg, "=")+1:]
		if strings.HasPrefix(arg, "--add-") {
			if option == types.FirewallRulePorts && f.mergeAdjacent {
				key := f.key(layer, zone, option)
				f.rules[key] = mergePortTokens(f.rules[key], value)
			} else {
				f.add(layer, zone, option, value)
			}
		} else {
			f.remove(layer, zone, option, value)
		}
		return "", nil
	}
	return "", fmt.Errorf("unexpected firewall-cmd arguments: %v", args)
}

// hasFlag 判断参数里是否有某个独立开关（如 --permanent）。
func hasFlag(args []string, flag string) bool {
	for _, arg := range args {
		if arg == flag {
			return true
		}
	}
	return false
}

// hasPrefixAny 判断是否有参数以某个前缀开头（如 --add- / --remove-）。
func hasPrefixAny(args []string, prefix string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, prefix) {
			return true
		}
	}
	return false
}

func (f *fakeFirewalld) runSystemctl(ctx context.Context, args ...string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("systemctl 执行被中断：%w", err)
	}
	// systemctl show 探测：只返回预设的 unit 视图，不计入 systemctlCalls（那里只
	// 记录 start/stop 变更），也不受 systemctlFail 影响。未预设视图时返回错误，
	// 模拟 systemd 探测不可用，让 detectState 回退到 firewall-cmd 判定。
	if len(args) > 0 && args[0] == "show" {
		if f.systemdView == "" {
			return "", fmt.Errorf("systemctl show 探测不可用")
		}
		return f.systemdView, nil
	}
	f.systemctlCalls = append(f.systemctlCalls, args)
	if len(args) != 3 || args[0] != "--no-ask-password" ||
		(args[1] != "start" && args[1] != "stop") || args[2] != "firewalld.service" {
		return "", fmt.Errorf("unexpected systemctl arguments: %v", args)
	}
	if f.systemctlFail != nil {
		if err := f.systemctlFail(args); err != nil {
			return "", err
		}
	}
	if !f.systemctlKeepState {
		f.notRunning = args[1] == "stop"
	}
	return "", nil
}

func newTestClient(f *fakeFirewalld) *Client {
	return &Client{run: f.run, runSystemctl: f.runSystemctl}
}

func runningFake(t *testing.T) (*Client, *fakeFirewalld) {
	t.Helper()
	f := newFake([]string{"public", "home", "drop"}, "public")
	f.notRunning = false
	return newTestClient(f), f
}

func TestStatusRunningMergesLayers(t *testing.T) {
	client, f := runningFake(t)
	f.add("runtime", "public", types.FirewallRulePorts, "80/tcp")
	f.add("permanent", "public", types.FirewallRulePorts, "80/tcp")
	f.add("permanent", "public", types.FirewallRulePorts, "443/tcp")
	f.add("permanent", "public", types.FirewallRuleSources, `rule family="ipv4" source address="10.0.0.0/8" accept`)
	f.add("runtime", "public", types.FirewallRuleForwards, "port=80:proto=tcp:toport=8080:toaddr=")

	status, err := client.Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateRunning || status.Zone != "public" || status.DefaultZone != "public" {
		t.Fatalf("status = %+v, want running public zone", status)
	}
	if len(status.Zones) != 3 {
		t.Fatalf("zones = %v, want the three configured zones", status.Zones)
	}
	bySpec := make(map[types.FirewallRuleSpec]types.FirewallRule, len(status.Rules))
	for _, rule := range status.Rules {
		bySpec[rule.FirewallRuleSpec] = rule
	}
	ports := bySpec[types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP}]
	if !ports.Runtime || !ports.Permanent {
		t.Fatalf("80/tcp = %+v, want runtime and permanent", ports)
	}
	https := bySpec[types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "443", Protocol: types.FirewallProtocolTCP}]
	if https.Runtime || !https.Permanent {
		t.Fatalf("443/tcp = %+v, want permanent only", https)
	}
	sources := bySpec[types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.0.0.0/8", Action: types.FirewallActionAccept}]
	if sources.Runtime || !sources.Permanent {
		t.Fatalf("source rule = %+v, want permanent only", sources)
	}
	forward := bySpec[types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: types.FirewallProtocolTCP, ToPort: "8080"}]
	if !forward.Runtime || forward.Permanent {
		t.Fatalf("forward rule = %+v, want runtime only (empty toaddr parsed)", forward)
	}
}

func TestStatusRunningReadErrorReportsFailure(t *testing.T) {
	client, f := runningFake(t)
	// 运行中的规则读取失败必须如实报错，不能伪装成「没有规则」。
	f.fail = func(args []string) error {
		if listOptionFor(args) != "" || slices.Contains(args, "--list-all") {
			return errors.New("firewall-cmd: simulated read failure")
		}
		return nil
	}
	_, err := client.Status(context.Background(), "")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("status err = %v, want 502", err)
	}
}

func TestStatusStoppedReturnsEmptyWithoutDaemonReads(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	f.add("permanent", "public", types.FirewallRulePorts, "80/tcp")

	status, err := client.Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateStopped {
		t.Fatalf("state = %q, want stopped", status.State)
	}
	// 区域与规则查询依赖运行中的 daemon：停止时不读取，区域与规则为空。
	if len(status.Zones) != 0 || len(status.Rules) != 0 {
		t.Fatalf("status = %+v, want empty zones and rules while stopped", status)
	}
	if len(f.calls) != 1 || f.calls[0][0] != "--state" {
		t.Fatalf("calls = %v, want only --state", f.calls)
	}
}

func TestDetectStateStoppedViaSystemdSkipsFirewallCmd(t *testing.T) {
	// firewalld 已安装但停止：systemd 明确 inactive/dead 时直接判定 stopped，
	// 不再调用 firewall-cmd --state。停止时该命令会等待 D-Bus 数秒到十几秒才超时，
	// 旧实现因此把已停止误判为不可用，令启停开关不可点击（本次修复的核心场景）。
	f := newFake(nil, "")
	f.systemdView = "LoadState=loaded\nActiveState=inactive\nSubState=dead\n"
	// 若代码错误地回退到 firewall-cmd，--state 会返回该超时错误，使断言失败。
	f.stateErr = fmt.Errorf("firewall-cmd 执行被中断：%w", context.DeadlineExceeded)

	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateStopped {
		t.Fatalf("state = %q, want stopped", status.State)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v, want firewall-cmd not invoked when systemd confirms stopped", f.calls)
	}
}

func TestDetectStateActiveUnitButQueryFailureStaysUnavailable(t *testing.T) {
	// unit 处于 active 但 firewall-cmd 查询失败（D-Bus 故障等）时仍判定不可用，
	// 不因查询失败误报 stopped：systemd 探测只对「明确停止」短路，active 一律回退，
	// 由 firewall-cmd 的输出决定最终状态（保持 unavailable 的既有约束）。
	f := newFake([]string{"public"}, "public")
	f.systemdView = "LoadState=loaded\nActiveState=active\nSubState=running\n"
	f.stateErr = errors.New("Failed to get D-Bus connection")

	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateUnavailable {
		t.Fatalf("state = %q, want unavailable", status.State)
	}
	if len(f.calls) != 1 || f.calls[0][0] != "--state" {
		t.Fatalf("calls = %v, want firewall-cmd --state consulted for an active unit", f.calls)
	}
}

func TestParseSystemctlShowExtractsUnitStates(t *testing.T) {
	out := "LoadState=loaded\nActiveState=inactive\nSubState=dead\n"
	load, active, sub := parseSystemctlShow(out)
	if load != "loaded" || active != "inactive" || sub != "dead" {
		t.Fatalf("parseSystemctlShow = %q/%q/%q, want loaded/inactive/dead", load, active, sub)
	}
	// 缺失字段保持空串，无法解读的调用方据此回退。
	load, active, sub = parseSystemctlShow("ActiveState=active\n")
	if load != "" || active != "active" || sub != "" {
		t.Fatalf("parseSystemctlShow = %q/%q/%q, want empty/active/empty", load, active, sub)
	}
}

func TestStatusNotInstalledWhenCommandMissing(t *testing.T) {
	// not_installed 需要双重证据：firewall-cmd 二进制缺失且 systemd 确认 unit
	// 也不存在（LoadState=not-found）。
	f := newFake(nil, "")
	f.missing = true
	f.systemdView = "LoadState=not-found\nActiveState=inactive\nSubState=dead\n"
	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateNotInstalled || len(status.Rules) != 0 {
		t.Fatalf("status = %+v, want not_installed with no rules", status)
	}
}

func TestDetectStateMissingBinaryWithActiveUnitIsUnavailable(t *testing.T) {
	// 二进制缺失但 unit 确认存在且活动：证据不足以判定未安装，判定不可用。
	f := newFake(nil, "")
	f.missing = true
	f.systemdView = "LoadState=loaded\nActiveState=active\nSubState=running\n"
	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateUnavailable {
		t.Fatalf("state = %q, want unavailable", status.State)
	}
}

func TestDetectStateMissingBinaryWithoutProbeIsUnavailable(t *testing.T) {
	// 二进制缺失且 systemd 探测不可用：unit 状态未确认，判定不可用而非未安装。
	f := newFake(nil, "")
	f.missing = true
	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateUnavailable {
		t.Fatalf("state = %q, want unavailable", status.State)
	}
}

func TestDetectStateActiveUnitIgnoresNotRunningSubstring(t *testing.T) {
	// unit 确认活动但 --state 失败且失败输出含 not running：D-Bus 故障等不应
	// 误报 stopped，判定不可用。
	f := newFake([]string{"public"}, "public")
	f.systemdView = "LoadState=loaded\nActiveState=active\nSubState=running\n"
	f.stateErr = errors.New("FirewallD is not running")
	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateUnavailable {
		t.Fatalf("state = %q, want unavailable", status.State)
	}
}

func TestStatusUnknownZone(t *testing.T) {
	client, _ := runningFake(t)
	_, err := client.Status(context.Background(), "work")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Fatalf("status(work) err = %v, want 404", err)
	}
}

func TestStatusExpiredContextDoesNotRun(t *testing.T) {
	client, f := runningFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := client.Status(ctx, "")
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusGatewayTimeout {
		t.Fatalf("status with expired ctx err = %v, want 504", err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v, want no command executed", f.calls)
	}
}

func TestApplyAddWritesBothLayers(t *testing.T) {
	client, f := runningFake(t)
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "8080", Protocol: types.FirewallProtocolTCP,
	}}
	status, err := client.Apply(context.Background(), change)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if len(f.rules[f.key("runtime", "public", types.FirewallRulePorts)]) != 1 ||
		len(f.rules[f.key("permanent", "public", types.FirewallRulePorts)]) != 1 {
		t.Fatalf("rules after add = %v, want one token in each layer", f.rules)
	}
	if len(status.Rules) != 1 || !status.Rules[0].Runtime || !status.Rules[0].Permanent {
		t.Fatalf("returned status = %+v, want the new rule in both layers", status)
	}
}

func TestApplyAddIsIdempotent(t *testing.T) {
	client, f := runningFake(t)
	rule := types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP}
	f.add("runtime", "public", types.FirewallRulePorts, "80/tcp")
	f.add("permanent", "public", types.FirewallRulePorts, "80/tcp")

	if _, err := client.Apply(context.Background(), types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: rule}); err != nil {
		t.Fatalf("apply: %v", err)
	}
	for _, call := range f.calls {
		for _, arg := range call {
			if strings.HasPrefix(arg, "--add-") {
				t.Fatalf("existing rule was added again: %v", call)
			}
		}
	}
}

func TestApplyAddRollsBackRuntimeWhenPermanentFails(t *testing.T) {
	client, f := runningFake(t)
	// 持久层添加失败，运行时层添加成功：必须回滚运行时改动。
	f.fail = func(args []string) error {
		if hasFlag(args, "--permanent") && hasPrefixAny(args, "--add-") {
			return errors.New("firewall-cmd: simulated failure")
		}
		return nil
	}
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "8080", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("apply err = %v, want 502", err)
	}
	if len(f.rules[f.key("runtime", "public", types.FirewallRulePorts)]) != 0 {
		t.Fatalf("runtime layer after failed add = %v, want the rollback to remove the token", f.rules)
	}
	if !strings.Contains(apiErr.Message, "未做任何修改") {
		t.Fatalf("message = %q, want the confirmed no-change wording", apiErr.Message)
	}
}

func TestApplyAddReportsUncertainWhenRollbackFails(t *testing.T) {
	client, f := runningFake(t)
	// 持久层添加与回滚用的运行时移除都失败：状态不确定，必须明确告知。
	f.fail = func(args []string) error {
		if (hasFlag(args, "--permanent") && hasPrefixAny(args, "--add-")) || hasPrefixAny(args, "--remove-") {
			return errors.New("firewall-cmd: simulated failure")
		}
		return nil
	}
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "8080", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("apply err = %v, want 502", err)
	}
	if !strings.Contains(apiErr.Message, "状态不确定") || !strings.Contains(apiErr.Message, "刷新") {
		t.Fatalf("message = %q, want the uncertain-state wording", apiErr.Message)
	}
}

func TestApplyAddInterruptedPermanentIsUncertainWithoutRollback(t *testing.T) {
	client, f := runningFake(t)
	// 持久层写入因超时/取消被中断：可能已经生效，不能断言未修改，也不能
	// 回滚运行时（可能破坏已写入一致的持久配置），必须明确标注不确定。
	f.fail = func(args []string) error {
		if hasFlag(args, "--permanent") && hasPrefixAny(args, "--add-") {
			return fmt.Errorf("firewall-cmd 执行被中断：%w", context.DeadlineExceeded)
		}
		return nil
	}
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "8080", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("apply err = %v, want 502", err)
	}
	if !strings.Contains(apiErr.Message, "状态不确定") || !strings.Contains(apiErr.Message, "刷新") {
		t.Fatalf("message = %q, want the uncertain-state wording", apiErr.Message)
	}
	// 不允许回滚：运行时条目必须还在，且不能发出任何 remove。
	if len(f.rules[f.key("runtime", "public", types.FirewallRulePorts)]) != 1 {
		t.Fatalf("runtime layer = %v, want the interrupted write kept (no rollback)", f.rules)
	}
	for _, call := range f.calls {
		if hasPrefixAny(call, "--remove-") {
			t.Fatalf("remove issued after interrupted write: %v", call)
		}
	}
}

func TestApplyAddExpiredContextDoesNotStartWrite(t *testing.T) {
	client, f := runningFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(ctx, change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusGatewayTimeout {
		t.Fatalf("apply with expired ctx err = %v, want 504", err)
	}
	if !strings.Contains(apiErr.Message, "未执行") {
		t.Fatalf("message = %q, want the not-started wording", apiErr.Message)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v, want no command executed", f.calls)
	}
}

func TestApplyAddRollbackSkippedWhenPortRangeMerged(t *testing.T) {
	client, f := runningFake(t)
	f.mergeAdjacent = true
	// 原有 80/tcp 在运行时层；新增 81/tcp 会被 firewalld 合并成 80-81/tcp，
	// 原条目不再独立存在。持久层写入失败时不得回滚（会连带删除原有规则）。
	f.add("runtime", "public", types.FirewallRulePorts, "80/tcp")
	f.fail = func(args []string) error {
		if hasFlag(args, "--permanent") && hasPrefixAny(args, "--add-") {
			return errors.New("firewall-cmd: simulated failure")
		}
		return nil
	}
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "81", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("apply err = %v, want 502", err)
	}
	if !strings.Contains(apiErr.Message, "状态不确定") || !strings.Contains(apiErr.Message, "刷新") {
		t.Fatalf("message = %q, want the uncertain-state wording", apiErr.Message)
	}
	// 原有 80/tcp（已合并为 80-81/tcp）必须保留，不能发出 remove。
	tokens := f.rules[f.key("runtime", "public", types.FirewallRulePorts)]
	if len(tokens) != 1 || tokens[0] != "80-81/tcp" {
		t.Fatalf("runtime layer = %v, want the merged range kept", tokens)
	}
	for _, call := range f.calls {
		if hasPrefixAny(call, "--remove-") {
			t.Fatalf("remove issued while merged: %v", call)
		}
	}
}

func TestApplyRemoveUsesOriginalTokensAndKeepsAdvancedRules(t *testing.T) {
	client, f := runningFake(t)
	plain := `rule family="ipv4" source address="10.0.0.0/8" accept`
	advanced := `rule family="ipv4" source address="10.0.0.0/8" log accept`
	f.add("runtime", "public", types.FirewallRuleSources, plain)
	f.add("runtime", "public", types.FirewallRuleSources, advanced)
	f.add("permanent", "public", types.FirewallRuleSources, plain)
	f.add("permanent", "public", types.FirewallRuleSources, advanced)

	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationRemove, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRuleSources, Source: "10.0.0.0/8", Action: types.FirewallActionAccept,
	}}
	if _, err := client.Apply(context.Background(), change); err != nil {
		t.Fatalf("apply: %v", err)
	}
	for _, layer := range []string{"runtime", "permanent"} {
		tokens := f.rules[f.key(layer, "public", types.FirewallRuleSources)]
		if len(tokens) != 1 || tokens[0] != advanced {
			t.Fatalf("%s layer = %v, want only the advanced rule untouched", layer, tokens)
		}
	}
}

func TestApplyRemoveMissingRule(t *testing.T) {
	client, _ := runningFake(t)
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationRemove, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "9999", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("apply err = %v, want 422", err)
	}
}

func TestApplyRemovePartialFailureIsUncertain(t *testing.T) {
	client, f := runningFake(t)
	token := "80/tcp"
	f.add("runtime", "public", types.FirewallRulePorts, token)
	f.add("permanent", "public", types.FirewallRulePorts, token)
	// 运行时移除成功后，持久层移除失败：部分移除，状态不确定。
	f.fail = func(args []string) error {
		if hasFlag(args, "--permanent") && hasPrefixAny(args, "--remove-") {
			return errors.New("firewall-cmd: simulated failure")
		}
		return nil
	}
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationRemove, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("apply err = %v, want 502", err)
	}
	if !strings.Contains(apiErr.Message, "状态不确定") {
		t.Fatalf("message = %q, want the uncertain-state wording", apiErr.Message)
	}
	if len(f.rules[f.key("runtime", "public", types.FirewallRulePorts)]) != 0 {
		t.Fatalf("runtime layer = %v, want the rule removed", f.rules)
	}
	if len(f.rules[f.key("permanent", "public", types.FirewallRulePorts)]) != 1 {
		t.Fatalf("permanent layer = %v, want the rule still present", f.rules)
	}
}

func TestApplyRemoveInterruptedIsUncertain(t *testing.T) {
	client, f := runningFake(t)
	token := "80/tcp"
	f.add("runtime", "public", types.FirewallRulePorts, token)
	f.add("permanent", "public", types.FirewallRulePorts, token)
	// 移除命令因超时/取消被中断：可能已经生效，不能断言未修改。
	f.fail = func(args []string) error {
		if hasPrefixAny(args, "--remove-") {
			return fmt.Errorf("firewall-cmd 执行被中断：%w", context.DeadlineExceeded)
		}
		return nil
	}
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationRemove, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}
	_, err := client.Apply(context.Background(), change)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway {
		t.Fatalf("apply err = %v, want 502", err)
	}
	if !strings.Contains(apiErr.Message, "状态不确定") || !strings.Contains(apiErr.Message, "刷新") {
		t.Fatalf("message = %q, want the uncertain-state wording", apiErr.Message)
	}
	if strings.Contains(apiErr.Message, "未做任何修改") {
		t.Fatalf("message = %q, must not claim no change after an interrupted command", apiErr.Message)
	}
}

func TestApplyRejectsInvalidInputAndState(t *testing.T) {
	client, _ := runningFake(t)
	if _, err := client.Apply(context.Background(), types.FirewallChange{Zone: "public", Operation: "reload", Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}}); err == nil {
		t.Fatal("apply with bad operation = nil error, want validation error")
	}

	client, stoppedFake := runningFake(t)
	stoppedFake.notRunning = true
	_, err := client.Apply(context.Background(), types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("apply on stopped firewalld err = %v, want 422", err)
	}

	missing := newFake(nil, "")
	missing.missing = true
	_, err = newTestClient(missing).Apply(context.Background(), types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}})
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("apply on missing firewalld err = %v, want 503", err)
	}
}

func TestApplyUnknownZone(t *testing.T) {
	client, _ := runningFake(t)
	_, err := client.Apply(context.Background(), types.FirewallChange{Zone: "work", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP,
	}})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusNotFound {
		t.Fatalf("apply err = %v, want 404", err)
	}
}

func TestApplyEmptyZoneUsesDefault(t *testing.T) {
	client, f := runningFake(t)
	change := types.FirewallChange{Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRuleForwards, Port: "80", Protocol: types.FirewallProtocolTCP, ToPort: "8080",
	}}
	status, err := client.Apply(context.Background(), change)
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if status.Zone != "public" {
		t.Fatalf("zone = %q, want the default zone", status.Zone)
	}
	if len(f.rules[f.key("runtime", "public", types.FirewallRuleForwards)]) != 1 {
		t.Fatalf("rules = %v, want the forward in the default zone", f.rules)
	}
}

func TestSourceRulesSortByAction(t *testing.T) {
	client, f := runningFake(t)
	f.add("permanent", "public", types.FirewallRuleSources, `rule family="ipv4" source address="10.0.0.0/8" reject`)
	f.add("permanent", "public", types.FirewallRuleSources, `rule family="ipv4" source address="10.0.0.0/8" drop`)
	f.add("permanent", "public", types.FirewallRuleSources, `rule family="ipv4" source address="10.0.0.0/8" accept`)

	status, err := client.Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	actions := make([]string, 0, len(status.Rules))
	for _, rule := range status.Rules {
		actions = append(actions, rule.Action)
	}
	want := []string{types.FirewallActionAccept, types.FirewallActionDrop, types.FirewallActionReject}
	if len(actions) != len(want) {
		t.Fatalf("rules = %v, want three source rules", actions)
	}
	for i := range want {
		if actions[i] != want[i] {
			t.Fatalf("actions = %v, want %v sorted by action", actions, want)
		}
	}
}

func TestSetRunningStartsWithFixedSystemctlArgs(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	status, err := client.SetRunning(context.Background(), true)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if status.State != types.FirewallStateRunning || status.Zone != "public" {
		t.Fatalf("status = %+v, want running public", status)
	}
	if len(f.systemctlCalls) != 1 {
		t.Fatalf("systemctl calls = %v, want one", f.systemctlCalls)
	}
	args := f.systemctlCalls[0]
	if len(args) != 3 || args[0] != "--no-ask-password" || args[1] != "start" || args[2] != "firewalld.service" {
		t.Fatalf("systemctl args = %v, want fixed start argv", args)
	}
}

func TestSetRunningStopsAndReturnsEmptyRules(t *testing.T) {
	client, f := runningFake(t)
	status, err := client.SetRunning(context.Background(), false)
	if err != nil {
		t.Fatalf("stop: %v", err)
	}
	if status.State != types.FirewallStateStopped || len(status.Zones) != 0 || len(status.Rules) != 0 {
		t.Fatalf("status = %+v, want stopped with empty zones and rules", status)
	}
	if len(f.systemctlCalls) != 1 || len(f.systemctlCalls[0]) != 3 || f.systemctlCalls[0][1] != "stop" {
		t.Fatalf("systemctl calls = %v, want one stop", f.systemctlCalls)
	}
}

func TestSetRunningIsIdempotent(t *testing.T) {
	client, f := runningFake(t)
	if _, err := client.SetRunning(context.Background(), true); err != nil {
		t.Fatalf("already running: %v", err)
	}
	if len(f.systemctlCalls) != 0 {
		t.Fatalf("running target executed systemctl: %v", f.systemctlCalls)
	}
	f.notRunning = true
	if _, err := client.SetRunning(context.Background(), false); err != nil {
		t.Fatalf("already stopped: %v", err)
	}
	if len(f.systemctlCalls) != 0 {
		t.Fatalf("stopped target executed systemctl: %v", f.systemctlCalls)
	}
}

func TestSetRunningReportsCommandFailureAndTimeout(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	f.systemctlFail = func(args []string) error { return errors.New("systemctl: simulated failure") }
	_, err := client.SetRunning(context.Background(), true)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway || !strings.Contains(apiErr.Message, "状态不确定") {
		t.Fatalf("failure err = %v, want 502 with uncertain state", err)
	}

	client, f = runningFake(t)
	f.notRunning = true
	f.systemctlFail = func(args []string) error {
		return fmt.Errorf("systemctl 执行被中断：%w", context.DeadlineExceeded)
	}
	_, err = client.SetRunning(context.Background(), true)
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusGatewayTimeout || !strings.Contains(apiErr.Message, "刷新") {
		t.Fatalf("timeout err = %v, want 504 with refresh advice", err)
	}
}

func TestSetRunningRejectsFinalStateMismatch(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	f.systemctlKeepState = true
	status, err := client.SetRunning(context.Background(), true)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway || !strings.Contains(apiErr.Message, "最终状态") {
		t.Fatalf("mismatch err = %v, want final-state error", err)
	}
	if status.State != types.FirewallStateStopped {
		t.Fatalf("status = %+v, want the observed stopped state", status)
	}
	if len(f.systemctlCalls) != 1 || f.systemctlCalls[0][1] != "start" {
		t.Fatalf("systemctl calls = %v, want no automatic reverse stop", f.systemctlCalls)
	}
}

func TestSetRunningUnavailableAndReadFailureAfterStart(t *testing.T) {
	client, f := runningFake(t)
	f.missing = true
	_, err := client.SetRunning(context.Background(), true)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing err = %v, want 503", err)
	}
	if len(f.systemctlCalls) != 0 {
		t.Fatalf("missing firewalld executed systemctl: %v", f.systemctlCalls)
	}

	client, f = runningFake(t)
	f.notRunning = true
	f.fail = func(args []string) error {
		if hasPrefixAny(args, "--list-") {
			return errors.New("rules read failed")
		}
		return nil
	}
	_, err = client.SetRunning(context.Background(), true)
	if !errors.As(err, &apiErr) || !strings.Contains(apiErr.Message, "请先刷新") {
		t.Fatalf("read-back err = %v, want refresh advice", err)
	}
	if len(f.systemctlCalls) != 1 || f.systemctlCalls[0][1] != "start" {
		t.Fatalf("systemctl calls = %v, want no automatic reverse stop", f.systemctlCalls)
	}
}

func TestSetRunningRechecksContextBeforeCommand(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	ctx, cancel := context.WithCancel(context.Background())
	f.stateHook = cancel
	_, err := client.SetRunning(ctx, true)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusGatewayTimeout {
		t.Fatalf("cancelled err = %v, want 504", err)
	}
	if len(f.systemctlCalls) != 0 {
		t.Fatalf("cancelled request executed systemctl: %v", f.systemctlCalls)
	}
}

func TestListAllSectionsParsesRealOutput(t *testing.T) {
	// 真实 --list-all 输出格式：区域头行、多个分段、富规则分段后跟制表缩进条目。
	output := "public (default, active)\n" +
		"  target: default\n" +
		"  ingress-priority: 0\n" +
		"  egress-priority: 0\n" +
		"  icmp-block-inversion: no\n" +
		"  interfaces:\n" +
		"  sources: 10.0.0.0/8\n" +
		"  services: ssh\n" +
		"  ports: 80/tcp 443/tcp\n" +
		"  protocols:\n" +
		"  forward: yes\n" +
		"  masquerade: no\n" +
		"  forward-ports: port=80:proto=tcp:toport=8080:toaddr=\n" +
		"  source-ports:\n" +
		"  icmp-blocks:\n" +
		"  rich rules: \n" +
		"\trule family=\"ipv4\" source address=\"192.0.2.0/24\" accept\n" +
		"\trule family=\"ipv4\" source address=\"192.0.3.0/24\" reject\n"
	sections := listAllSections(output)
	if got := sections["ports"]; got != "80/tcp 443/tcp" {
		t.Fatalf("ports section = %q, want both tokens", got)
	}
	wantRich := "rule family=\"ipv4\" source address=\"192.0.2.0/24\" accept\n" +
		"rule family=\"ipv4\" source address=\"192.0.3.0/24\" reject"
	if got := sections["rich rules"]; got != wantRich {
		t.Fatalf("rich rules section = %q, want tab-indented entries joined", got)
	}
	if got := sections["forward-ports"]; got != "port=80:proto=tcp:toport=8080:toaddr=" {
		t.Fatalf("forward-ports section = %q", got)
	}
	if got := sections["services"]; got != "ssh" {
		t.Fatalf("services section = %q", got)
	}
	if _, ok := sections["interfaces"]; !ok {
		t.Fatal("empty section missing")
	}
	if _, ok := sections["public (default, active)"]; ok {
		t.Fatal("zone header treated as a section")
	}
	if _, ok := sections["sources"]; !ok {
		t.Fatal("sources section missing")
	}
}

func TestDetectStateOnlyProbesState(t *testing.T) {
	client, f := runningFake(t)
	state, err := client.DetectState(context.Background())
	if err != nil || state != types.FirewallStateRunning {
		t.Fatalf("detect = %q, %v; want running", state, err)
	}
	if len(f.calls) != 1 || f.calls[0][0] != "--state" {
		t.Fatalf("calls = %v, want only --state", f.calls)
	}
}

func TestDetectStateExportedStoppedViaSystemd(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	f.systemdView = "LoadState=loaded\nActiveState=inactive\nSubState=dead\n"
	state, err := client.DetectState(context.Background())
	if err != nil || state != types.FirewallStateStopped {
		t.Fatalf("detect = %q, %v; want stopped", state, err)
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v, want no firewall-cmd invocation", f.calls)
	}
}

func TestDetectStateExpiredContextDoesNotRun(t *testing.T) {
	client, f := runningFake(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := client.DetectState(ctx); err == nil {
		t.Fatal("expired context: want error")
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls = %v, want no command executed", f.calls)
	}
}

func TestSetRunningConfirmSkipsReadbackAndReturnsStateOnly(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	status, err := client.SetRunningConfirm(context.Background(), true)
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if status.State != types.FirewallStateRunning || len(status.Zones) != 0 || len(status.Rules) != 0 {
		t.Fatalf("status = %+v, want running with empty zones and rules", status)
	}
	if len(f.systemctlCalls) != 1 || f.systemctlCalls[0][1] != "start" {
		t.Fatalf("systemctl calls = %v, want one start", f.systemctlCalls)
	}
	// 仅确认模式不读取区域与规则：没有 --get-zones/--get-default-zone/--list-* 调用。
	for _, call := range f.calls {
		for _, arg := range call {
			if arg == "--get-zones" || arg == "--get-default-zone" ||
				strings.HasPrefix(arg, "--list-") {
				t.Fatalf("confirm mode read %q: %v", arg, f.calls)
			}
		}
	}
}

func TestSetRunningConfirmIsIdempotent(t *testing.T) {
	client, f := runningFake(t)
	status, err := client.SetRunningConfirm(context.Background(), true)
	if err != nil || status.State != types.FirewallStateRunning {
		t.Fatalf("already running: %v %v", status, err)
	}
	f.notRunning = true
	status, err = client.SetRunningConfirm(context.Background(), false)
	if err != nil || status.State != types.FirewallStateStopped {
		t.Fatalf("already stopped: %v %v", status, err)
	}
	if len(f.systemctlCalls) != 0 {
		t.Fatalf("confirm target executed systemctl: %v", f.systemctlCalls)
	}
	// 目标一致时只做状态前置探测，不读取区域与规则。
	for _, call := range f.calls {
		for _, arg := range call {
			if arg == "--get-zones" || arg == "--get-default-zone" ||
				strings.HasPrefix(arg, "--list-") {
				t.Fatalf("confirm target read %q: %v", arg, f.calls)
			}
		}
	}
}

func TestSetRunningConfirmMismatchAndCommandFailure(t *testing.T) {
	client, f := runningFake(t)
	f.notRunning = true
	f.systemctlKeepState = true
	status, err := client.SetRunningConfirm(context.Background(), true)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway || !strings.Contains(apiErr.Message, "最终状态") {
		t.Fatalf("mismatch err = %v, want final-state error", err)
	}
	if status.State != types.FirewallStateStopped {
		t.Fatalf("status = %+v, want observed stopped state", status)
	}
	if len(f.systemctlCalls) != 1 || f.systemctlCalls[0][1] != "start" {
		t.Fatalf("systemctl calls = %v, want no automatic reverse stop", f.systemctlCalls)
	}

	client, f = runningFake(t)
	f.notRunning = true
	f.systemctlFail = func(args []string) error { return errors.New("systemctl: simulated failure") }
	_, err = client.SetRunningConfirm(context.Background(), true)
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusBadGateway || !strings.Contains(apiErr.Message, "状态不确定") {
		t.Fatalf("failure err = %v, want 502 with uncertain state", err)
	}
}
