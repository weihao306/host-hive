import { apiFetch } from "./client";
import type { Task, TerminalSession } from "../types/task";

// 任务列表由服务端分页和筛选，新的任务在前。
export interface TaskListParams {
  page?: number;
  pageSize?: number;
  status?: string;
  query?: string;
  signal?: AbortSignal;
}

export interface TaskListResult {
  tasks: Task[];
  total: number;
  page: number;
  page_size: number;
  // stats 统计节点全部任务的状态分布，不受筛选条件影响。
  stats: { total: number; succeeded: number; failed: number; running: number };
}

export async function listTasks(
  nodeId: string,
  params: TaskListParams = {},
): Promise<TaskListResult> {
  const search = new URLSearchParams();
  if (params.page && params.page > 0) search.set("page", String(params.page));
  if (params.pageSize) search.set("page_size", String(params.pageSize));
  if (params.status) search.set("status", params.status);
  if (params.query) search.set("q", params.query);
  const suffix = search.size > 0 ? `?${search.toString()}` : "";
  return apiFetch<TaskListResult>(
    `/api/nodes/${encodeURIComponent(nodeId)}/tasks${suffix}`,
    { signal: params.signal },
  );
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
