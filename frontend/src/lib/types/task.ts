// 与 internal/storage 的 NodeTask JSON 字段保持一致。

export interface Task {
  id: string;
  node_id: string;
  type: string;
  method: string;
  status: string;
  error?: string;
  log: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
}
