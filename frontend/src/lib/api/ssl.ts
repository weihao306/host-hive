import { ApiError, apiFetch } from "./client";
import type {
  DNSProvider,
  SSLAcmeInstallInput,
  SSLCertificate,
  SSLDNSCredential,
  SSLDNSCredentialInput,
  SSLDeployInput,
  SSLOverview,
  SSLPreflightInput,
  SSLPreflightResult,
  SSLIssueInput,
  SSLIssueResult,
  SSLSettingsResult,
  SSLSettingInput,
  SSLTaskResult,
} from "../types/ssl";

function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/ssl`;
}

function certs(nodeId: string): string {
  return `${base(nodeId)}/certificates`;
}

export async function getSSLOverview(
  nodeId: string,
  signal?: AbortSignal,
): Promise<SSLOverview> {
  return apiFetch<SSLOverview>(base(nodeId), { signal });
}

export async function getSSLCertificate(
  nodeId: string,
  certId: string,
  signal?: AbortSignal,
): Promise<SSLCertificate> {
  return apiFetch<SSLCertificate>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}`,
    { signal },
  );
}

export async function issueSSLCertificate(
  nodeId: string,
  input: SSLIssueInput,
): Promise<SSLIssueResult> {
  return apiFetch<SSLIssueResult>(certs(nodeId), {
    method: "POST",
    body: input,
  });
}

export async function renewSSLCertificate(
  nodeId: string,
  certId: string,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/renew`,
    { method: "POST" },
  );
}

// 重新签发使用原有验证方式与凭据，证书回到签发中。
export async function reissueSSLCertificate(
  nodeId: string,
  certId: string,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/reissue`,
    { method: "POST" },
  );
}

// 手动 DNS 验证第二阶段：TXT 已添加，继续完成签发。
export async function continueSSLCertificate(
  nodeId: string,
  certId: string,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/continue`,
    { method: "POST" },
  );
}

export async function revokeSSLCertificate(
  nodeId: string,
  certId: string,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/revoke`,
    { method: "POST" },
  );
}

export async function deleteSSLCertificate(
  nodeId: string,
  certId: string,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}`,
    { method: "DELETE" },
  );
}

// 取消证书当前排队或本机正在执行的 ssl.* 任务。
export async function cancelSSLCertificateTask(
  nodeId: string,
  certId: string,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/cancel`,
    { method: "POST" },
  );
}

export async function deploySSLCertificate(
  nodeId: string,
  certId: string,
  input: SSLDeployInput,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/deploy`,
    { method: "POST", body: input },
  );
}

export async function undeploySSLCertificate(
  nodeId: string,
  certId: string,
  input: SSLDeployInput,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/undeploy`,
    { method: "POST", body: input },
  );
}

// 签发预检：域名、acme.sh 环境、DNS 解析与 HTTP 验证的前置条件。
export async function sslPreflight(
  nodeId: string,
  input: SSLPreflightInput,
): Promise<SSLPreflightResult> {
  return apiFetch<SSLPreflightResult>(`${base(nodeId)}/preflight`, {
    method: "POST",
    body: input,
  });
}

export async function installAcme(
  nodeId: string,
  input: SSLAcmeInstallInput,
): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(`${base(nodeId)}/acme/install`, {
    method: "POST",
    body: input,
  });
}

export async function upgradeAcme(nodeId: string): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(`${base(nodeId)}/acme/upgrade`, {
    method: "POST",
  });
}

export async function renewCheckAcme(nodeId: string): Promise<SSLTaskResult> {
  return apiFetch<SSLTaskResult>(`${base(nodeId)}/acme/renew-check`, {
    method: "POST",
  });
}

export async function getSSLSettings(
  nodeId: string,
  signal?: AbortSignal,
): Promise<SSLSettingsResult["setting"]> {
  return apiFetch<SSLSettingsResult["setting"]>(`${base(nodeId)}/settings`, {
    signal,
  });
}

// 保存 ACME 设置；acme.sh 已安装时响应携带设置任务 ID。
export async function saveSSLSettings(
  nodeId: string,
  input: SSLSettingInput,
): Promise<SSLSettingsResult> {
  return apiFetch<SSLSettingsResult>(`${base(nodeId)}/settings`, {
    method: "PUT",
    body: input,
  });
}

export async function listDNSCredentials(
  nodeId: string,
  signal?: AbortSignal,
): Promise<SSLDNSCredential[]> {
  return apiFetch<SSLDNSCredential[]>(`${base(nodeId)}/credentials`, {
    signal,
  });
}

export async function createDNSCredential(
  nodeId: string,
  input: SSLDNSCredentialInput,
): Promise<SSLDNSCredential> {
  return apiFetch<SSLDNSCredential>(`${base(nodeId)}/credentials`, {
    method: "POST",
    body: input,
  });
}

export async function updateDNSCredential(
  nodeId: string,
  credId: string,
  input: SSLDNSCredentialInput,
): Promise<SSLDNSCredential> {
  return apiFetch<SSLDNSCredential>(
    `${base(nodeId)}/credentials/${encodeURIComponent(credId)}`,
    { method: "PUT", body: input },
  );
}

export async function deleteDNSCredential(
  nodeId: string,
  credId: string,
): Promise<void> {
  await apiFetch(`${base(nodeId)}/credentials/${encodeURIComponent(credId)}`, {
    method: "DELETE",
  });
}

// DNS 服务商目录是全局的，不区分节点。
export async function listDNSProviders(
  signal?: AbortSignal,
): Promise<DNSProvider[]> {
  return apiFetch<DNSProvider[]>("/api/ssl/dns-providers", { signal });
}

// 证书文件下载直链：会话 Cookie 随导航请求发送，浏览器按附件保存。
export function sslCertFileHref(
  nodeId: string,
  certId: string,
  name: string,
): string {
  return `${certs(nodeId)}/${encodeURIComponent(certId)}/file?name=${encodeURIComponent(name)}&download=1`;
}

// 查看证书文件：接口返回 text/plain 原文，Agent 节点需要等待节点回报，耗时可能数秒。
export async function getSSLCertFile(
  nodeId: string,
  certId: string,
  name: string,
  signal?: AbortSignal,
): Promise<string> {
  const response = await fetch(
    `${certs(nodeId)}/${encodeURIComponent(certId)}/file?name=${encodeURIComponent(name)}`,
    {
      headers: { Origin: window.location.origin },
      credentials: "same-origin",
      signal,
    },
  );
  if (response.status === 401 && window.location.pathname !== "/login") {
    window.location.assign("/login");
    throw new ApiError(401, "登录状态已失效，请重新登录");
  }
  if (!response.ok) {
    let message = `请求失败（${response.status}）`;
    try {
      const data = (await response.json()) as { error?: unknown };
      if (typeof data.error === "string" && data.error !== "") {
        message = data.error;
      }
    } catch {
      // 响应不是 JSON 时使用默认错误消息。
    }
    throw new ApiError(response.status, message);
  }
  return response.text();
}
