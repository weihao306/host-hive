import { apiFetch } from "./client";
import type {
  AgentEnrollment,
  EnrollmentCreateInput,
  EnrollmentCreateResult,
  PendingNode,
} from "../types/agent";

export async function listPendingNodes(
  signal?: AbortSignal,
): Promise<PendingNode[]> {
  return apiFetch<PendingNode[]>("/api/agents/pending", { signal });
}

export async function approvePendingNode(id: string): Promise<void> {
  await apiFetch(`/api/agents/pending/${encodeURIComponent(id)}/approve`, {
    method: "POST",
    body: {},
  });
}

export async function rejectPendingNode(id: string): Promise<void> {
  await apiFetch(`/api/agents/pending/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}

export async function listEnrollments(
  signal?: AbortSignal,
): Promise<AgentEnrollment[]> {
  return apiFetch<AgentEnrollment[]>("/api/agents/enrollment", { signal });
}

export async function createEnrollment(
  input: EnrollmentCreateInput,
): Promise<EnrollmentCreateResult> {
  return apiFetch<EnrollmentCreateResult>("/api/agents/enrollment", {
    method: "POST",
    body: input,
  });
}

export async function revokeEnrollment(id: string): Promise<void> {
  await apiFetch(`/api/agents/enrollment/${encodeURIComponent(id)}`, {
    method: "DELETE",
  });
}
