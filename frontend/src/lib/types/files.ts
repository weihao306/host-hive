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
