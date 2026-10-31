import { apiFetch } from "./client";
import type { Website, WebsiteInput } from "../types/website";

function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/websites`;
}

export async function listWebsites(
  nodeId: string,
  signal?: AbortSignal,
): Promise<Website[]> {
  return apiFetch<Website[]>(base(nodeId), { signal });
}

export async function getWebsite(
  nodeId: string,
  websiteId: string,
  signal?: AbortSignal,
): Promise<Website> {
  return apiFetch<Website>(`${base(nodeId)}/${encodeURIComponent(websiteId)}`, {
    signal,
  });
}

export async function createWebsite(
  nodeId: string,
  input: WebsiteInput,
): Promise<Website> {
  return apiFetch<Website>(base(nodeId), { method: "POST", body: input });
}

export async function updateWebsite(
  nodeId: string,
  websiteId: string,
  input: WebsiteInput,
): Promise<Website> {
  return apiFetch<Website>(`${base(nodeId)}/${encodeURIComponent(websiteId)}`, {
    method: "PUT",
    body: input,
  });
}

export async function deleteWebsite(
  nodeId: string,
  websiteId: string,
): Promise<void> {
  await apiFetch(`${base(nodeId)}/${encodeURIComponent(websiteId)}`, {
    method: "DELETE",
  });
}
