import { apiFetch } from "./client";
import type { FirewallChange, FirewallStateChange, FirewallStatus } from "../types/firewall";

// GET /api/nodes/:id/firewall?view=state：只回报最新状态观测（含观测时间与
// 是否过期），不读取区域与规则。需要 Agent 的 firewall-view 能力；旧版 Agent
// 返回 503，调用方按能力标识改走旧契约。fresh 为 true 时追加 fresh=1：实时
// 核验节点状态、绕过观测缓存（启停结果待核对后的重新核对），需要 Agent 的
// firewall-state-fresh 能力，旧版 Agent 返回 503。
export function getFirewallState(
  nodeId: string,
  signal?: AbortSignal,
  fresh = false,
): Promise<FirewallStatus> {
  return apiFetch<FirewallStatus>(
    `/api/nodes/${encodeURIComponent(nodeId)}/firewall?view=state${fresh ? "&fresh=1" : ""}`,
    { signal },
  );
}

// GET /api/nodes/:id/firewall?view=rules：实时读取区域与规则；zone 留空表示
// 使用节点默认区域。需要 Agent 的 firewall-view 能力。
export function getFirewallRules(
  nodeId: string,
  zone = "",
  signal?: AbortSignal,
): Promise<FirewallStatus> {
  const query = zone === "" ? "?view=rules" : `?view=rules&zone=${encodeURIComponent(zone)}`;
  return apiFetch<FirewallStatus>(
    `/api/nodes/${encodeURIComponent(nodeId)}/firewall${query}`,
    { signal },
  );
}

// GET /api/nodes/:id/firewall：旧契约，完整状态（状态 + 区域 + 规则）。
// zone 留空表示使用节点默认区域。仅用于不具备 firewall-view 能力的旧版 Agent。
export function getFirewallStatus(
  nodeId: string,
  zone = "",
  signal?: AbortSignal,
): Promise<FirewallStatus> {
  const query = zone === "" ? "" : `?zone=${encodeURIComponent(zone)}`;
  return apiFetch<FirewallStatus>(
    `/api/nodes/${encodeURIComponent(nodeId)}/firewall${query}`,
    { signal },
  );
}

// PUT /api/nodes/:id/firewall：zone 必填，响应携带变更后的真实状态。
export function updateFirewallRule(
  nodeId: string,
  change: FirewallChange,
  signal?: AbortSignal,
): Promise<FirewallStatus> {
  return apiFetch<FirewallStatus>(
    `/api/nodes/${encodeURIComponent(nodeId)}/firewall`,
    { method: "PUT", body: change, signal },
  );
}

// PUT /api/nodes/:id/firewall/state：running 必须明确为 true 或 false。
// 响应为仅确认状态（只带 state）：区域与规则由调用方另行加载。
export function setFirewallRunning(
  nodeId: string,
  running: boolean,
  signal?: AbortSignal,
): Promise<FirewallStatus> {
  const change: FirewallStateChange = { running };
  return apiFetch<FirewallStatus>(
    `/api/nodes/${encodeURIComponent(nodeId)}/firewall/state`,
    { method: "PUT", body: change, signal },
  );
}