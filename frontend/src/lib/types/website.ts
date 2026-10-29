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
