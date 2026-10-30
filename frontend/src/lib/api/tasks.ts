import { apiFetch } from "./client";
import type { Task, TerminalSession } from "../types/task";

export async function listTasks(
  nodeId: string,
  signal?: AbortSignal,
): Promise<Task[]> {
  return apiFetch<Task[]>(`/api/nodes/${encodeURIComponent(nodeId)}/tasks`, {
    signal,
  });
}

export async function listTerminalSessions(
  nodeId: string,
  signal?: AbortSignal,
): Promise<TerminalSession[]> {
  return apiFetch<TerminalSession[]>(
    `/api/nodes/${encodeURIComponent(nodeId)}/terminal/sessions`,
    { signal },
  );
}

// offset 传入已读取的日志长度，服务端只返回新增部分，用于任务日志的增量轮询。
export async function getTask(
  nodeId: string,
  taskId: string,
  offset = 0,
  signal?: AbortSignal,
): Promise<Task> {
  return apiFetch<Task>(
    `/api/nodes/${encodeURIComponent(nodeId)}/tasks/${encodeURIComponent(taskId)}?offset=${offset}`,
    { signal },
  );
}

export async function failStaleTask(
  nodeId: string,
  taskId: string,
): Promise<Task> {
  return apiFetch<Task>(
    `/api/nodes/${encodeURIComponent(nodeId)}/tasks/${encodeURIComponent(taskId)}/fail-stale`,
    { method: "POST", body: {} },
  );
}
