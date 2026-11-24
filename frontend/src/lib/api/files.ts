import { apiFetch, ApiError } from "./client";
import type {
  FileArchive,
  FileArchiveInput,
  FileContent,
  FileCreateInput,
  FileDeleteInput,
  FileDeletePreview,
  FileDeleteResult,
  FileMutation,
  FileList,
  FilePermissionsInput,
  FilePermissionsResult,
  FileRenameInput,
  FileSettings,
  FileStat,
  FileTransfer,
  FileTransferInput,
  FileTransferPreview,
} from "../types/files";

function base(nodeId: string): string {
  return `/api/nodes/${encodeURIComponent(nodeId)}/files`;
}

export function previewFileTransfer(nodeId: string, input: FileTransferInput): Promise<FileTransferPreview> {
  return apiFetch<FileTransferPreview>(`${base(nodeId)}/transfers/preflight`, { method: "POST", body: input });
}

export function startFileTransfer(nodeId: string, input: FileTransferInput): Promise<FileTransfer> {
  return apiFetch<FileTransfer>(`${base(nodeId)}/transfers`, { method: "POST", body: input });
}

export function getFileTransfer(nodeId: string, id: string, signal?: AbortSignal): Promise<FileTransfer> {
  return apiFetch<FileTransfer>(`${base(nodeId)}/transfers/${encodeURIComponent(id)}`, { signal });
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

export async function createFile(
  nodeId: string,
  input: FileCreateInput,
): Promise<FileMutation> {
  return apiFetch<FileMutation>(base(nodeId), { method: "POST", body: input });
}

export async function renameFile(
  nodeId: string,
  input: FileRenameInput,
): Promise<FileMutation> {
  return apiFetch<FileMutation>(base(nodeId), { method: "PUT", body: input });
}

// 修改普通文件或目录的权限与属主；mode/owner/group 传空字符串表示该项不修改。
export async function updateFilePermissions(
  nodeId: string,
  input: FilePermissionsInput,
): Promise<FilePermissionsResult> {
  return apiFetch<FilePermissionsResult>(`${base(nodeId)}/permissions`, {
    method: "PUT",
    body: input,
  });
}

export async function previewFileDelete(
  nodeId: string,
  paths: string[],
): Promise<FileDeletePreview> {
  return apiFetch<FileDeletePreview>(`${base(nodeId)}/delete/preflight`, {
    method: "POST",
    body: { paths } satisfies FileDeleteInput,
  });
}

export async function deleteFiles(
  nodeId: string,
  input: FileDeleteInput,
): Promise<FileDeleteResult> {
  return apiFetch<FileDeleteResult>(base(nodeId), {
    method: "DELETE",
    body: input,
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

// 目录打包在后台进行，创建接口返回 packing 状态；用状态接口轮询进度，
// 就绪后再通过下载地址交给浏览器。
export function createFileArchive(
  nodeId: string,
  input: FileArchiveInput,
): Promise<FileArchive> {
  return apiFetch<FileArchive>(`${base(nodeId)}/archives`, {
    method: "POST",
    body: input,
  });
}

export function getFileArchive(
  nodeId: string,
  id: string,
  signal?: AbortSignal,
): Promise<FileArchive> {
  return apiFetch<FileArchive>(
    `${base(nodeId)}/archives/${encodeURIComponent(id)}`,
    { signal },
  );
}

// 打包中调用返回 canceling 状态；其余状态直接删除临时压缩包并返回 204。
export function deleteFileArchive(
  nodeId: string,
  id: string,
): Promise<FileArchive | undefined> {
  return apiFetch<FileArchive | undefined>(
    `${base(nodeId)}/archives/${encodeURIComponent(id)}`,
    { method: "DELETE" },
  );
}

export function fileArchiveDownloadURL(nodeId: string, id: string): string {
  return `${base(nodeId)}/archives/${encodeURIComponent(id)}/download`;
}

// 下载前检查：确认文件此刻是可读普通文件，返回文件名与当前大小；不读取内容、
// 不创建会话，也不保证随后的实际下载一定成功。
export async function checkFileDownload(
  nodeId: string,
  path: string,
  signal?: AbortSignal,
): Promise<{ name: string; size: number }> {
  return apiFetch<{ name: string; size: number }>(
    `${fileDownloadURL(nodeId, path)}&check=1`,
    { signal },
  );
}

export interface UploadResult {
  id: string;
  offset: number;
  chunk_size: number;
  path?: string;
  status?: "completed" | "skipped";
  sha256?: string;
}

export function createUpload(
  nodeId: string,
  input: {
    path: string;
    name: string;
    size: number;
    policy: string;
    modified_ms: number;
    mode: string;
    owner_www: boolean;
  },
): Promise<UploadResult> {
  return apiFetch(`${base(nodeId)}/uploads`, { method: "POST", body: input });
}

export function getUpload(nodeId: string, id: string): Promise<UploadResult> {
  return apiFetch(`${base(nodeId)}/uploads/${id}`);
}

export async function uploadChunk(
  nodeId: string,
  id: string,
  offset: number,
  chunk: Blob,
  signal: AbortSignal,
): Promise<UploadResult> {
  let response: Response;
  try {
    response = await fetch(`${base(nodeId)}/uploads/${id}?offset=${offset}`, {
      method: "PUT",
      headers: { "Content-Type": "application/octet-stream" },
      credentials: "same-origin",
      body: chunk,
      signal,
    });
  } catch (error) {
    if (signal.aborted) throw error;
    throw new ApiError(0, "网络连接失败，可重试继续传输");
  }
  if (!response.ok) {
    if (response.status === 401) window.location.assign("/login");
    const data = await response.json().catch(() => ({}));
    throw new ApiError(
      response.status,
      data.error || `上传失败（${response.status}）`,
    );
  }
  return response.json();
}

export function completeUpload(
  nodeId: string,
  id: string,
): Promise<UploadResult> {
  return apiFetch(`${base(nodeId)}/uploads/${id}/complete`, { method: "POST" });
}

export function cancelUpload(nodeId: string, id: string): Promise<void> {
  return apiFetch(`${base(nodeId)}/uploads/${id}`, { method: "DELETE" });
}

export function createDirectory(
  nodeId: string,
  path: string,
): Promise<{ path: string }> {
  return apiFetch(`${base(nodeId)}/directories`, {
    method: "POST",
    body: { path },
  });
}
