# Host Hive 项目结构

本文档详细说明 Host Hive 的目录结构、各模块职责与关键实现位置，作为开发指引。功能边界与开发约定以根目录 `AGENTS.md` 为准；本文只描述代码组织，不重复功能细节。

## 总览

```text
cmd/                  程序入口与 Cobra 命令（server / agent / auth）
internal/
  server/             Gin HTTP 服务：路由、处理器、嵌入式前端、Swagger 注解
    web/              Svelte 构建产物（index.html + assets/），由 embed.FS 嵌入
  storage/            GORM SQLite 持久化：模型、迁移、查询
  system/             Linux 本机能力：主机采集、Nginx、acme.sh、文件系统
pkg/types/            控制中心与 Agent 共享的 API 数据结构（纯类型，无逻辑）
frontend/             Svelte 5 + Vite + TypeScript 前端源码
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
                          注册、心跳与指标上报（30 秒周期）、任务长轮询领取
                          （wait 参数 + 唤醒 + 回退轮询）、固定任务执行器注册表、
                          WSS 终端会话（creack/pty + gorilla/websocket）。
  cmd_agent_ssl.go        Agent 侧 SSL/acme.sh 任务执行：acme.* 与 ssl.* 任务
                          处理、证书文件解析上报（ParseCertificateFiles）、
                          证书文件读取通道（GET/PUT /api/agent/ssl/files）。
  cmd_auth.go             `host-hive auth`：管理员账号的初始化/改密等 CLI 操作。
  *_test.go               命令级测试（含 terminal_test.go）。
```

新增能力时：控制中心侧功能进 `internal/server`，Agent 侧执行逻辑进 `cmd/command/cmd_agent*.go`，共享请求/响应结构进 `pkg/types`。

## internal/server/ — HTTP 服务

Gin 路由集中在 `handler.go` 的 `Server` 上注册；页面路由（`requirePageAuth`）全部返回嵌入的 `index.html`，由前端 SPA 按路径渲染；API 路由挂在 `/api` 下（`requireAPIAuth`），`/api/agent/*` 使用 Agent Bearer 凭证。Swagger 注解写在处理器上，`apidoc_test.go` 比对路由与文档覆盖（纯页面路由登记在 `uiOnlyRoutes`）。

```text
handler.go                Server 结构、路由注册、后台采样循环（30 秒）、
                          嵌入静态资源与页面路由、认证中间件
apidoc.go                 swag generalInfo（make swagger 的入口注解）
auth.go                   管理员登录/登出/改密、会话 Cookie
node.go                   节点列表/详情/停用/删除、Nginx 安装与服务操作
agent.go                  Agent 注册审批、心跳上报、任务领取/回报、
                          网站连通性上报、终端 WSS 接入
agent_task_wake.go        即时任务入队后唤醒挂起长轮询的机制
website.go                网站 CRUD、启停
website_settings.go       网站设置（域名别名、日志、Rewrite 等基础配置）
website_config.go         站点配置文件直读/直写（custom_config，nginx -t 校验）
website_cache.go          代理缓存清理
website_reachability.go   代理目标连通性探测结果记录与展示
  files.go                  文件浏览、设置、下载与本机文本编辑 API
  file_mutations.go         文件夹/文件/软链接创建与同父目录重命名，
                            白名单复核及旧路径引用报告
  file_delete.go            删除预检、敏感确认、递归永久删除及部分失败结果
  file_upload.go            本机与 Agent 分块上传会话和原子发布
  file_channel.go           Agent WSS 文件通道及同步请求转发
  file_agent_handler.go     Agent 目标端复用本机文件处理器
ssl.go                    SSL 证书签发/续期/吊销/部署、acme 管理、ACME 设置
ssl_local.go              本机节点 SSL 任务的后台 goroutine 执行与取消注册表
ssl_file.go               证书文件查看/下载（本机读盘，Agent 走内存读取通道）
terminal.go               Web 终端会话管理
web/                      前端构建产物（embed.FS），不要手工编辑
*_test.go                 处理器测试，按功能文件一一对应
```

约定：处理器方法接收 Gin context，错误统一返回 JSON；新增/修改路由必须同步 swag 注解并运行 `make swagger`。

## internal/storage/ — 持久化

GORM + SQLite（WAL 模式）。`Open` 自动迁移全部模型；`retryOnBusy` 包裹读后写事务以应对 WAL 读→写升级冲突；密钥文件 `<数据库>.secret`（0600）保存 AES-256-GCM 密钥，用于加密 DNS 凭据值。

```text
db.go                     Store 封装、Open、自动迁移、secretKey、retryOnBusy
node.go                   节点元数据与最新资源快照
auth.go                   管理员账号、会话、Agent 注册凭据与节点凭证
website.go                网站记录（proxies/redirects/settings 等 JSON 序列化字段）
files.go                  节点级文件访问白名单设置（file_settings）
ssl.go                    证书、部署、DNS 凭据（值加密存储）
terminal.go               终端会话元数据（不存输入输出）
time.go                   时间字段的统一处理
*_test.go                 存储测试（task_page_test、agent_task_dispatch_test 等）
```

注意空值序列化行为（JSON 字段用 `nonNilStrings` 等保证 `[]` 而非 `null`）；修改模型时考虑自动迁移对既有数据库的影响。

## internal/system/ — 本机系统能力

仅 Linux 实现，依赖 `/proc`、`/etc/os-release`、statfs；失败即返回错误，不用不完整数据覆盖快照。

```text
local.go                  主机信息采集（主机名、OS、CPU、负载、内存、磁盘、运行时间）
nginx.go                  Nginx 安装/版本/服务状态检测，dnf/yum 安装与服务操作
website.go                站点 server 块生成与写入 host-hive-<域名>.conf、nginx -t、reload
website_settings.go       访问日志、别名等设置的渲染
website_probe.go          代理目标传输层连通性探测（TCP / UNIX Socket）
acme.go                   acme.sh 安装/升级/签发/续期/吊销、--install-cert 落盘
apr1.go                   apr1 MD5 密码散列（Basic 认证预留）
files.go                  文件浏览：ListDirectory/ReadFileEntry/DirectorySummary/
                          MountInfo，白名单 PathWithin 校验与符号链接解析
*_test.go                 采集与渲染逻辑测试
```

## pkg/types/ — 共享 API 类型

控制中心与 Agent 共用（Agent 命令直接 import），只放纯数据结构：

```text
node.go                   Node、Metrics、Nginx、AcmeStatus
website.go                Website、代理/重定向规则、任务载荷
ssl.go                    证书、签发请求、DNS 提供商、文件上报结构
task.go                   AgentTask、任务类型常量、领取/回报结构
  files.go                  文件列表、新建、重命名、删除、属性、设置结构
```

修改这里的字段属于 API 变更：同步处理器、前端 `frontend/src/lib/types/`、swag 注解与测试。

## frontend/ — 前端

Svelte 5 + Vite + TypeScript。SPA 由 `App.svelte` 按 `window.location` 路径选择页面组件（无路由库）；构建产物复制到 `internal/server/web/` 由 Go 嵌入。

```text
src/main.ts               入口，挂载 App
src/App.svelte            路径分发、登录态门控、整体布局
src/app.css               全局样式与主题变量（白天/黑夜/跟随系统）
src/pages/                页面级组件，一页一文件：
  Login / Overview / Nodes / NodeDetail / Settings
  Websites / WebsiteEdit（?tab= 分区：domains、url-proxy、redirect、config）
  SSLCertificates / SSLCertDetail / TaskLogs / Terminal / NodeFiles
src/lib/api/              按域划分的 fetch 封装：client（基础与错误处理）、
                          auth、nodes、agents、websites、ssl、tasks、files
src/lib/types/            与 pkg/types 对应的 TypeScript 类型
src/lib/components/
  layout/                 AppShell、Sidebar、Topbar、Breadcrumb、NodeShell、
                          AccountMenu、ThemeControl、PageHeading
  dashboard/              HostCard、MetricCard、NodeInfoPanel、ServiceStatusPanel
  files/                  FileCreateModal、FileDeleteModal、FileEditorModal、
                          FileUploadModal
src/lib/stores/theme.ts   主题状态
src/lib/utils/format.ts   字节、时长等格式化
vite.config.ts            构建配置（含开发代理）
```

工作流：`make frontend`（npm ci + build + 复制产物）、`make frontend-check`（svelte-check）。页面应与 `docs/mockups/` 的 SVG 设计稿保持同步。

## docs/

```text
docs/apidoc.go 所在包之外：
  docs.go / swagger.json  swag 生成产物（make swagger，随代码提交）
  mockups/                页面 SVG 设计稿，按分区存放：control-center、
                          overview、websites、ssl、tasks、terminal、files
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

- 新增管理 API：`internal/server` 处理器 + 路由（handler.go）+ swag 注解 + 存储方法（internal/storage）+ `pkg/types` 类型 + 处理器/存储测试 + `make swagger` + 前端 `lib/api` 与页面。
- 新增 Agent 任务类型：`pkg/types/task.go` 常量 + `cmd/command/cmd_agent*.go` 注册执行器 + 控制中心入队处 + 任务日志展示。
- 修改网站 Nginx 渲染：`internal/system/website*.go` + 对应测试 + 必要时同步设计稿 SVG。
- 修改前端页面：`frontend/src` + `make frontend` + `make frontend-check` + `go build ./cmd` 验证嵌入；涉及交互时用 Playwright 验证关键路径。
- 修改数据模型：GORM 模型 + 自动迁移验证 + 存储测试 + 检查 JSON 字段空值序列化。

提交前：`go test ./...` 与 `git diff --check`；提交信息遵循 `AGENTS.md` 的 Conventional Commits 要求。
