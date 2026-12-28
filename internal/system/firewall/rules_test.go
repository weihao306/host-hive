package firewall

import (
	"strings"
	"testing"

	"host-hive/pkg/types"
)

func TestValidZone(t *testing.T) {
	for _, zone := range []string{"public", "home", "drop", "work_station", "internal-1", "A1"} {
		if !ValidZone(zone) {
			t.Errorf("ValidZone(%q) = false, want true", zone)
		}
	}
	for _, zone := range []string{"", " ", "-public", "../etc", "a b", "zone;rm", "public\n", strings.Repeat("z", 65)} {
		if ValidZone(zone) {
			t.Errorf("ValidZone(%q) = true, want false", zone)
		}
	}
}

func TestNormalizeChangePorts(t *testing.T) {
	change := types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "0080", Protocol: types.FirewallProtocolTCP,
	}}
	normalized, err := NormalizeChange(change)
	if err != nil {
		t.Fatalf("normalize ports: %v", err)
	}
	if normalized.Rule.Port != "80" {
		t.Fatalf("port = %q, want 80 (leading zeros removed)", normalized.Rule.Port)
	}

	// 空 zone 表示默认区域，操作与规则照常校验。
	normalized, err = NormalizeChange(types.FirewallChange{Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRulePorts, Port: "8000-8010", Protocol: types.FirewallProtocolUDP,
	}})
	if err != nil {
		t.Fatalf("normalize empty zone: %v", err)
	}
	if normalized.Zone != "" || normalized.Rule.Port != "8000-8010" {
		t.Fatalf("normalized = %+v, want empty zone and preserved range", normalized)
	}
}

func TestNormalizeChangeInvalid(t *testing.T) {
	cases := []struct {
		name   string
		change types.FirewallChange
	}{
		{"bad zone", types.FirewallChange{Zone: "../etc", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: "tcp"}}},
		{"bad operation", types.FirewallChange{Zone: "public", Operation: "reload", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: "tcp"}}},
		{"unknown kind", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: "services", Port: "80"}}},
		{"port zero", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "0", Protocol: "tcp"}}},
		{"port too large", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "65536", Protocol: "tcp"}}},
		{"port not numeric", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "http", Protocol: "tcp"}}},
		{"reversed range", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "8010-8000", Protocol: "tcp"}}},
		{"protocol required", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80"}}},
		{"protocol icmp", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: "icmp"}}},
		{"ports with forward fields", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: "tcp", ToPort: "8080"}}},
		{"sources with port", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.0.0.0/8", Action: "accept", Port: "80"}}},
		{"sources without action", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.0.0.0/8"}}},
		{"bad sources action", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.0.0.0/8", Action: "block"}}},
		{"bad source address", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "999.1.1.1", Action: "accept"}}},
		{"forward range port", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80-90", Protocol: "tcp", ToPort: "8080"}}},
		{"forward bad toaddr", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: "tcp", ToPort: "8080", ToAddress: "192.168.1.256"}}},
		{"forward ipv6 toaddr", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: "tcp", ToPort: "8080", ToAddress: "fd00::1"}}},
		{"forward multicast toaddr", types.FirewallChange{Zone: "public", Operation: "add", Rule: types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: "tcp", ToPort: "8080", ToAddress: "224.0.0.1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := NormalizeChange(tc.change); err == nil {
				t.Fatalf("NormalizeChange(%+v) = nil error, want validation error", tc.change)
			}
		})
	}
}

func TestNormalizeSourceAddresses(t *testing.T) {
	cases := []struct{ in, want string }{
		{" 10.0.0.8 ", "10.0.0.8"},
		{"10.0.0.0/8", "10.0.0.0/8"},
		{"192.168.1.7/24", "192.168.1.0/24"}, // CIDR 取掩码形式
		{"10.0.0.1/32", "10.0.0.1"},          // 主机位前缀收敛为单地址
		{"fe80::1", "fe80::1"},
		{"fd00::/64", "fd00::/64"},
	}
	for _, tc := range cases {
		normalized, err := NormalizeChange(types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
			Kind: types.FirewallRuleSources, Source: tc.in, Action: types.FirewallActionAccept,
		}})
		if err != nil {
			t.Fatalf("normalize %q: %v", tc.in, err)
		}
		if normalized.Rule.Source != tc.want {
			t.Fatalf("source %q normalized to %q, want %q", tc.in, normalized.Rule.Source, tc.want)
		}
	}
}

func TestNormalizeForwardPortErrors(t *testing.T) {
	cases := []struct {
		name, port, target, want string
	}{
		{"empty ingress", "", "443", "请填写入口端口"},
		{"blank ingress", " \t", "443", "请填写入口端口"},
		{"ingress range", "80-90", "443", "入口端口必须为 1–65535 的单个端口"},
		{"ingress above limit", "65536", "443", "入口端口必须为 1–65535 的单个端口"},
		{"nonnumeric ingress", "http", "443", "入口端口必须为 1–65535 的单个端口"},
		{"empty target", "8443", "", "请填写目标端口"},
		{"blank target", "8443", " \t", "请填写目标端口"},
		{"target range", "8443", "80-90", "目标端口必须为 1–65535 的单个端口"},
		{"target below limit", "8443", "0", "目标端口必须为 1–65535 的单个端口"},
		{"nonnumeric target", "8443", "https", "目标端口必须为 1–65535 的单个端口"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := NormalizeChange(types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
				Kind: types.FirewallRuleForwards, Port: tc.port, Protocol: types.FirewallProtocolTCP, ToPort: tc.target,
			}})
			if err == nil || err.Error() != tc.want {
				t.Fatalf("NormalizeChange error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNormalizeForwardAddress(t *testing.T) {
	normalized, err := NormalizeChange(types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRuleForwards, Port: " 080 ", Protocol: types.FirewallProtocolTCP, ToPort: " 08080 ", ToAddress: " 192.168.1.5 ",
	}})
	if err != nil {
		t.Fatalf("normalize forward: %v", err)
	}
	if normalized.Rule.Port != "80" || normalized.Rule.ToPort != "8080" || normalized.Rule.ToAddress != "192.168.1.5" {
		t.Fatalf("normalized = %+v, want trimmed and normalized fields", normalized.Rule)
	}
	// 本机转发：目标地址留空合法。
	normalized, err = NormalizeChange(types.FirewallChange{Zone: "public", Operation: types.FirewallOperationAdd, Rule: types.FirewallRuleSpec{
		Kind: types.FirewallRuleForwards, Port: "80", Protocol: types.FirewallProtocolUDP, ToPort: "5353",
	}})
	if err != nil || normalized.Rule.ToAddress != "" {
		t.Fatalf("normalize local forward: %+v err=%v", normalized, err)
	}
}

func TestParseRulesPorts(t *testing.T) {
	rules := parseRules(types.FirewallRulePorts, "80/tcp\n443/tcp 8000-8010/udp\n")
	if len(rules) != 3 {
		t.Fatalf("parsed %d port rules, want 3: %v", len(rules), rules)
	}
	want := types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP}
	if _, ok := rules[want]; !ok {
		t.Fatalf("missing 80/tcp among %v", rules)
	}
}

func TestParseRulesSourcesSkipsAdvanced(t *testing.T) {
	output := strings.Join([]string{
		`rule family="ipv4" source address="10.0.0.0/8" accept`,
		`rule family="ipv4" source address="10.0.0.0/8" log accept`,              // 高级选项：跳过，不作为删除候选
		`rule family="ipv4" source address="10.0.0.0/8" limit value="10" accept`, // 高级选项：跳过
		`rule family="ipv6" source address="fe80::1" drop`,
		`garbage`,
	}, "\n")
	rules := parseRules(types.FirewallRuleSources, output)
	if len(rules) != 2 {
		t.Fatalf("parsed %d source rules, want 2: %v", len(rules), rules)
	}
	if _, ok := rules[types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.0.0.0/8", Action: types.FirewallActionAccept}]; !ok {
		t.Fatalf("missing plain accept rule among %v", rules)
	}
}

func TestParseRulesForwardsEmptyToAddr(t *testing.T) {
	// firewall-cmd --list-forward-ports 对本机转出发出空的 toaddr= 字段。
	output := strings.Join([]string{
		"port=80:proto=tcp:toport=8080:toaddr=",
		"port=443:proto=tcp:toport=8443:toaddr=192.168.1.5",
		"port=80:proto=tcp:toport=8080",
		"port=80:proto=tcp", // 字段不完整：跳过
		"garbage",           // 无法解析：跳过
	}, "\n")
	rules := parseRules(types.FirewallRuleForwards, output)
	local := types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: types.FirewallProtocolTCP, ToPort: "8080"}
	remote := types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "443", Protocol: types.FirewallProtocolTCP, ToPort: "8443", ToAddress: "192.168.1.5"}
	if _, ok := rules[local]; !ok {
		t.Fatalf("missing local forward with empty toaddr among %v", rules)
	}
	if _, ok := rules[remote]; !ok {
		t.Fatalf("missing remote forward among %v", rules)
	}
	if len(rules) != 2 {
		t.Fatalf("parsed %d forward rules, want 2: %v", len(rules), rules)
	}
}

func TestRuleArgument(t *testing.T) {
	option, value := ruleArgument(types.FirewallRuleSpec{Kind: types.FirewallRulePorts, Port: "80", Protocol: types.FirewallProtocolTCP})
	if option != "port" || value != "80/tcp" {
		t.Fatalf("ports argument = %s %q", option, value)
	}
	option, value = ruleArgument(types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "10.0.0.0/8", Action: types.FirewallActionDrop})
	if option != "rich-rule" || value != `rule family="ipv4" source address="10.0.0.0/8" drop` {
		t.Fatalf("sources argument = %s %q", option, value)
	}
	option, value = ruleArgument(types.FirewallRuleSpec{Kind: types.FirewallRuleSources, Source: "fe80::1", Action: types.FirewallActionReject})
	if option != "rich-rule" || !strings.Contains(value, `family="ipv6"`) {
		t.Fatalf("ipv6 sources argument = %s %q", option, value)
	}
	option, value = ruleArgument(types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: types.FirewallProtocolTCP, ToPort: "8080"})
	if option != "forward-port" || value != "port=80:proto=tcp:toport=8080" {
		t.Fatalf("forward argument = %s %q", option, value)
	}
	option, value = ruleArgument(types.FirewallRuleSpec{Kind: types.FirewallRuleForwards, Port: "80", Protocol: types.FirewallProtocolUDP, ToPort: "5353", ToAddress: "192.168.1.5"})
	if option != "forward-port" || value != "port=80:proto=udp:toport=5353:toaddr=192.168.1.5" {
		t.Fatalf("forward argument with toaddr = %s %q", option, value)
	}
}
