// 统一 API Client：处理 JSON 请求头、同源校验所需的 Origin、错误消息和 401 跳转。
export class ApiError extends Error {
  readonly status: number;
  // 部分接口（如配置文件校验失败）会附带定位信息，例如 nginx 报出的出错行号。
  readonly line?: number;

  constructor(status: number, message: string, line?: number) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.line = line;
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
    let line: number | undefined;
    try {
      const data: unknown = await response.json();
      if (data && typeof data === "object") {
        const record = data as { error?: unknown; line?: unknown };
        const serverMessage = record.error;
        if (typeof serverMessage === "string" && serverMessage !== "") {
          message = serverMessage;
        }
        if (typeof record.line === "number" && record.line > 0) {
          line = record.line;
        }
      }
    } catch {
      // 响应不是 JSON 时使用默认错误消息。
    }
    throw new ApiError(response.status, message, line);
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
