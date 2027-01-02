import { apiFetch } from "./client";
import type { SSHAccount, SSHKey, SSHLog, SSHLogSummary, SSHSettings, SSHStatus } from "../types/ssh";

export function getSSHStatus(nodeId: string, signal?: AbortSignal): Promise<SSHStatus> {
  return apiFetch<SSHStatus>(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/status`, { signal });
}

export function getSSHSettings(nodeId: string, signal?: AbortSignal): Promise<SSHSettings> {
  return apiFetch<SSHSettings>(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/settings`, { signal });
}

export function getSSHLogSummary(nodeId: string, signal?: AbortSignal): Promise<SSHLogSummary> {
  return apiFetch<SSHLogSummary>(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/log-summary`, { signal });
}

export function getSSHLogs(
  nodeId: string,
  options: { range?: string; result?: string; user?: string; source?: string; limit?: number; offset?: number } = {},
  signal?: AbortSignal,
): Promise<SSHLog[]> {
  const query = new URLSearchParams();
  if (options.range) query.set("range", options.range);
  if (options.result) query.set("result", options.result);
  if (options.user) query.set("user", options.user);
  if (options.source) query.set("source", options.source);
  if (options.limit !== undefined) query.set("limit", String(options.limit));
  if (options.offset !== undefined) query.set("offset", String(options.offset));
  const suffix = query.toString() ? `?${query.toString()}` : "";
  return apiFetch<SSHLog[]>(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/logs${suffix}`, { signal });
}

export function getSSHAccounts(nodeId: string, signal?: AbortSignal): Promise<SSHAccount[]> {
  return apiFetch<SSHAccount[]>(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/accounts`, { signal });
}

export function getSSHAccountKeys(nodeId: string, account: string, signal?: AbortSignal): Promise<SSHKey[]> {
  return apiFetch<SSHKey[]>(
    `/api/nodes/${encodeURIComponent(nodeId)}/ssh/accounts/${encodeURIComponent(account)}/keys`,
    { signal },
  );
}

export function importSSHKey(nodeId: string, account: string, key: string, signal?: AbortSignal): Promise<SSHKey> {
  return apiFetch<SSHKey>(
    `/api/nodes/${encodeURIComponent(nodeId)}/ssh/accounts/${encodeURIComponent(account)}/keys`,
    { method: "POST", body: { key }, signal },
  );
}

export function removeSSHKey(
  nodeId: string,
  account: string,
  index: number,
  signal?: AbortSignal,
): Promise<{ status: string }> {
  return apiFetch<{ status: string }>(
    `/api/nodes/${encodeURIComponent(nodeId)}/ssh/accounts/${encodeURIComponent(account)}/keys`,
    { method: "DELETE", body: { index }, signal },
  );
}

export function startSSHService(nodeId: string, signal?: AbortSignal): Promise<SSHStatus> {
  return apiFetch<SSHStatus>(`/api/nodes/${encodeURIComponent(nodeId)}/ssh/service/start`, {
    method: "POST",
    signal,
  });
}
