# Host Hive 项目结构

本文档详细说明 Host Hive 的目录结构、各模块职责与关键实现位置，作为开发指引。功能边界与开发约定以根目录 `AGENTS.md` 为准；本文只描述代码组织，不重复功能细节。

## 总览

```text
cmd/                  程序入口与 Cobra 命令（server / agent / auth）
internal/
  agent/              Agent 运行循环、配置、HTTP/WSS 传输与固定任务执行器
  server/             Gin HTTP 服务生命周期、功能组装与集成测试
    agents/           Agent 注册审批、心跳、任务领取/回报与长轮询唤醒
    auth/             管理员认证、会话与中间件
    files/            文件 HTTP API、上传状态与 Agent 文件通道
      file_upload_types.go  上传会话状态、生命周期清理和上传请求/响应结构
      file_upload_create.go 上传会话创建与可写目录校验
      file_id.go            文件操作随机标识生成
    nginx/            Nginx 安装与服务操作
    nodes/            节点查询、状态管理与本机快照刷新
    ssl/              SSL/ACME HTTP API、本机任务执行与证书文件请求
    tasks/            任务查询、分页与失联任务处理
    terminal/         本机 PTY、Agent 终端转发与会话元数据
    websites/         网站 HTTP API、配置与连通性上报
    httpguard/        请求来源、TLS 与 Bearer 凭据解析
    pending/          功能共用的 Agent 挂起请求登记表（唤醒、投递、超时、关闭）
    respond/          统一 API 错误响应与 JSON 请求体解析
    schema/           HTTP 文档与响应模型，保持既有 Swagger definition 名称
    internal/testkit/  功能集成测试共享的数据库、HTTP 请求和处理器组装夹具
    web/              Svelte 构建产物（index.html + assets/），由 embed.FS 嵌入
  storage/            GORM SQLite 持久化：模型、迁移、查询
  system/             Linux 本机能力：主机采集、Nginx、acme.sh、文件系统
    host/             主机身份与资源快照采集
    nginx/            Nginx 检测、安装、服务操作与构建参数解析
    website/          网站校验、Nginx 配置渲染、落盘回滚与连通性探测
    acme/             acme.sh 管理、证书操作与文件解析
    files/            文件系统能力：目录读取、属性统计、挂载信息与原子文本写入
  platform/           小型公共基础能力（osrelease、commandutil）
pkg/types/            控制中心与 Agent 共享的 API 数据结构（纯类型，无逻辑）
frontend/             Svelte 5 + Vite + TypeScript 前端源码
  src/lib/components/websites/ 网站编辑区、列表行与创建弹窗组件
  src/lib/components/files/    文件操作、编辑、下载、属性、传输弹窗、服务状态与工具栏组件
  src/lib/components/ssl/      SSL 证书列表筛选、行展示与 ACME 状态组件
  src/lib/components/security/ 告警邮件配置展示组件
  src/lib/components/tasks/    任务日志详情展示组件
  src/lib/components/nodes/    节点审批展示组件
  src/lib/components/ui/       共享分页、错误提示与短语确认输入组件
docs/                 swag 生成的 API 规范、SVG 设计稿、测试与结构文档
deploy/               RPM 打包与 systemd 部署文件
data/                 默认 SQLite 数据库（运行时生成，含 .secret 密钥文件）
vendor/               Go 依赖 vendoring（提交在仓库中，构建不依赖网络）
dist/                 打包产物输出目录（make binary/rpm/package）
Makefile              前端构建、swagger 生成、容器化打包
Dockerfile.build      多阶段构建镜像（builder / artifacts 目标）
.air.toml             air 热重载配置（本地开发可选）
```

模块名为 `host-hive`，Go 包导入路径形如 `host-hive/internal/server`。

## cmd/ — 入口与命令

单一二进制 `host-hive`，通过 Cobra 子命令区分运行模式：

```text
cmd/main.go               main()，仅调用 command.Execute()
cmd/command/
  cmd_server.go           `host-hive server`：启动控制中心 HTTP 服务。
                          参数 --address、--database、--config（json5）等；
                          version/commit/buildDate 由打包构建在链接时注入（-X）。
  cmd_agent.go            `host-hive agent`：在被管主机上运行的 Agent。
                          读取 json5 配置与 flags，处理退出信号，调用 agent.Run。
  cmd_auth.go             `host-hive auth`：管理员账号的初始化/改密等 CLI 操作。
```

新增能力时：控制中心侧功能进 `internal/server/<功能>`，Agent 侧执行逻辑进 `internal/agent`，共享请求/响应结构进 `pkg/types`。

## internal/agent/ — Agent 运行时

```text
runtime.go                Agent 运行循环、配置、启动时打开或创建节点本地 SQLite 库、HTTP/WSS 传输与固定任务执行、
                          pull channel 共用的唤醒/排空循环（newAgentWake/runAgentPullLoop）
config.go                 Server URL 校验和 credential file read/write
transport.go              认证 HTTP 请求、任务状态与日志上报
tasks.go                  固定任务 executor registry, Nginx and website task execution
websites.go               网站代理目标探测与上报
ssl.go                    acme.*/ssl.* 执行、cert status/file request reporting
files.go                  WSS file channel connection, reconnect and target-side request handling
terminal.go               WSS terminal connection and PTY session
monitoring.go             监控历史采集与 pull-channel status/trends/cleanup/switch readback（共用库由 runtime.go 打开）
alert_email.go            告警邮件 pull-channel 请求执行、测试发送与逐条回报
firewall.go               防火墙请求领取、规则与启停执行、逐条回报
*_test.go                 随执行逻辑迁移的运行时测试
```

## internal/server/ — HTTP 服务

`Server` 负责生命周期、功能组装、页面路由和采样调度。各功能包自行注册处理器与路由，并声明所需的窄 `Store` 接口；实际统一注入 `storage.Store`。页面路由通过 `auth.RequirePage` 返回嵌入的 `index.html`，由前端 SPA 按路径渲染；控制台 API 挂在经过 `auth.RequireAPI` 的 `/api` 路由组下，`/api/agent/*` 使用 Agent Bearer 凭证。Swagger 注解随处理器放在功能包内，`apidoc_test.go` 比对路由与文档覆盖（纯页面路由登记在 `uiOnlyRoutes`）。

```text
handler.go                Server 结构、路由注册、后台采样循环（30 秒）、
                          initFeatures 依赖组装、嵌入资源与页面路由
apidoc.go                 swag generalInfo（make swagger 的入口注解）
agents/                   enrollment.go 注册审批与心跳；tasks.go 任务领取/回报；
                          wake.go 持有长轮询等待者并提供 NotifyTask/WakeNode
auth/                     管理员登录/登出/改密、会话 Cookie 与认证中间件
nodes/                    节点列表/详情/停用/删除与本机快照刷新
nginx/                    Nginx 安装、服务操作与互斥状态
tasks/                    任务列表/详情、分页与失联任务处理
websites/
  website.go              网站 CRUD、启停
  website_settings.go     网站设置（域名别名、日志、Rewrite 等基础配置）
  website_config.go       站点配置直读/直写（custom_config，nginx -t 校验）
  website_cache.go        代理缓存清理
  website_reachability.go 代理目标探测与 Agent 连通性上报
files/
  files.go                目录浏览、属性与下载 API
  access.go               节点校验、白名单访问与错误映射
  settings.go             文件设置读取、归一化与保存
  content.go              本机文本读取、编辑与另存为
  file_mutations.go       文件夹/文件/软链接创建与同父目录重命名，
                          参数解析与白名单复核
  file_mutation_create.go 创建文件和目录、符号链接目标校验
  file_mutation_references.go 重命名后检查网站和证书对旧路径的引用
  file_delete.go          删除预检、敏感确认、递归永久删除及部分失败结果
  file_upload.go          本机与 Agent 分块续传、完成、取消和原子发布
  file_upload_create.go   上传会话创建与可写目录校验
  file_download.go        普通文件检查与下载、Agent 分块流式读取
  file_permissions.go     权限与属主修改、目录递归应用与预检
  jobstore.go             内存后台作业登记表：ID 索引、周期清理、关闭与等待
  archive_jobs.go         打包作业内存登记表、临时根目录与过期清理
  archive_create.go       创建打包作业、包名与顶层目录、后台打包与策略解析
  archive_download.go     打包状态、下载与取消接口、策略复核
  archive_agent.go        打包请求转发到 Agent 文件通道与分块回传
  transfer_jobs.go        复制与移动作业登记表、快照与过期清理
  transfer_prepare.go     来源条目扫描、挂载点与目标冲突预检
  transfer_http.go        复制与移动的接口入口和作业状态读取
  transfer_copy.go        逐项执行复制与移动、命名策略与跨挂载点处理
  file_channel.go         Agent WSS 文件通道及同步请求转发
  file_agent_handler.go   Agent 目标端复用本机文件处理器
ssl/
  ssl.go                  证书列表/详情、统计与节点校验
  issue.go / actions.go   签发参数构建、续期/重签/吊销/删除/取消
  preflight.go / deploy.go 签发预检、部署与取消部署
  settings.go             acme.sh 管理、ACME 账户设置
  credentials.go          DNS 提供商与凭据管理
  agent.go                Agent 证书状态读取与上报
  ssl_local.go            本机 SSL 任务执行、取消注册表与秘密注入
  ssl_file.go             证书文件查看/下载与 Agent 读取请求
  pending_store.go        证书文件请求登记簿接线（批量上限、惰性创建、关闭）
    monitoring/
  handler.go              Monitoring routes Handler, sample-interval constant and required Store interface
  status.go               节点监控状态（采集开关、sample interval、data coverage、retention、storage_bytes）
  trends.go               Historical trend query (range/interval) and CSV export
  cleanup.go              Manual fold/drop run（「立即清理」）
  agent_channel.go        Agent 请求读取与批量限制（每次领取 ≤5，等待超时 504），登记表在 pending_store.go
  pending_store.go        控制中心侧挂起请求登记表：唤醒、投递、超时与关闭
      routes.go / apidoc.go   Route registration and swag response types
    alertemail/              Node SMTP alert-email settings, test sends and Agent pull channel
    firewall/                节点防火墙状态、规则变更与启停、Agent 请求通道与挂起请求接线
terminal/
  terminal.go             连接与会话模型、节点注册表、限额常量、节点守卫与会话清理
  terminal_agent.go       Agent 终端 WebSocket：握手与旧连接替换、心跳凭据复核、输出回传
  terminal_browser.go     浏览器终端 WebSocket：认证与配额校验、输入/resize 转发、关闭
  terminal_local.go       本机 PTY 启动与读写
httpguard/                可信代理 TLS 判断、Origin 检查与 Bearer 解析
pending/                  功能共用的 Agent 挂起请求登记表（唤醒、投递、超时、关闭），统一 req_ ID、
                          默认等待上限与「节点未响应/请求已取消/服务已退出」错误；功能包只提供各自的
                          请求与结果类型、批量上限与 claimed 语义
respond/                  统一 API 错误响应与 JSON 请求体解析
schema/                   HTTP 文档与响应模型（不包含业务行为）
web/                      前端构建产物（embed.FS），不要手工编辑
internal/testkit/         功能集成测试的临时数据库、会话、HTTP 请求与模块组装
*_test.go                 服务组装、静态资源与 Swagger 测试
```

约定：处理器方法接收 Gin context，错误统一返回 JSON；新增/修改路由必须同步 swag 注解并运行 `make swagger`。

功能内 HTTP 测试与实现放在同一子包，仅组装所需路由和临时数据库。节点查询测试在 `nodes`，Nginx 安装与服务测试在 `nginx`，分页和失联任务恢复测试在 `tasks`，登录及会话 Cookie 测试在 `auth`。网站 CRUD、配置和连通性测试位于 `websites`，证书管理、部署和文件请求测试位于 `ssl`，注册审批和任务长轮询测试位于 `agents`；这些跨模块测试使用外部测试包和 `internal/testkit`，保留真实任务回报、秘密注入及唤醒回调的覆盖，同时避免功能包循环导入。根包验证生产路由与 Swagger 覆盖、页面认证和嵌入资源。

连接注册表、上传会话和任务取消句柄由各功能模块持有；Agent 挂起请求登记表的通用行为（唤醒、投递、超时、关闭）集中在 `internal/server/pending`，内存后台作业登记表的通用行为集中在 `internal/server/files/jobstore.go`，功能模块只提供各自的请求与作业类型、过期判断和清理动作。跨模块操作通过组装层注入回调：节点停用/删除或凭据撤销会关闭终端和文件连接，网站/Nginx/SSL 入队后通知 Agent 长轮询，SSL 领取任务时注入秘密。功能包不导入根 `server` 包；终端复用 `auth.Handler` 的会话校验，其余跨功能连接通过回调完成。

## internal/storage/ — 持久化

GORM + SQLite（WAL 模式）。`Open` 自动迁移全部模型；`retryOnBusy` 包裹读后写事务以应对 WAL 读→写升级冲突；密钥文件 `<数据库>.secret`（0600）保存 AES-256-GCM 密钥，用于加密 DNS 凭据值。

```text
db.go                     Store 封装、Open、自动迁移、secretKey、retryOnBusy
node.go                   节点元数据、最新资源快照、审批与凭据撤销
auth.go                   管理员账号与会话
agent.go                  Agent 注册凭据、注册与上报
tasks.go                  通用任务模型、入队、领取、日志与状态流转
nginx.go                  Nginx 固定任务入队与冲突校验
website.go                网站记录（proxies/redirects/settings 等 JSON 序列化字段）
website_tasks.go          网站变更入队与任务完成后的回写
website_reachability.go   连通性结果保存
files.go                  节点级文件访问白名单设置（file_settings）
ssl.go                    证书记录与文件状态
ssl_credentials.go        DNS 凭据与 AES-256-GCM 加解密
ssl_settings.go           节点 ACME 设置
ssl_tasks.go              本机任务状态与 SSL 任务完成后的回写
ssl_deployments.go        证书部署与网站 SSL 状态
terminal.go               终端会话元数据（不存输入输出）
alert_email.go            告警邮件配置与节点开关（alert_email、alert_email_settings）
alert_notification.go     告警通知日志与 30 天保留窗口
monitoring_models.go      监控表模型与固定保留策略（MetricHistory、MetricAggregate、MonitorSetting、MetricRetention）
monitoring_settings.go    按节点采集开关，以及历史行所依赖的节点记录
monitoring_append.go      追加一次采样：最新快照、历史明细行、CPU 差值与计数
monitoring_fold.go        过期明细行折叠为小时聚合桶并删除超出保留窗口的数据
monitoring_query.go       读取窗口内的明细与小时聚合，以及覆盖范围
monitoring_convert.go     监控参数解析与把存储行转换为 API 载荷
time.go                   时间字段的统一处理
*_test.go                 存储测试（task_page_test、agent_task_dispatch_test 等）
```

注意空值序列化行为（JSON 字段用 `nonNilStrings` 等保证 `[]` 而非 `null`）；修改模型时考虑自动迁移对既有数据库的影响。

存储按职责拆文件，继续共用 `Store`、模型与事务边界，避免网站、证书部署和任务回写被拆成跨包事务。

## internal/system/ — 本机系统能力

仅 Linux 实现，依赖 `/proc`、`/etc/os-release`、statfs；失败即返回错误，不用不完整数据覆盖快照。

```text
host/local.go             主机信息采集（主机名、OS、CPU、负载、内存、磁盘、运行时间）
nginx/                    detect.go 安装/版本/服务状态检测；build.go 构建参数；
                          nginx.go dnf/yum 安装与服务操作
website/
  website.go              WebsiteManager.Apply：配置应用、nginx -t 与 reload
  validate.go             域名、代理/重定向规则与目标、以及「代理配置」能力（缓存、压缩、访问控制、认证、WebSocket）校验
  render.go               Nginx 模板、server 块渲染与预览、「代理配置」能力渲染
  config.go               配置文件读写辅助、错误行与实际 proxy_pass 解析
  discovery.go            Nginx 配置/日志目录与 include 发现
  managed.go              托管配置快照、原子写入与回滚
  website_names.go        由域名派生的名字与路径（配置与认证文件名、缓存区与 map 变量名、缓存目录）
  website_cache.go        Nginx prefix 读取、缓存父目录确保与站点缓存目录清空
  website_probe.go        代理目标传输层连通性探测（TCP / UNIX Socket）
  apr1.go                 apr1 MD5 密码散列
acme/                     acme.go 管理器与常量；detect.go 环境检测；
                          install.go 安装/升级/账户设置；certificates.go 证书操作；
                          files.go 证书文件解析；command.go 命令执行与输出处理
files/files.go            目录读取、属性、挂载点、PathWithin 与原子文本读写
firewall/                 firewalld 状态与区域读取、规则校验、固定 systemctl 启停与双层写入
各包 *_test.go            随实现迁移的采集、渲染与系统操作测试
```

旧 `internal/system` 根包实现与兼容转发层已移除，调用方直接依赖对应功能子包。`internal/platform/osrelease` 读取发行版信息，`internal/platform/commandutil` 格式化命令执行错误，避免系统功能包相互承担公共基础职责。

## pkg/types/ — 共享 API 类型

控制中心与 Agent 运行时共用，只放纯数据结构：

```text
node.go                   Node、Metrics、Nginx、AcmeStatus
monitoring.go             MetricHistory/MetricAggregate/MonitorSetting, append/fold/prune and CPU delta
website.go                Website、代理/重定向规则、任务载荷
ssl.go                    证书、签发请求、DNS 提供商、文件上报结构
task.go                   AgentTask、任务类型常量、领取/回报结构
files.go                  文件列表、新建、重命名、删除、属性、设置结构
monitoring.go             节点监控状态、trend samples and Agent report structures
alert_email.go            告警邮件配置、测试记录、Agent pull-channel 请求与回报结构
firewall.go               防火墙状态、规则、变更与启停请求、Agent 回报结构
agent_protocol.go         Agent 心跳能力常量（含 firewall-state）
```

修改这里的字段属于 API 变更：同步处理器、前端 `frontend/src/lib/types/`、swag 注解与测试。

## pkg/email/ — SMTP 提交客户端

告警邮件使用的最小 SMTP 客户端，无第三方依赖：`email.go` 实现隐式 TLS、STARTTLS 与明文直连及 `AUTH LOGIN` 提交（`Send` 的拨号与整个会话共用 `SendTimeout` 和调用方截止中较早的一个；STARTTLS 后以升级后的 EHLO 判断认证能力），`validate.go` 校验 `Target` 并生成测试邮件主题、正文与摘要。控制中心本机测试发送与 Agent 节点上的发送共用此包。

```text
email.go                  连接、TLS/STARTTLS、EHLO/AUTH/MAIL/RCPT/DATA 会话与错误文案
validate.go               Target 校验、默认端口、测试邮件文本与摘要
*_test.go                 STARTTLS 后认证能力与整体截止时间的协议层测试
```

## frontend/ — 前端

Svelte 5 + Vite + TypeScript。SPA 由 `App.svelte` 按 `window.location` 路径选择页面组件（无路由库）；构建产物复制到 `internal/server/web/` 由 Go 嵌入。

```text
src/main.ts               入口，挂载 App
src/App.svelte            路径分发、登录态门控、整体布局
src/app.css               全局样式与主题变量（白天/黑夜/跟随系统）
src/pages/                页面级组件，一页一文件：
  Login / Overview / Nodes / NodeDetail / Settings
  Websites / WebsiteEdit（?tab= 分区：domains、url-proxy、redirect、config）
  SSLCertificates / SSLCertDetail / TaskLogs / Terminal / NodeFiles / NodeMonitoring / NodeAlertEmails / NodeFirewall
src/lib/api/              按域划分的 fetch 封装：client（基础与错误处理）、
                           auth、nodes、agents、websites、ssl、tasks、files、monitoring、alertEmail
src/lib/types/            与 pkg/types 对应的 TypeScript 类型
src/lib/components/
  layout/                 AppShell、Sidebar、Topbar、Breadcrumb、NodeShell、
                           AccountMenu、ThemeControl、PageHeading
  ui/                     ErrorBanner 通用页面错误横幅
  dashboard/              HostCard、MetricCard、NodeInfoPanel、ServiceStatusPanel
  files/                  FileCreateModal、FileDeleteModal、FileEditorModal、
                          FileUploadModal
  websites/               ProxyRules、RedirectRules、ConfigEditor、WebsiteSettings、WebsiteFilters
                          （WebsiteEdit 的 URL 代理、重定向、配置文件与代理配置分区）；
                          settingsDraft.ts 提供代理配置分区共享草稿与校验
src/lib/stores/theme.ts   主题状态
src/lib/utils/format.ts   字节、时长与日期时间格式化
src/lib/utils/refresh.ts  startAutoRefresh 页面自动刷新周期管理
src/lib/utils/fileEditor.ts 文件编辑器辅助函数
vite.config.ts            构建配置（含开发代理）
```

工作流：`make frontend`（npm ci + build + 复制产物）、`make frontend-check`（svelte-check）。页面应与 `docs/mockups/` 的 SVG 设计稿保持同步。

## docs/

```text
docs/apidoc.go 所在包之外：
  docs.go / swagger.json  swag 生成产物（make swagger，随代码提交）
  mockups/                页面 SVG 设计稿，按分区存放：control-center、
                          overview、websites、ssl、tasks、terminal、files、
                          monitoring、security
  tests/                  手工/集成验证记录（如 test-http-services.md）
  project-structure.md    本文档
```

## deploy/ 与打包

```text
deploy/server.json5             控制中心配置示例
deploy/agent.json5              Agent 配置示例
deploy/host-hive-server.service systemd 单元（控制中心）
deploy/host-hive-agent.service  systemd 单元（Agent）
deploy/*.spec                   RPM spec
Dockerfile.build                多阶段构建：builder（编译+RPM）/ artifacts（导出）
Makefile                        build-image / binary / rpm / package / clean，
                                以及 frontend、frontend-check、swagger
```

`make package` 通过容器构建导出二进制与 RPM 到 `dist/`；`VERSION` 取自 `git describe`。

## 常见改动路径速查

- 新增管理 API：`internal/server/<功能>` 处理器与路由 + 必要的组装层接线 + swag 注解 + 存储方法（internal/storage）+ `pkg/types` 类型 + 处理器/存储测试 + `make swagger` + 前端 `lib/api` 与页面。
- 新增 Agent 任务类型：`pkg/types/task.go` 常量 + `internal/agent/tasks.go` 注册执行器 + 对应功能执行文件 + 控制中心入队处 + 任务日志展示。
- 修改网站 Nginx 渲染：`internal/system/website` + 对应测试 + 必要时同步设计稿 SVG。
- 修改前端页面：`frontend/src` + `make frontend` + `make frontend-check` + `go build -o /tmp/opencode/host-hive ./cmd` 验证嵌入；涉及交互时用 Playwright 验证关键路径。
- 修改数据模型：GORM 模型 + 自动迁移验证 + 存储测试 + 检查 JSON 字段空值序列化。

提交前：`go test ./...` 与 `git diff --check`；提交信息遵循 `AGENTS.md` 的 Conventional Commits 要求。
