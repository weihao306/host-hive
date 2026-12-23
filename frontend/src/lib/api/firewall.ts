import { apiFetch } from "./client";
import type { FirewallChange, FirewallStatus } from "../types/firewall";

// GET /api/nodes/:id/firewall：zone 留空表示使用节点默认区域。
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