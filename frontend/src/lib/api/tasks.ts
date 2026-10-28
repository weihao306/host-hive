import { apiFetch } from "./client";
import type { Task } from "../types/task";

export async function listTasks(
  nodeId: string,
  signal?: AbortSignal,
): Promise<Task[]> {
  return apiFetch<Task[]>(`/api/nodes/${encodeURIComponent(nodeId)}/tasks`, {
    signal,
  });
}

export async function getTask(
  nodeId: string,
  taskId: string,
  signal?: AbortSignal,
): Promise<Task> {
  return apiFetch<Task>(
    `/api/nodes/${encodeURIComponent(nodeId)}/tasks/${encodeURIComponent(taskId)}`,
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
