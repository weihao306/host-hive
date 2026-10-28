import { apiFetch } from "./client";
import type { Node } from "../types/node";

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
