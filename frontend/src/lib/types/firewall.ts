// 与 pkg/types/firewall.go 的 JSON 字段保持一致。

export type FirewallRuleKind = "ports" | "sources" | "forwards";
export type FirewallOperation = "add" | "remove";
export type FirewallProtocol = "tcp" | "udp";
export type FirewallAction = "accept" | "drop" | "reject";
export type FirewallState = "running" | "stopped" | "unavailable";

export interface FirewallRuleSpec {
  kind: FirewallRuleKind;
  port?: string;
  protocol?: FirewallProtocol;
  source?: string;
  action?: FirewallAction;
  to_port?: string;
  to_address?: string;
}

export interface FirewallRule extends FirewallRuleSpec {
  runtime: boolean;
  permanent: boolean;
}

export interface FirewallStatus {
  state: FirewallState;
  default_zone?: string;
  zone?: string;
  zones: string[];
  rules: FirewallRule[];
}

export interface FirewallChange {
  zone: string;
  operation: FirewallOperation;
  rule: FirewallRuleSpec;
}