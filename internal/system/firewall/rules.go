// 本文件约束 firewalld 规则的输入、命令表示和可管理的规则范围。
package firewall

import (
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"

	"host-hive/pkg/types"
)

var zoneName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,63}$`)
var sourceRule = regexp.MustCompile(`^rule family="(ipv4|ipv6)" source address="([^"]+)" (accept|drop|reject)$`)
var portNumber = regexp.MustCompile(`^[0-9]{1,5}$`)

func ValidZone(zone string) bool { return zoneName.MatchString(zone) }

// normalizePort 校验端口或端口范围并归一化：去前导零、校验 1–65535 与范围方向；
// allowRange 为 false 时（转发规则的端口与目标端口）拒绝范围写法。
func normalizePort(value string, allowRange bool) (string, error) {
	first, last, isRange := strings.Cut(strings.TrimSpace(value), "-")
	start, _ := strconv.Atoi(first)
	end, _ := strconv.Atoi(last)
	if !portNumber.MatchString(first) || start < 1 || start > 65535 ||
		(isRange && (!allowRange || !portNumber.MatchString(last) || end < start || end > 65535)) {
		return "", fmt.Errorf("端口必须为 1–65535；仅入站端口规则支持范围（如 8000-8010）")
	}
	if !isRange || start == end {
		return strconv.Itoa(start), nil
	}
	return fmt.Sprintf("%d-%d", start, end), nil
}

func normalizeForwardPort(value, field string) (string, error) {
	if strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("请填写%s", field)
	}
	port, err := normalizePort(value, false)
	if err != nil {
		return "", fmt.Errorf("%s必须为 1–65535 的单个端口", field)
	}
	return port, nil
}

// NormalizeChange 校验并归一化一次防火墙变更：zone 允许留空（表示默认区域），
// 否则必须是合法的 firewalld 区域名；操作只允许 add/remove；规则按类型校验并
// 归一化（端口去前导零、CIDR 取掩码形式、地址去多余空白）。返回的变更只用于
// 本进程内的后续调用，不回写调用方。
func NormalizeChange(change types.FirewallChange) (types.FirewallChange, error) {
	if change.Zone != "" && !ValidZone(change.Zone) {
		return change, fmt.Errorf("区域名称无效")
	}
	if change.Operation != types.FirewallOperationAdd && change.Operation != types.FirewallOperationRemove {
		return change, fmt.Errorf("操作必须为 add 或 remove")
	}
	rule, err := normalizeRule(change.Rule)
	change.Rule = rule
	return change, err
}

func normalizeRule(rule types.FirewallRuleSpec) (types.FirewallRuleSpec, error) {
	switch rule.Kind {
	case types.FirewallRuleSources:
		if rule.Port != "" || rule.Protocol != "" || rule.ToPort != "" || rule.ToAddress != "" {
			return rule, fmt.Errorf("IP 规则不能指定端口或转发目标")
		}
		if rule.Action != types.FirewallActionAccept && rule.Action != types.FirewallActionDrop && rule.Action != types.FirewallActionReject {
			return rule, fmt.Errorf("请选择允许、丢弃或拒绝")
		}
		value := strings.TrimSpace(rule.Source)
		if addr, err := netip.ParseAddr(value); err == nil && addr.Zone() == "" && !addr.Is4In6() {
			rule.Source = addr.String()
		} else if prefix, err := netip.ParsePrefix(value); err == nil && !prefix.Addr().Is4In6() {
			prefix = prefix.Masked()
			rule.Source = prefix.String()
			if prefix.Bits() == prefix.Addr().BitLen() {
				rule.Source = prefix.Addr().String()
			}
		} else {
			return rule, fmt.Errorf("请输入有效的 IPv4、IPv6 地址或 CIDR")
		}
	case types.FirewallRulePorts, types.FirewallRuleForwards:
		if rule.Source != "" || rule.Action != "" || (rule.Kind == types.FirewallRulePorts && (rule.ToPort != "" || rule.ToAddress != "")) {
			return rule, fmt.Errorf("规则包含不适用的字段")
		}
		if rule.Protocol != types.FirewallProtocolTCP && rule.Protocol != types.FirewallProtocolUDP {
			return rule, fmt.Errorf("协议必须为 TCP 或 UDP")
		}
		var err error
		if rule.Kind == types.FirewallRulePorts {
			rule.Port, err = normalizePort(rule.Port, true)
			return rule, err
		}
		rule.Port, err = normalizeForwardPort(rule.Port, "入口端口")
		if err != nil {
			return rule, err
		}
		rule.ToPort, err = normalizeForwardPort(rule.ToPort, "目标端口")
		if err != nil {
			return rule, err
		}
		rule.ToAddress = strings.TrimSpace(rule.ToAddress)
		if rule.ToAddress != "" {
			addr, err := netip.ParseAddr(rule.ToAddress)
			if err != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsMulticast() {
				return rule, fmt.Errorf("转发目标必须为有效的 IPv4 单播地址；本机转发请留空")
			}
			rule.ToAddress = addr.String()
		}
	default:
		return rule, fmt.Errorf("未知规则类型")
	}
	return rule, nil
}

func ruleArgument(rule types.FirewallRuleSpec) (option, value string) {
	switch rule.Kind {
	case types.FirewallRulePorts:
		return "port", rule.Port + "/" + rule.Protocol
	case types.FirewallRuleSources:
		family := "ipv4"
		if strings.Contains(rule.Source, ":") {
			family = "ipv6"
		}
		return "rich-rule", fmt.Sprintf(`rule family="%s" source address="%s" %s`, family, rule.Source, rule.Action)
	default:
		value = "port=" + rule.Port + ":proto=" + rule.Protocol + ":toport=" + rule.ToPort
		if rule.ToAddress != "" {
			value += ":toaddr=" + rule.ToAddress
		}
		return "forward-port", value
	}
}

// rawEntries 把某一类规则列表输出拆成原始条目：端口与转发规则以空白分隔，
// rich rule 一行一条。无法归一化的条目由调用方跳过。
func rawEntries(kind, output string) []string {
	if kind == types.FirewallRuleSources {
		lines := strings.Split(output, "\n")
		entries := make([]string, 0, len(lines))
		for _, line := range lines {
			if line = strings.TrimSpace(line); line != "" {
				entries = append(entries, line)
			}
		}
		return entries
	}
	return strings.Fields(output)
}

// parseRules 解析某一类规则的列表输出，返回归一化规则到原始条目的映射；
// 无法解析或无法归一化的条目（例如带高级选项的 rich rule）被跳过，
// 永远不会成为删除候选。
func parseRules(kind, output string) map[types.FirewallRuleSpec][]string {
	rules := make(map[types.FirewallRuleSpec][]string)
	for _, entry := range rawEntries(kind, output) {
		rule := types.FirewallRuleSpec{Kind: kind}
		switch kind {
		case types.FirewallRulePorts:
			rule.Port, rule.Protocol, _ = strings.Cut(entry, "/")
		case types.FirewallRuleSources:
			match := sourceRule.FindStringSubmatch(entry)
			if match == nil || (match[1] == "ipv6") != strings.Contains(match[2], ":") {
				continue
			}
			rule.Source, rule.Action = match[2], match[3]
		case types.FirewallRuleForwards:
			fields := strings.Split(entry, ":")
			if len(fields) != 3 && len(fields) != 4 {
				continue
			}
			for _, field := range fields {
				key, value, _ := strings.Cut(field, "=")
				switch key {
				case "port":
					rule.Port = value
				case "proto":
					rule.Protocol = value
				case "toport":
					rule.ToPort = value
				case "toaddr":
					rule.ToAddress = value
				}
			}
		}
		normalized, err := normalizeRule(rule)
		if err == nil {
			rules[normalized] = append(rules[normalized], entry)
		}
	}
	return rules
}
