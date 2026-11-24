// 文件页 API 数据结构，与 pkg/types/files.go 保持一致。

export interface FilePathRule {
  path: string;
  read_only: boolean;
  label?: string;
}

export interface FileSettings {
  node_id: string;
  enabled: boolean;
  default_root: string;
  whitelist: FilePathRule[];
  updated_at?: string;
}

export interface FileMount {
  path: string;
  fs_type: string;
  total_bytes: number;
  used_bytes: number;
  available_bytes: number;
}

export type FileEntryType = "dir" | "file" | "symlink" | "other";

export interface FileEntry {
  name: string;
  path: string;
  type: FileEntryType;
  size: number;
  mode: string;
  owner: string;
  group: string;
  modified_at: string;
  hidden: boolean;
  symlink?: string;
  directory: boolean;
  link_target_type?: string;
  read_only: boolean;
}

export interface FileList {
  path: string;
  parent: string;
  read_only: boolean;
  entries: FileEntry[];
  dir_count: number;
  file_count: number;
  file_size: number;
  hidden_count: number;
  mount: FileMount;
}

export type FileCreateType = "dir" | "file" | "symlink";

export interface FileCreateInput {
  type: FileCreateType;
  path: string;
  name: string;
  mode?: string;
  owner?: string;
  parents?: boolean;
  target?: string;
  relative?: boolean;
  allow_dangling?: boolean;
}

export interface FileRenameInput {
  path: string;
  name: string;
}

export interface FilePermissionsInput {
  path: string;
  mode?: string;
  owner?: string;
  group?: string;
  recursive?: boolean;
}

export interface FilePermissionsResult {
  entry: FileEntry;
  applied_dirs?: number;
}

export interface FileReference {
  id: string;
  name: string;
  field: string;
  path?: string;
}

export interface FileMutation {
  entry: FileEntry;
  affected_websites: FileReference[];
  affected_certificates: FileReference[];
}

export interface FileDeleteInput {
  paths: string[];
  confirm?: string;
}

export interface FileDeleteItem extends FileEntry {
  sensitive: boolean;
  sensitive_reasons: string[];
}

export interface FileDeletePreview {
  items: FileDeleteItem[];
  requires_confirmation: boolean;
  affected_websites: FileReference[];
  affected_certificates: FileReference[];
}

export interface FileDeleteResult {
  deleted: string[];
  failed_path?: string;
  remaining: string[];
  error?: string;
  affected_websites: FileReference[];
  affected_certificates: FileReference[];
}

export type FileTransferAction = "copy" | "move";
export type FileTransferConflict = "keep_both" | "skip" | "overwrite";
export interface FileTransferInput {
  action: FileTransferAction;
  paths: string[];
  destination: string;
  conflict: FileTransferConflict;
  confirm?: string;
  cross_mount_confirmed?: boolean;
}
export interface FileTransferItem extends FileEntry {
  sensitive: boolean;
  sensitive_reasons: string[];
  cross_mount: boolean;
  target_exists: boolean;
  entry_count: number;
  total_size: number;
}
export interface FileTransferPreview {
  items: FileTransferItem[];
  affected_websites: FileReference[];
  affected_certificates: FileReference[];
  requires_confirmation: boolean;
  cross_mount: boolean;
}
export interface FileTransfer {
  id: string;
  node_id: string;
  action: FileTransferAction;
  destination: string;
  conflict: FileTransferConflict;
  status: "running" | "done" | "failed";
  total: number;
  completed: string[];
  skipped: string[];
  failed_path?: string;
  remaining: string[];
  error?: string;
  warning?: string;
  entries_done: number;
  entries_total: number;
  bytes: number;
  affected_websites: FileReference[];
  affected_certificates: FileReference[];
}

export interface FileStat extends FileEntry {
  file_count: number;
  dir_count: number;
  total_size: number;
  truncated: boolean;
}

export interface FileContent extends FileEntry {
  content: string;
  editable: boolean;
  reason?: "too_large" | "binary" | "read_only";
  modified_ns: string;
  line_count: number;
}

export type FileArchiveFormat = "tgz" | "zip";

export interface FileArchiveInput {
  path: string;
  format: FileArchiveFormat;
  keep: boolean;
}

// 目录打包任务的状态；packing 阶段 Files、Dirs、ReadBytes 持续增长。
export type FileArchiveStatus =
  "packing" | "ready" | "canceling" | "canceled" | "failed";

export interface FileArchive {
  id: string;
  name: string;
  source: string;
  format: FileArchiveFormat;
  keep: boolean;
  status: FileArchiveStatus;
  size: number;
  files: number;
  dirs: number;
  read_bytes: number;
  error?: string;
  expires_at?: string;
}
