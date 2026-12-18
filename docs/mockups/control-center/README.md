# 控制中心：设计与实现

对应控制中心（本机控制台）页面：本机总览 `/` 与节点管理 `/nodes`。

## 设计稿

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`local-dashboard.svg`](local-dashboard.svg) | 本机总览 `/`：本机节点卡片（节点 ID、主机名、操作系统、架构、连接类型），资源使用（处理器型号与主频、1/5/15 分钟负载、内存、根分区磁盘），节点信息与服务状态（健康检查、每 30 秒自动刷新、手动刷新）。 | 已实现。侧边栏「任务记录」「监控」「操作审计」为占位导航（即将支持）。图中「节点能力：metrics」「此版本仅展示本机只读信息」等文案是早期设计示例，当前能力以 README 和代码为准。 |
| [`node-enrollment.svg`](node-enrollment.svg) | 「添加节点」弹窗（从节点管理页「＋ 添加节点」打开）：单次/批量凭据类型、是否审批、有效期，生成后一次性显示注册 token 与可复制的 agent 命令，凭据列表（默认最近 5 条、可展开全部、撤销、已使用状态）。 | 已实现。对应 `POST /api/agents/enrollment` 等接口；单次凭据注册一次即失效，批量凭据可重复注册直至过期或撤销。 |
| [`node-management.svg`](node-management.svg) | 节点管理 `/nodes`：统计卡片（全部/在线/需要关注），待审批 Agent 分区（主机、系统/架构、主机 ID、首次上线，接纳/拒绝），搜索（名称、主机名、IP、ID）与筛选（在线/离线/本机），按最近连接时间排序的节点列表。 | 已实现。接纳后才开始接收并保存资源指标；拒绝的主机断开且后续相同主机 ID 的连接被拒绝。 |

## 设计方案

- 控制中心是单管理员的本地控制台入口。侧边栏 `Sidebar` 提供「本机总览 / 节点管理」两个可用项与「任务记录 / 监控 / 操作审计」占位导航，另有「系统」分组（API 文档、设置）。
- **本机总览**围绕「控制中心所在主机自身的运行状态」：主机卡片、资源使用（处理器、负载、内存、根分区）、节点信息与服务健康，约每 30 秒自动刷新。
- **节点管理**围绕「被管节点的接入与治理」：待审批 Agent 的接纳/拒绝、搜索与筛选、按最近连接时间排序的节点列表。
- 接入采用**注册凭据**模型：单次凭据注册一个节点后立即失效，批量凭据可重复注册直至过期或撤销；凭据仅在生成时一次性显示，提供可复制的 agent 命令。
- 审批前只保存主机标识信息用于识别，不保存资源指标；接纳后才开始接收并持久化指标。

## 实现方案

### 前端

- 页面：`frontend/src/pages/Overview.svelte`（本机总览）、`Nodes.svelte`（节点管理）。
- 组件：`lib/components/dashboard/`（`HostCard`、`MetricCard`、`NodeInfoPanel`、`ServiceStatusPanel`，供本机总览使用）、`lib/components/nodes/PendingNodes.svelte`（待审批列表）、`lib/components/layout/`（`AppShell`、`Sidebar`、`PageHeading`）、`lib/components/ui/ErrorBanner.svelte`。
- API 封装：`lib/api/nodes.ts`、`agents.ts`、`auth.ts`、`client.ts`（基础与错误处理）。类型：`lib/types/node.ts`、`agent.ts`。

### 后端

- `internal/server/nodes`：节点列表/详情/状态与本机快照（`routes.go`：`GET /nodes`、`GET /nodes/:id`、`PUT /nodes/:id/status`、`GET /node/metrics`、`GET /node/`）。
- `internal/server/agents`：注册审批与心跳（`enrollment.go`）、任务领取/回报（`tasks.go`）、长轮询唤醒（`wake.go`，提供 `NotifyTask`/`WakeNode`）。
- `internal/server/auth`：管理员登录/登出/改密、会话 Cookie 与认证中间件。

### 存储

- `internal/storage/node.go`：节点元数据、最新资源快照、审批与凭据撤销。
- `internal/storage/agent.go`：Agent 注册凭据、注册与上报。
- `internal/storage/auth.go`：管理员账号与会话。

### 接入流程

Agent 携带凭据发起注册（`POST /api/agent/enroll`）→ 进入待审批列表 → 管理员接纳后签发独立凭证 → Agent 每 30 秒心跳并上报资源快照。拒绝的主机被断开，后续相同主机 ID 的连接被拒绝。

### 关键 API

`GET /api/nodes`、`GET /api/nodes/:id`、`PUT /api/nodes/:id/status`、`GET /api/node/metrics`、`GET /api/node/`；`POST /api/agents/enrollment`、`GET /api/agents/enrollment`、`DELETE /api/agents/enrollment/:id`、`GET /api/agents/pending`、`POST /api/agents/pending/:id/approve`、`DELETE /api/agents/pending/:id`、`GET|DELETE /api/agents/:id/credentials`。完整清单见根 `README.md` 的「HTTP API」。