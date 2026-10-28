// 统一 API Client：处理 JSON 请求头、同源校验所需的 Origin、错误消息和 401 跳转。
export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

interface RequestOptions {
  method?: "GET" | "POST" | "PUT" | "DELETE";
  body?: unknown;
  signal?: AbortSignal;
  // 默认在 401 时跳转登录页；部分接口（如登录、修改凭证）用 401 表示业务错误，需自行处理。
  redirectOn401?: boolean;
}

export async function apiFetch<T = unknown>(
  path: string,
  options: RequestOptions = {},
): Promise<T> {
  let response: Response;
  try {
    response = await fetch(path, {
      method: options.method ?? "GET",
      headers: {
        "Content-Type": "application/json",
        Origin: window.location.origin,
      },
      credentials: "same-origin",
      body:
        options.body === undefined ? undefined : JSON.stringify(options.body),
      signal: options.signal,
    });
  } catch (error) {
    if (error instanceof DOMException && error.name === "AbortError") {
      throw error;
    }
    throw new ApiError(0, "网络连接失败，请检查控制中心是否可达");
  }

  if (
    response.status === 401 &&
    options.redirectOn401 !== false &&
    window.location.pathname !== "/login"
  ) {
    window.location.assign("/login");
    throw new ApiError(401, "登录状态已失效，请重新登录");
  }

  if (!response.ok) {
    let message = `请求失败（${response.status}）`;
    try {
      const data: unknown = await response.json();
      if (data && typeof data === "object" && "error" in data) {
        const serverMessage = (data as { error: unknown }).error;
        if (typeof serverMessage === "string" && serverMessage !== "") {
          message = serverMessage;
        }
      }
    } catch {
      // 响应不是 JSON 时使用默认错误消息。
    }
    throw new ApiError(response.status, message);
  }

  if (response.status === 204) {
    return undefined as T;
  }
  return (await response.json()) as T;
}

export interface HealthStatus {
  status: string;
}

// 健康检查不要求会话，供总览页显示服务状态。
export async function getHealth(signal?: AbortSignal): Promise<HealthStatus> {
  return apiFetch<HealthStatus>("/healthz", { signal });
}
