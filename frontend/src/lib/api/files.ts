import { apiFetch } from "./client";
import type {
  FileContent,
  FileList,
  FileSettings,
  FileStat,
} from "../types/files";

function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/files`;
}

// 列出目录内容；path 留空时由服务端使用节点设置的默认根目录。
export async function listFiles(
  nodeId: string,
  path: string,
  showHidden: boolean,
  signal?: AbortSignal,
): Promise<FileList> {
  const params = new URLSearchParams();
  if (path) params.set("path", path);
  if (showHidden) params.set("show_hidden", "1");
  const query = params.toString();
  return apiFetch<FileList>(`${base(nodeId)}${query ? `?${query}` : ""}`, {
    signal,
  });
}

export async function getFileStat(
  nodeId: string,
  path: string,
  signal?: AbortSignal,
): Promise<FileStat> {
  return apiFetch<FileStat>(
    `${base(nodeId)}/stat?path=${encodeURIComponent(path)}`,
    { signal },
  );
}

export async function getFileContent(
  nodeId: string,
  path: string,
): Promise<FileContent> {
  return apiFetch<FileContent>(
    `${base(nodeId)}/content?path=${encodeURIComponent(path)}`,
  );
}

export async function saveFileContent(
  nodeId: string,
  input: { path: string; content: string; modified_ns: string },
): Promise<FileContent> {
  return apiFetch<FileContent>(`${base(nodeId)}/content`, {
    method: "PUT",
    body: input,
  });
}

export async function createFileContent(
  nodeId: string,
  input: { path: string; content: string },
): Promise<FileContent> {
  return apiFetch<FileContent>(`${base(nodeId)}/content`, {
    method: "POST",
    body: input,
  });
}

export async function getFileSettings(
  nodeId: string,
  signal?: AbortSignal,
): Promise<FileSettings> {
  return apiFetch<FileSettings>(`${base(nodeId)}/settings`, { signal });
}

export async function saveFileSettings(
  nodeId: string,
  input: Pick<FileSettings, "enabled" | "default_root" | "whitelist">,
): Promise<FileSettings> {
  return apiFetch<FileSettings>(`${base(nodeId)}/settings`, {
    method: "PUT",
    body: input,
  });
}

// 下载地址交给浏览器直接访问，由服务端以附件形式返回文件内容。
export function fileDownloadURL(nodeId: string, path: string): string {
  return `${base(nodeId)}/download?path=${encodeURIComponent(path)}`;
}
