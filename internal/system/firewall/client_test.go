package firewall

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os/exec"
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
	missing       bool // 未安装：命令不存在
	notRunning    bool // 已安装但未运行
	mergeAdjacent bool // 添加端口时合并相邻/重叠范围
	zones         []string
	defaultZone   string
	rules         map[string][]string
	fail          func(args []string) error
	calls         [][]string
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

func newTestClient(f *fakeFirewalld) *Client {
	return &Client{run: f.run}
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
		if listOptionFor(args) != "" {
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

func TestStatusUnavailableWhenNotInstalled(t *testing.T) {
	f := newFake(nil, "")
	f.missing = true
	status, err := newTestClient(f).Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if status.State != types.FirewallStateUnavailable || len(status.Rules) != 0 {
		t.Fatalf("status = %+v, want unavailable with no rules", status)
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
