// 与 pkg/types/ssh.go 的 JSON 字段保持一致。

export type SSHState = "running" | "stopped" | "not_installed" | "unavailable" | "failed";

export interface SSHStatus {
  state: SSHState;
  autostart?: boolean;
  listen_addresses: string[];
  observed_at: string;
  can_start: boolean;
}

export interface SSHSettings {
  ports: number[];
  password_authentication?: boolean;
  pubkey_authentication?: boolean;
  permit_root_login: string;
  source: string;
  context?: string;
}

export interface SSHLogSummary {
  success: number;
  failed: number;
  total: number;
  available: boolean;
}

export interface SSHLog {
  time: string;
  result: "success" | "failed";
  user: string;
  source: string;
  auth_method: string;
  reason: string;
}

export interface SSHAccount {
  name: string;
  uid: number;
  gid: number;
  home: string;
  shell: string;
  system: boolean;
  locked?: boolean;
  key_count?: number;
  key_file: string;
  key_file_editable: boolean;
  last_login?: string;
}

export interface SSHKey {
  fingerprint: string;
  type: string;
  comment?: string;
  key: string;
}
