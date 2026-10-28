import { apiFetch } from "./client";

export interface AuthStatus {
  username: string;
}

// 注销失败时调用方仍会跳转到登录页，与旧前端行为保持一致。
export async function logout(): Promise<void> {
  await apiFetch("/api/auth/logout", { method: "POST", body: {} });
}

export async function getAuthStatus(): Promise<AuthStatus> {
  return apiFetch<AuthStatus>("/api/auth");
}
