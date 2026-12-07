import { apiFetch } from "./client";
import type {
  AlertEmail,
  AlertEmailInput,
  AlertEmailSettings,
  AlertEmailTestLog,
  AlertEmailTestStatus,
} from "../types/alertEmail";

function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/alert-emails`;
}

export function getAlertEmailSettings(nodeId: string): Promise<AlertEmailSettings> {
  return apiFetch<AlertEmailSettings>(`${base(nodeId)}/settings`);
}

export function setAlertEmailSettings(nodeId: string, input: AlertEmailSettings): Promise<AlertEmailSettings> {
  return apiFetch<AlertEmailSettings>(`${base(nodeId)}/settings`, { method: "PUT", body: input });
}

export function listAlertEmails(nodeId: string): Promise<{ configs: AlertEmail[] }> {
  return apiFetch<{ configs: AlertEmail[] }>(`${base(nodeId)}`);
}

export function listAlertEmailTests(nodeId: string, id: string, signal?: AbortSignal): Promise<AlertEmailTestLog[]> {
  return apiFetch<AlertEmailTestLog[]>(`${base(nodeId)}/${encodeURIComponent(id)}/tests`, { signal });
}

export function createAlertEmail(nodeId: string, input: AlertEmailInput): Promise<AlertEmail> {
  return apiFetch<AlertEmail>(`${base(nodeId)}`, { method: "POST", body: input });
}

export function updateAlertEmail(nodeId: string, id: string, input: AlertEmailInput): Promise<AlertEmail> {
  return apiFetch<AlertEmail>(`${base(nodeId)}/${encodeURIComponent(id)}`, { method: "PUT", body: input });
}

export function deleteAlertEmail(nodeId: string, id: string): Promise<void> {
  return apiFetch<void>(`${base(nodeId)}/${encodeURIComponent(id)}`, { method: "DELETE" });
}

export function testAlertEmail(nodeId: string, input: AlertEmailInput & { config_id?: string }): Promise<AlertEmailTestStatus> {
  return apiFetch<AlertEmailTestStatus>(`${base(nodeId)}/test`, { method: "POST", body: input });
}
