import type { Node } from "./node";

// 与 internal/storage 的 PendingNodeInfo 一致：节点信息 + 首次上线时间。
export interface PendingNode extends Node {
  first_seen_at?: string;
}

// 与 internal/storage 的 AgentEnrollment JSON 字段保持一致。
export interface AgentEnrollment {
  id: string;
  mode: string;
  created_at: string;
  expires_at: string;
  used_at?: string;
  revoked_at?: string;
}

export interface EnrollmentCreateInput {
  mode: "single" | "batch";
  ttl_seconds: number;
  require_approval: boolean;
}

// POST /api/agents/enrollment 的响应，token 仅此一次返回。
export interface EnrollmentCreateResult {
  id: string;
  mode: string;
  require_approval: boolean;
  token: string;
  expires_at: string;
}
