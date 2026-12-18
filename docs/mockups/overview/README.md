# 节点详情：设计与实现

对应节点详情页 `/nodes/:id`，展示当前节点（本机或 Agent）的运行状态与资源快照。

## 设计稿

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-detail.svg`](node-detail.svg) | 节点详情：摘要（节点 ID、主机名、IP 地址、操作系统、架构与连接方式、运行时间），资源使用（处理器、内存、系统磁盘，含「正常 / 注意空间」状态），网站服务（Nginx 安装状态与版本、「管理网站」入口，未安装时提供安装入口），最近操作。 | 已实现。资源为最近一次采集快照，约每 30 秒更新；「网站服务」根据节点是否安装 Nginx 切换展示。 |

## 设计方案

- 节点详情是节点控制台的首页，回答「这台节点现在怎么样」：身份摘要、资源使用、网站服务入口与最近操作。
- 资源使用强调**最近一次采集快照**而非实时值，配合「正常 / 注意空间」状态提示；空间告警按最新快照的占用率判断。
- 「网站服务」区随 Nginx 安装状态切换：已安装展示版本与「管理网站」入口，未安装提供安装引导。
- Agent 节点与本机节点共用此布局，差异只在连接方式与连接状态（按心跳到达时间派生：连接稳定 / 连接异常 / 连接失败）。

## 实现方案

### 前端

- 页面：`frontend/src/pages/NodeDetail.svelte`。
- 组件：`lib/components/layout/NodeShell.svelte`（节点控制台外壳与侧边导航）、`lib/components/ui/ErrorBanner.svelte`。
- API 封装：`lib/api/nodes.ts`、`client.ts`。类型：`lib/types/node.ts`。

### 后端

- `internal/server/nodes`：节点详情与最新快照（`GET /nodes/:id`）。
- `internal/server/handler.go`：30 秒后台采样循环，为本机节点刷新最新资源快照；Agent 节点指标由心跳上报后写入。
- 主机采集在 `internal/system/host/local.go`（主机名、OS、CPU、负载、内存、磁盘、运行时间），依赖 `/proc`、`/etc/os-release` 与 statfs，失败即返回错误、不用不完整数据覆盖快照。

### 存储

- `internal/storage/node.go`：节点元数据与最新资源快照（`Node`、`Metrics`）。
- 共享类型在 `pkg/types/node.go`（`Node`、`Metrics`、`Nginx`、`AcmeStatus`）。

### 关键 API

`GET /api/nodes/:id`（详情与最新快照）、`GET /api/node/metrics`（本机指标）。Nginx 安装状态与服务操作见网站分区。完整清单见根 `README.md` 的「HTTP API」。

图中的资源数字、版本和时间为示例。