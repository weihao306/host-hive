// 与 pkg/types/website.go 的 JSON 字段保持一致。

export interface WebsiteRewrite {
  from: string;
  to: string;
}

export interface Website {
  id: string;
  node_id: string;
  domain: string;
  target_type: string;
  target: string;
  proxy_host: string;
  rewrites: WebsiteRewrite[];
  note: string;
  enabled: boolean;
  state: string;
  error?: string;
  updated_at: string;
  // 远程节点保存后由服务端返回受理的 Agent 任务 ID。
  task_id?: string;
}

export interface WebsiteInput {
  domain: string;
  target_type: string;
  target: string;
  proxy_host: string;
  rewrites: WebsiteRewrite[];
  note: string;
  enabled?: boolean;
}
