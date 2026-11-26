import { ApiError, apiFetch } from "./client";
import type {
  MonitoringCleanupResult,
  MonitoringStatus,
  MonitoringTrends,
} from "../types/monitoring";

const RANGES = ["1h", "6h", "24h", "7d"];

function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/monitoring`;
}

// 监控中status: enabled switch, fixed retention policy, sample interval and history coverage.
export async function getMonitoringStatus(
  nodeId: string,
  signal?: AbortSignal,
): Promise<MonitoringStatus> {
  return apiFetch<MonitoringStatus>(`${base(nodeId)}/status`, { signal });
}

// 采集switch: write to the control-plane setting; Agent nodes receive the new state pushed over
// the pull channel so they stop/start appending promptly. Response re-reads full status document.
export async function setMonitoringEnabled(
  nodeId: string,
  enabled: boolean,
): Promise<MonitoringStatus> {
  return apiFetch<MonitoringStatus>(base(nodeId), {
    method: "PUT",
    body: { enabled },
  });
}

function rangeValue(range: string): string {
  if (!RANGES.includes(range)) throw new ApiError(400, "unknown trend range");
  return range;
}

// 趋势查询中interval omitted时server按 range中default (1h/6h/24h raw, 7d hour); page shows the
// returned interval back so displayed point spacing comes from the response, never a client-side assumption.
export async function getMonitoringTrends(
  nodeId: string,
  range: string,
  interval?: "raw" | "hour",
  signal?: AbortSignal,
): Promise<MonitoringTrends> {
  let url = `${base(nodeId)}/trends?range=${encodeURIComponent(rangeValue(range))}`;
  if (interval) url += `&interval=${encodeURIComponent(interval)}`;
  return apiFetch<MonitoringTrends>(url, { signal });
}

// Manual fold/drop cleanup counts, same retention constants as automatic pruning.
export async function cleanupMonitoringHistory(
  nodeId: string,
): Promise<MonitoringCleanupResult> {
  return apiFetch<MonitoringCleanupResult>(`${base(nodeId)}/cleanup`, {
    method: "POST",
  });
}

// CSV export direct link (attachment download via browser).
export function monitoringExportHref(nodeId: string, range: string): string {
  return `${base(nodeId)}/export?range=${encodeURIComponent(rangeValue(range))}&format=csv`;
}
