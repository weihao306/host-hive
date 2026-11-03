// 与 pkg/types/website.go 的 JSON 字段保持一致。

export interface WebsiteRewrite {
  from: string;
  to: string;
}

// 代理目标最近一次连通性探测结果。探测只建立传输层连接（TCP 或 UNIX Socket），
// 不发送应用层请求；status 为 ok / unreachable / unknown。
export interface WebsiteReachability {
  status: string;
  error?: string;
  latency_ms?: number;
  checked_at?: string;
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
  // 站点访问日志：log_path 为空且 log_enabled 为 true 时，
  // 由节点在应用配置时解析为「nginx -V 日志目录/域名.log」。
  log_enabled: boolean;
  log_path?: string;
  enabled: boolean;
  state: string;
  error?: string;
  updated_at: string;
  // 本机节点由控制中心探测，Agent 节点由 Agent 探测后上报。
  reachability?: WebsiteReachability;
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
  log_enabled?: boolean;
  log_path?: string;
  enabled?: boolean;
}
