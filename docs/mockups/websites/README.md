# 网站：设计与实现

对应节点网站页 `/nodes/:id/websites` 与网站编辑器 `/nodes/:id/websites/:websiteID/edit`，管理本机和 Agent 节点的 Nginx 反向代理网站。

## 设计稿

### 列表与状态

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-websites.svg`](node-websites.svg) | 网站列表页：Nginx 状态栏（版本、服务状态，及启动/停止/重启/重载/卸载操作），统计（全部/已启用/已停用/配置异常），搜索与状态筛选，网站列表（域名、代理目标、连通性、状态、编辑/停用/删除）。连通性显示「可用 / 不可用 / 未检测」并附时延与检测时间，转发地址旁可标注「配置文件」来源。 | 已实现。Nginx 服务操作本机仅回环请求、Agent 经固定任务；连通性只建立传输层连接，不代表上游服务正常。 |
| [`node-websites-nginx-missing.svg`](node-websites-nginx-missing.svg) | Nginx 未安装状态：提示未检测到 nginx，提供「包管理器安装（dnf/yum）」入口，说明需要 root 或免密 sudo、安装后不自动启动；「编译安装、Docker 安装」标注即将支持。 | 包管理器安装已实现（本机同步、Agent 经任务）；编译安装与 Docker 安装未实现，保持「即将支持」。 |

### 网站编辑器分区

编辑器分区同步到地址栏 `?tab=`，共六个分区：基础配置、域名管理、URL 代理、代理配置、配置文件、重定向，全部已实现。

| 设计稿 | 分区 | 实现状态 |
| --- | --- | --- |
| [`node-websites-edit.svg`](node-websites-edit.svg) | 基础配置（默认分区）：域名（固定标识）、代理目标（URL/UNIX Socket，提示当前生效地址）、发送主机、URL Rewrite、备注、记录日志（默认/自定义路径）、网站状态开关。 | 已实现。本机 `nginx -t` 通过后 reload，Agent 排队 `website.apply` 返回「生效中」。 |
| [`node-websites-edit-domains.svg`](node-websites-edit-domains.svg) | 域名管理（`?tab=domains`）：主域名固定不可删，别名支持通配符（`*.example.com`）与显式端口（`www.example.com:88`），可编辑/删除。 | 已实现。 |
| [`node-websites-edit-url-proxy.svg`](node-websites-edit-url-proxy.svg) | URL 代理（`?tab=url-proxy`）：多条路径级反向代理规则（代理路径、目标、备注），根路径 `/` 由站点代理目标决定、不能作为规则路径。 | 已实现。 |
| [`node-websites-edit-redirect.svg`](node-websites-edit-redirect.svg) | 重定向（`?tab=redirect`）：源路径精确匹配、目标（http/https 或站内路径）、301/302、是否保留 URI 参数、启用/停用。 | 已实现。 |
| [`node-websites-edit-settings.svg`](node-websites-edit-settings.svg) | 代理配置 · 缓存（`?tab=proxy&panel=` 缓存子面板）：缓存开关、缓存键、共享内存/磁盘容量、过期时间、静态资源缓存与「清除缓存」。 | 已实现。清除缓存本机直接执行、Agent 排队 `website.cache_purge`。 |
| [`node-websites-edit-gzip.svg`](node-websites-edit-gzip.svg) | 代理配置 · 内容压缩：压缩开关、档位、最小长度、MIME 类型；只压缩代理响应（`gzip_proxied any`），`text/html` 由 Nginx 始终压缩。 | 已实现。 |
| [`node-websites-edit-deny.svg`](node-websites-edit-deny.svg) | 代理配置 · 黑名单：拒绝指定 IP/网段，渲染为 `deny` 指令并排在白名单之前。 | 已实现。 |
| [`node-websites-edit-allow.svg`](node-websites-edit-allow.svg) | 代理配置 · 白名单：只允许指定 IP/网段，非空时末尾追加 `deny all`。 | 已实现。 |
| [`node-websites-edit-auth.svg`](node-websites-edit-auth.svg) | 代理配置 · HTTP 认证：Basic 认证开关、领域名、认证账号；密码以 `$apr1$` 哈希写入节点密码文件，页面不保存明文。 | 已实现。 |
| [`node-websites-edit-websocket.svg`](node-websites-edit-websocket.svg) | 代理配置 · WebSocket：升级头附加与读写超时（`proxy_read_timeout`/`proxy_send_timeout`）。 | 已实现。 |
| [`node-websites-edit-config.svg`](node-websites-edit-config.svg) | 配置文件（`?tab=config`）：直接编辑站点 Nginx 配置原文（行号、语法着色），保存前 `nginx -t`，失败显示出错行号并保留原配置，可恢复自动生成。 | 已实现。 |
| [`node-websites-add.svg`](node-websites-add.svg) | 「添加网站」弹窗：域名、目标、发送主机、Rewrite、备注、记录日志。 | 已实现。 |

## 设计方案

- 每个网站对应一份独立的 Nginx 配置 `host-hive-<域名>.conf`，由控制中心按站点数据渲染；SSL 部署不另起配置文件，而是改写同一份配置追加 `listen 443 ssl` 与证书指令（见 SSL 分区）。
- 网站编辑拆成六个分区，降低单页复杂度；分区状态同步到地址栏 `?tab=`（代理配置子面板另用 `?panel=`），刷新或分享链接后仍停留。
- **本机与 Agent 的执行差异是核心约束**：本机节点同步执行 `nginx -t` 并 reload；Agent 节点通过 `website.apply` 任务异步下发，受理后状态显示「生效中」，要求 Agent 以 root 运行。
- 「代理配置」六个子面板（缓存、内容压缩、黑名单、白名单、HTTP 认证、WebSocket）共用一份草稿：字段留空使用默认值，关闭的能力不产生任何指令。
- 连通性探测只建立传输层连接（TCP 或 UNIX Socket，3 秒超时），结果「可用 / 不可用 / 未检测」，不代表上游服务正常；自定义配置文件站点的连通性以解析出的实际生效地址为准。

## 实现方案

### 前端

- 页面：`frontend/src/pages/Websites.svelte`（列表）、`WebsiteEdit.svelte`（编辑器，分区与 `?tab=`/`?panel=` 路由）。
- 组件：`lib/components/websites/`——`WebsiteCreateModal`（添加网站）、`WebsiteFilters`/`WebsiteRow`（列表筛选与行）、`ProxyRules`（URL 代理）、`RedirectRules`（重定向）、`ConfigEditor`（配置文件）、`WebsiteSettings`（代理配置六子面板）；`settingsDraft.ts` 承载代理配置共享草稿类型、默认值、本地校验与服务端记录映射。
- API 封装：`lib/api/websites.ts`、`nodes.ts`、`tasks.ts`。类型：`lib/types/website.ts`。

### 后端

- `internal/server/websites`：网站 CRUD 与启停（`website.go`）、基础配置（`website_settings.go`）、配置直读/直写（`website_config.go`，`nginx -t` 校验）、代理缓存清理（`website_cache.go`）、连通性探测与 Agent 上报（`website_reachability.go`）；路由集中在 `routes.go`。
- `internal/server/nginx`：Nginx 安装与服务操作（`routes.go`：install/start/stop/restart/reload/uninstall）。
- `internal/system/website`：配置应用与渲染核心——`website.go`（`WebsiteManager.Apply`：应用、`nginx -t`、reload）、`validate.go`（域名、代理/重定向规则与「代理配置」能力校验）、`render.go`（server 块与各能力渲染）、`config.go`（配置读写、错误行与实际 `proxy_pass` 解析）、`discovery.go`（Nginx 配置/日志目录发现）、`managed.go`（托管配置快照、原子写入与回滚）、`website_names.go`（域名派生名字与路径）、`website_cache.go`（缓存目录）、`website_probe.go`（连通性探测）、`apr1.go`（Basic 认证 `$apr1$` 散列）。
- `internal/system/nginx`：Nginx 检测、dnf/yum 安装、服务操作与构建参数解析。

### 存储

- `internal/storage/website.go`：网站记录（`proxies`/`redirects`/`settings`/`custom_config` 等 JSON 序列化字段）。
- `internal/storage/website_tasks.go`：网站变更入队与任务完成后的回写。
- `internal/storage/website_reachability.go`：连通性结果保存。
- `internal/storage/nginx.go`：Nginx 固定任务入队与冲突校验。

### Agent 侧

- `internal/agent/tasks.go`：`website.apply`、`website.cache_purge`、`nginx.*` 执行器。
- `internal/agent/websites.go`：代理目标探测与上报（心跳后及每次任务执行后各探测一次，经 `PUT /api/agent/websites/reachability` 回报）。

### 关键 API

`GET|POST /api/nodes/:id/websites`、`GET|PUT|DELETE /api/nodes/:id/websites/:websiteID`、`GET|PUT /api/nodes/:id/websites/:websiteID/config`、`POST /api/nodes/:id/websites/:websiteID/cache/purge`；Nginx 服务操作 `POST /api/nodes/:id/nginx/{install,start,stop,restart,reload,uninstall}`。完整清单见根 `README.md` 的「HTTP API」。

「代理配置」能力对应 `pkg/types/website.go` 的 `WebsiteSettings`（Cache/Gzip/Access/Auth/WebSocket），默认值常量（`WebsiteCacheDefault*`、`WebsiteGzipDefault*`、`WebsiteWebSocketDefaultTimeout` 等）由该包导出，页面与渲染共用、不各自硬编码。