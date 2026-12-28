// 与 pkg/types/firewall.go 的 JSON 字段保持一致。

export type FirewallRuleKind = "ports" | "sources" | "forwards";
export type FirewallOperation = "add" | "remove";
export type FirewallProtocol = "tcp" | "udp";
export type FirewallAction = "accept" | "drop" | "reject";
export type FirewallState = "running" | "stopped" | "not_installed" | "unavailable";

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
  // 旧版 Agent 或旧控制中心可能省略；前端必须按 false 处理。
  can_set_running?: boolean;
  // 状态观测时间（RFC3339 UTC）。view=state 回报最近一次观测的时间；
  // 实时读取回报本次读取时间；旧契约省略该字段。
  observed_at?: string;
  // 观测已过期（超过两个采样周期）时为 true：页面显示「待刷新」并有界重查。
  needs_refresh?: boolean;
}

export interface FirewallStateChange {
  running: boolean;
}

export interface FirewallChange {
  zone: string;
  operation: FirewallOperation;
  rule: FirewallRuleSpec;
}