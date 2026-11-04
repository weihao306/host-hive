// 与 pkg/types/website.go 的 JSON 字段保持一致。

export interface WebsiteRewrite {
  from: string;
  to: string;
}

// 一条路径级反向代理规则：在站点 server 块中生成一个 location 块，
// 与基础配置中的根路径代理共同生效，更具体的路径优先匹配。
export interface WebsiteProxy {
  path: string;
  // url 或 unix。
  target_type: string;
  target: string;
  note?: string;
}

// 一条路径级重定向规则：源路径精确匹配后以 301/302 跳转到目标地址；
// preserve_query 为 true 时把原始查询字符串带到目标，enabled 为 false 时
// 规则只保存在网站记录中、不写入 Nginx。
export interface WebsiteRedirect {
  path: string;
  // http/https 完整地址，或以 / 开头的站内路径（渲染时补全为 $scheme://$host 前缀）。
  target: string;
  // 301（永久）或 302（临时）。
  code: number;
  preserve_query: boolean;
  enabled: boolean;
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
  aliases?: string[];
  target_type: string;
  target: string;
  proxy_host: string;
  rewrites: WebsiteRewrite[];
  // 路径级代理规则；服务端始终返回数组。
  proxies: WebsiteProxy[];
  // 路径级重定向规则；服务端始终返回数组。
  redirects: WebsiteRedirect[];
  note: string;
  // 站点访问日志：log_path 为空且 log_enabled 为 true 时，
  // 由节点在应用配置时解析为「nginx -V 日志目录/域名.log」。
  log_enabled: boolean;
  log_path?: string;
  // 站点的自定义 Nginx 配置内容；非空表示该站点由「配置文件」分区直接管理，
  // 基础配置表单的字段不再写入 Nginx。
  custom_config?: string;
  // 实际生效的转发地址：使用自定义配置时为从配置中解析出的 proxy_pass，
  // 否则与 target_type/target 相同；由服务端在返回网站时填充，网站列表与连通性探测以此为准。
  effective_target_type?: string;
  effective_target?: string;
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
  aliases?: string[];
  target_type: string;
  target: string;
  proxy_host: string;
  rewrites: WebsiteRewrite[];
  // 省略该字段表示不修改代理规则（保留现有规则），空数组表示清空。
  proxies?: WebsiteProxy[];
  // 省略该字段表示不修改重定向规则（保留现有规则），空数组表示清空。
  redirects?: WebsiteRedirect[];
  note: string;
  log_enabled?: boolean;
  log_path?: string;
  enabled?: boolean;
}

// 站点 Nginx 配置文件的读取与保存结果，与 pkg/types/website.go 的 WebsiteConfig 保持一致。
// source：file=读取自节点上的配置文件；saved=控制中心保存的期望配置（Agent 节点）；
// preview=节点上还没有配置文件（站点停用或尚未应用）时按当前配置渲染的预览。
export interface WebsiteConfig {
  path: string;
  content: string;
  custom: boolean;
  source: string;
  state: string;
  // 保存后实际生效的转发地址：自定义配置解析出的 proxy_pass，或网站记录中的 target。
  effective_target_type?: string;
  effective_target?: string;
  error?: string;
  updated_at: string;
  // 远程节点保存后由服务端返回受理的 Agent 任务 ID。
  task_id?: string;
}
