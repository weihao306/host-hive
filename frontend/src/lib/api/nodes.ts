import { apiFetch } from "./client";
import type { Node } from "../types/node";
import type { Task } from "../types/task";

// GET /api/node/metrics 返回节点数组，当前实现的首个元素为本机节点。
export async function getNodeMetrics(signal?: AbortSignal): Promise<Node[]> {
  return apiFetch<Node[]>("/api/node/metrics", { signal });
}

export async function listNodes(signal?: AbortSignal): Promise<Node[]> {
  return apiFetch<Node[]>("/api/nodes", { signal });
}

export async function getNode(id: string, signal?: AbortSignal): Promise<Node> {
  return apiFetch<Node>(`/api/nodes/${encodeURIComponent(id)}`, { signal });
}

export async function setNodeStatus(
  id: string,
  disabled: boolean,
): Promise<void> {
  await apiFetch(`/api/nodes/${encodeURIComponent(id)}/status`, {
    method: "PUT",
    body: { disabled },
  });
}

export async function deleteNode(id: string): Promise<void> {
  await apiFetch(`/api/nodes/${encodeURIComponent(id)}`, { method: "DELETE" });
}

// 本机节点同步执行并返回 message；Agent 节点返回 202 和排队中的 task。
export interface NginxOperationResult {
  message?: string;
  task?: Task;
}

// 通过包管理器安装 Nginx；只安装软件包，不启动服务。
export async function installNginx(id: string): Promise<NginxOperationResult> {
  return apiFetch<NginxOperationResult>(
    `/api/nodes/${encodeURIComponent(id)}/nginx/install`,
    {
      method: "POST",
      body: { method: "package_manager", confirmed: true },
    },
  );
}

// 查询异步安装任务状态；任务不存在时服务端返回 404。
export async function getNginxInstall(
  id: string,
  signal?: AbortSignal,
): Promise<Task> {
  return apiFetch<Task>(`/api/nodes/${encodeURIComponent(id)}/nginx/install`, {
    signal,
  });
}

// 本机节点同步启动并返回 message；Agent 节点返回 202 和排队中的 task。
export async function startNginx(id: string): Promise<NginxOperationResult> {
  return apiFetch<NginxOperationResult>(
    `/api/nodes/${encodeURIComponent(id)}/nginx/start`,
    {
      method: "POST",
      body: { confirmed: true },
    },
  );
}

// Nginx 服务操作：停止、重启、重载和卸载；本机节点同步执行，Agent 节点返回 202 和排队中的 task。
export type NginxServiceOperation = "stop" | "restart" | "reload" | "uninstall";

export async function operateNginx(
  id: string,
  operation: NginxServiceOperation,
): Promise<NginxOperationResult> {
  return apiFetch<NginxOperationResult>(
    `/api/nodes/${encodeURIComponent(id)}/nginx/${operation}`,
    {
      method: "POST",
      body: { confirmed: true },
    },
  );
}
