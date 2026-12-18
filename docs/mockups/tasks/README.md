# 任务：设计与实现

对应节点任务日志页 `/nodes/:id/tasks`，查看当前节点下发任务的执行记录与输出。任务由其他功能（网站、SSL、Nginx）产生，本页是只读的查看入口。

## 设计稿

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-task-logs.svg`](node-task-logs.svg) | 任务日志列表：统计卡片（全部/成功/失败/正在执行），搜索任务名或任务 ID，状态筛选，任务记录列表（任务名称/ID、执行时间、结束时间），「导出日志」。 | 已实现。任务记录由服务端分页，支持搜索、状态筛选和跳页；导出包含当前筛选条件下的全部任务（逐页拉取，不只当前页）。 |
| [`node-task-log-view.svg`](node-task-log-view.svg) | 任务日志详情弹窗：任务状态（含正在执行），执行输出流，「回到底部」；执行中任务自动增量读取日志，空日志显示「（暂无日志输出）」。 | 已实现。执行中的任务按 offset 增量读取；点击任务自动刷新输出。 |

## 设计方案

- 任务日志是**跨功能的操作审计视图**：Nginx 安装与服务操作、网站变更、SSL 签发/续期/吊销/部署、acme.sh 管理等都以固定任务下发，统一在此查看。
- 任务名为中文「操作 + 域名/acme.sh」，便于在列表中直接识别操作对象。
- 执行中的任务需要**增量读取日志**：按 offset 拉取新增输出并自动刷新，空日志有明确占位文案，不虚构内容。
- 导出面向「当前筛选条件下的全部任务」，逐页拉取而非只导出当前页，避免遗漏。
- 失联任务的恢复：开始超过 10 分钟的运行中任务可由管理员确认结束后重新下发（fail-stale），避免任务卡死。

## 实现方案

### 前端

- 页面：`frontend/src/pages/TaskLogs.svelte`（列表、筛选、分页、导出）。
- 组件：`lib/components/tasks/TaskLogModal.svelte`（日志详情弹窗）、`lib/components/ui/Pagination.svelte`（分页）、`ErrorBanner.svelte`。
- API 封装：`lib/api/tasks.ts`、`nodes.ts`。类型：`lib/types/task.ts`。

### 后端

- `internal/server/tasks`：任务列表/详情、分页与失联任务处理（`routes.go`：`GET /nodes/:id/tasks`、`GET /nodes/:id/tasks/:taskID`、`POST /nodes/:id/tasks/:taskID/fail-stale`）。
- 任务的产生方在各自功能包：`internal/server/websites`（网站变更）、`internal/server/ssl`（证书操作）、`internal/server/nginx`（Nginx 安装/服务），均经 `internal/storage` 的任务模型入队。

### 存储

- `internal/storage/tasks.go`：通用任务模型、入队、领取、日志与状态流转。
- 任务状态常量在 `pkg/types/task.go`（`AgentTaskStatus*`），任务类型常量（`website.apply`、`ssl.issue`、`nginx.install` 等）也在该文件导出。

### Agent 侧

- Agent 通过 `GET /api/agent/tasks/next?wait=<秒>` 长轮询领取任务（`internal/server/agents/tasks.go`），执行后经 `PUT /api/agent/tasks/:taskID` 与 `.../log` 回报状态与日志；即时任务入队后会唤醒该节点挂起的请求，后台任务由 Agent 自然轮询领取。

### 关键 API

`GET /api/nodes/:id/tasks`（分页 + 搜索 + 状态筛选）、`GET /api/nodes/:id/tasks/:taskID`（详情，支持按 offset 增量读取日志）、`POST /api/nodes/:id/tasks/:taskID/fail-stale`（确认结束失联任务）。完整清单见根 `README.md` 的「HTTP API」。

图中的任务名、包名和输出均为示例。