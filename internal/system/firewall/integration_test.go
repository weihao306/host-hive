package firewall

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"host-hive/pkg/types"
)

// 集成测试针对真实的 firewalld（firewall-cmd）运行，验证解析与读改写行为
// 与真实输出格式一致（例如 --list-forward-ports 对本机转发发出的空 toaddr=
// 字段、--list-rich-rules 的引号格式）。默认跳过；只有在一次性容器里
// 设置 HOST_HIVE_FIREWALL_INTEGRATION=1 并运行 firewalld 时才执行：
//
//	docker run --privileged --tmpfs /run -v /sys/fs/cgroup:/sys/fs/cgroup:rw \
//	  --cgroupns=host almalinux:10 /sbin/init
//	dnf install -y firewalld && systemctl start firewalld
//	go test -c -o firewall.test ./internal/system/firewall/
//	docker cp firewall.test <容器>:/tmp/ && docker exec -e HOST_HIVE_FIREWALL_INTEGRATION=1 <容器> /tmp/firewall.test -test.run Integration
//
// 测试结束后清理本测试添加的全部规则，不触碰 firewalld 的其他状态。
func requireIntegration(t *testing.T) {
	t.Helper()
	if os.Getenv("HOST_HIVE_FIREWALL_INTEGRATION") != "1" {
		t.Skip("set HOST_HIVE_FIREWALL_INTEGRATION=1 with a running firewalld to run the integration test")
	}
}

func TestIntegrationRealFirewalld(t *testing.T) {
	requireIntegration(t)
	client := NewClient()

	// 基线：firewalld 正在运行，默认区域可读。
	base, err := client.Status(context.Background(), "")
	if err != nil {
		t.Fatalf("status: %v", err)
	}
	if base.State != types.FirewallStateRunning {
		t.Fatalf("state = %q, want running", base.State)
	}
	if base.DefaultZone == "" {
		t.Fatal("default zone is empty")
	}
	zone := base.DefaultZone
	added := map[string]types.FirewallRuleSpec{}
	cleanup := func() {
		for _, rule := range added {
			if _, err := client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationRemove, Rule: rule}); err != nil {
				t.Errorf("cleanup rule %+v: %v", rule, err)
			}
		}
	}
	t.Cleanup(cleanup)

	// 端口规则：写入运行时与持久两层，状态回读带 runtime/permanent 标记。
	portRule := types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "18080", Protocol: types.FirewallProtocolTCP}
	status, err := client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationAdd, Rule: portRule})
	if err != nil {
		t.Fatalf("add port: %v", err)
	}
	added["port"] = portRule
	rule := findRule(status.Rules, portRule)
	if !rule.Runtime || !rule.Permanent {
		t.Fatalf("port rule = %+v, want runtime and permanent", rule)
	}

	// 幂等：重复添加不报错。
	if _, err := client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationAdd, Rule: portRule}); err != nil {
		t.Fatalf("add port twice: %v", err)
	}

	// IP 允许规则：真实 --list-rich-rules 输出为带引号的完整规则文本。
	sourceRule := types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.99.0.0/24", Action: types.FirewallActionAccept}
	status, err = client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationAdd, Rule: sourceRule})
	if err != nil {
		t.Fatalf("add source: %v", err)
	}
	added["source"] = sourceRule
	rule = findRule(status.Rules, sourceRule)
	if !rule.Runtime || !rule.Permanent {
		t.Fatalf("source rule = %+v, want runtime and permanent", rule)
	}

	// 端口转发：真实 --list-forward-ports 对本机转发输出空的 toaddr= 字段，
	// 解析必须得到 ToAddress 为空的规则，且移除时使用原始条目文本。
	forwardRule := types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "18081", Protocol: types.FirewallProtocolTCP, ToPort: "18082"}
	status, err = client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationAdd, Rule: forwardRule})
	if err != nil {
		t.Fatalf("add forward: %v", err)
	}
	added["forward"] = forwardRule
	rule = findRule(status.Rules, forwardRule)
	if rule.ToAddress != "" {
		t.Fatalf("forward rule = %+v, want an empty ToAddress for local forwarding", rule)
	}
	if !rule.Runtime || !rule.Permanent {
		t.Fatalf("forward rule = %+v, want runtime and permanent", rule)
	}

	// 移除：三种规则都能按状态回读的条目移除，移除后状态中消失。
	for name, rule := range added {
		status, err := client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationRemove, Rule: rule})
		if err != nil {
			t.Fatalf("remove %s: %v", name, err)
		}
		if found := findRule(status.Rules, rule); found != nil {
			t.Fatalf("%s rule still present after removal: %+v", name, found)
		}
		delete(added, name)
	}

	// 移除不存在的规则：422，说明无需移除。
	missing := types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "19999", Protocol: types.FirewallProtocolUDP}
	_, err = client.Apply(context.Background(), types.FirewallChange{Zone: zone, Operation: types.FirewallOperationRemove, Rule: missing})
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Code != http.StatusUnprocessableEntity {
		t.Fatalf("remove missing rule err = %v, want 422", err)
	}
}

// findRule 在规则列表里找到与 spec 相同的一条，找不到返回 nil。
func findRule(rules []types.FirewallRule, spec types.FirewallRuleSpec) *types.FirewallRule {
	for i := range rules {
		if rules[i].FirewallRuleSpec == spec {
			return &rules[i]
		}
	}
	return nil
}
