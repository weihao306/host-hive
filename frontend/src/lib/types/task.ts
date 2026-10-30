// 与 internal/storage 的 NodeTask JSON 字段保持一致。

export interface Task {
  id: string;
  node_id: string;
  type: string;
  method: string;
  status: string;
  error?: string;
  // GetTask 按 offset 返回增量日志时，log 只包含新增内容，log_offset 为日志总长度。
  log: string;
  log_offset?: number;
  created_at: string;
  started_at?: string;
  finished_at?: string;
}

export interface TerminalSession {
  id: string;
  node_id: string;
  owner: string;
  user_id: string;
  status: string;
  termination_reason?: string;
  started_at: string;
  finished_at?: string;
}
