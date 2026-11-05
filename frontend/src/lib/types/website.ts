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

// 站点的代理缓存设置，对应 proxy_cache_path 与 proxy_cache 系列指令。
// 留空的字段由节点使用默认值：缓存键 $scheme$proxy_host$request_uri、共享内存 10m、
// 容量上限 1g、闲置过期 10m、静态资源浏览器缓存 7d、缓存目录 <prefix>/cache/host-hive/<域名>。
export interface WebsiteCacheSettings {
  enabled: boolean;
  key?: string;
  zone_size?: string;
  max_size?: string;
  inactive?: string;
  // 留空表示只缓存上游明确允许缓存的响应；设置后 200/301/302 一律按该时长缓存。
  valid?: string;
  // 留空表示使用 Nginx prefix 下按域名派生的默认目录。
  path?: string;
  // proxy_ignore_headers 的响应头名，例如 Set-Cookie、Cache-Control。
  ignore_headers?: string[];
  // 静态资源后缀（不含点）；非空时生成一个按扩展名匹配的正则 location。
  static_extensions?: string[];
  static_expires?: string;
}

// 站点的内容压缩设置，对应 gzip 系列指令；level 为 0 时使用默认档位 5。
export interface WebsiteGzipSettings {
  enabled: boolean;
  level?: number;
  min_length?: string;
  types?: string[];
}

// 站点的访问控制设置，对应 allow/deny 指令。黑名单先于白名单渲染，
// 白名单非空时末尾追加 deny all。
export interface WebsiteAccessSettings {
  deny?: string[];
  allow?: string[];
}

// 一个 HTTP Basic 认证账号。password 只在请求中携带新设置的明文密码，
// 服务端哈希为 $apr1$ 后保存；响应只返回 has_password，不返回哈希。
export interface WebsiteAuthUser {
  username: string;
  password?: string;
  hash?: string;
  has_password?: boolean;
}

// 站点的 HTTP Basic 认证设置，对应 auth_basic 指令与节点上的密码文件。
// file_path 由节点在应用配置时解析，不接受调用方指定。
export interface WebsiteAuthSettings {
  enabled: boolean;
  realm?: string;
  users?: WebsiteAuthUser[];
  file_path?: string;
}

// 站点的 WebSocket 支持设置：为代理 location 附加升级头与读写超时，
// 超时为 0 时使用默认值 3600 秒。
export interface WebsiteWebSocketSettings {
  enabled: boolean;
  read_timeout?: number;
  send_timeout?: number;
}

// 「代理配置」分区管理的站点级能力集合；零值表示全部关闭，渲染时不产生附加指令。
export interface WebsiteSettings {
  cache: WebsiteCacheSettings;
  gzip: WebsiteGzipSettings;
  access: WebsiteAccessSettings;
  auth: WebsiteAuthSettings;
  websocket: WebsiteWebSocketSettings;
}

// 清除站点缓存的结果：本机节点返回删除的缓存文件数，Agent 节点异步执行、返回任务 ID。
export interface WebsiteCachePurgeResult {
  removed: number;
  task_id?: string;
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
  // 「代理配置」分区的站点能力设置；服务端始终返回对象。
  settings: WebsiteSettings;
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
  // 省略该字段表示不修改站点能力（保留现有「代理配置」设置），提交对象表示整体替换。
  settings?: WebsiteSettings;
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
