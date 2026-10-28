import { apiFetch } from "./client";

export interface AuthStatus {
  username: string;
}

export interface CredentialsChange {
  username: string;
  current_password: string;
  new_username: string;
  new_password: string;
}

export async function login(username: string, password: string): Promise<void> {
  // 登录失败返回 401 是业务错误，不能触发全局跳转。
  await apiFetch("/api/auth/login", {
    method: "POST",
    body: { username, password },
    redirectOn401: false,
  });
}

// 注销失败时调用方仍会跳转到登录页，与旧前端行为保持一致。
export async function logout(): Promise<void> {
  await apiFetch("/api/auth/logout", { method: "POST", body: {} });
}

export async function getAuthStatus(): Promise<AuthStatus> {
  return apiFetch<AuthStatus>("/api/auth");
}

// 修改凭证成功后服务端会使当前会话失效，调用方应跳转登录页。
export async function changeCredentials(
  payload: CredentialsChange,
): Promise<void> {
  // 401 表示当前用户名或密码错误，由调用方提示，不能触发全局跳转。
  await apiFetch("/api/auth/credentials", {
    method: "POST",
    body: payload,
    redirectOn401: false,
  });
}
