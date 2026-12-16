import { apiFetch } from "./client";
import type {
  Website,
  WebsiteCachePurgeResult,
  WebsiteConfig,
  WebsiteInput,
  WebsiteProxy,
  WebsiteRedirect,
  WebsiteSettings,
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

// 按已保存的网站记录拼装更新载荷：只替换显式传入的规则或设置，
// 其余字段沿用记录值；传 undefined 表示保留该字段的现有内容，
// 避免把其他分区未保存的编辑一起提交。
export function websiteInputFrom(
  site: Website,
  proxies?: WebsiteProxy[],
  redirects?: WebsiteRedirect[],
  settings?: WebsiteSettings,
): WebsiteInput {
  return {
    domain: site.domain,
    aliases: [...(site.aliases ?? [])],
    target_type: site.target_type,
    target: site.target,
    proxy_host: site.proxy_host,
    rewrites: (site.rewrites ?? []).map((item) => ({
      from: item.from,
      to: item.to,
    })),
    proxies,
    redirects,
    settings,
    note: site.note,
    log_enabled: site.log_enabled,
    log_path: site.log_path ?? "",
    enabled: site.enabled,
  };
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
