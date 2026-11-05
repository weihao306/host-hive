import { apiFetch } from "./client";
import type {
  Website,
  WebsiteCachePurgeResult,
  WebsiteConfig,
  WebsiteInput,
} from "../types/website";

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

// 读取站点当前的 Nginx 配置内容；本机节点返回配置文件的实际内容，
// Agent 节点返回控制中心保存的期望内容。
export async function getWebsiteConfig(
  nodeId: string,
  websiteId: string,
  signal?: AbortSignal,
): Promise<WebsiteConfig> {
  return apiFetch<WebsiteConfig>(
    `${base(nodeId)}/${encodeURIComponent(websiteId)}/config`,
    { signal },
  );
}

// 保存站点的 Nginx 配置；content 为空表示恢复按基础配置自动生成。
// 本机节点保存前执行 nginx -t 校验；Agent 节点排队 website.apply 任务。
export async function saveWebsiteConfig(
  nodeId: string,
  websiteId: string,
  content: string,
): Promise<WebsiteConfig> {
  return apiFetch<WebsiteConfig>(
    `${base(nodeId)}/${encodeURIComponent(websiteId)}/config`,
    { method: "PUT", body: { content } },
  );
}

// 清除站点的代理缓存：删除缓存目录内的全部内容，保留目录本身。
// 本机节点同步执行并返回删除的文件数；Agent 节点排队 website.cache_purge 任务并返回 task_id。
export async function purgeWebsiteCache(
  nodeId: string,
  websiteId: string,
): Promise<WebsiteCachePurgeResult> {
  return apiFetch<WebsiteCachePurgeResult>(
    `${base(nodeId)}/${encodeURIComponent(websiteId)}/cache/purge`,
    { method: "POST" },
  );
}
