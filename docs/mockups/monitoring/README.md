# 监控：设计与实现

对应节点监控页 `/nodes/:id/monitoring`，展示按节点采集的历史指标趋势。

## 设计稿

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-monitoring.svg`](node-monitoring.svg) | 监控页：「监控采样」状态（采集开关、采样间隔、数据覆盖、保留策略、存储占用）与开关行为说明，按节点「开关监控」，时间范围 1h/6h/24h/7d，四个趋势图（CPU 使用率、系统负载、内存、根分区，含阈值线、峰值标记、节点离线灰白缺口、悬浮采样详情），「指标快照与变化」对比表，「趋势数据 CSV」导出与「立即清理」。「网站访问数」为「即将支持」占位。 | 已实现。「网站访问数」未实现，保持占位。 |

## 设计方案

- 监控是**按节点的历史指标**，独立于节点详情的实时快照：每 30 秒采样，在写入最新快照的同一事务后追加该节点的历史明细行。
- 保留策略固定两级：明细保留 24 小时，更早的行自动折叠为 1 小时聚合桶、保留 7 天；折叠/清理从追加路径和「立即清理」触发。两个保留值由接口返回（`storage.MetricRetention()`），页面不硬编码。
- **CPU 使用率由相邻样本的 `/proc/stat` 累计计数器差分计算**；无法计算时（首样本、缺字段、重启后计数器倒退）留 NULL，趋势中绘制缺口，绝不伪造 0。
- 图表用内联 SVG 绘制，不引入图表库；宽屏三列布局，窄屏自动减少列数；未采样时段留白，节点离线画灰白缺口。
- 数据源按节点类型分流：本机节点历史在主库；Agent 节点历史保存在该节点自己的 SQLite 文件，控制中心经 pull channel 读取。

## 实现方案

### 前端

- 页面：`frontend/src/pages/NodeMonitoring.svelte`（内联 SVG 图表、状态卡、趋势图、对比表、导出与清理）。
- 组件：`lib/components/layout/NodeShell.svelte`、`lib/components/ui/ErrorBanner.svelte`。
- API 封装：`lib/api/monitoring.ts`、`nodes.ts`。类型：`lib/types/monitoring.ts`。

### 后端

- `internal/server/monitoring`：路由与 Handler（`handler.go`、`routes.go`、`apidoc.go`）、节点监控状态（`status.go`）、历史趋势查询与 CSV 导出（`trends.go`）、手动折叠/清理（`cleanup.go`）、Agent 请求读取与批量限制（`agent_channel.go`，每次领取 ≤5，等待超时 504）、挂起请求登记表（`pending_store.go`）。
- 采样在 `internal/server/handler.go` 的 30 秒后台循环中触发，调用存储层追加。

### 存储

- `internal/storage/monitoring_models.go`：监控表模型与固定保留策略（`MetricHistory`、`MetricAggregate`、`MonitorSetting`、`MetricRetention`）。
- `monitoring_settings.go`：按节点采集开关；`monitoring_append.go`：追加一次采样（最新快照、历史明细行、CPU 差值与计数）；`monitoring_fold.go`：过期明细折叠为小时聚合桶并删除超窗数据；`monitoring_query.go`：读取窗口内明细与聚合及覆盖范围；`monitoring_convert.go`：参数解析与存储行转 API 载荷。

### Agent 侧

- `internal/agent/monitoring.go`：监控历史采集与 pull-channel status/trends/cleanup/switch 读回（共用库由 `internal/agent/runtime.go` 打开）。Agent 节点的历史保存在该节点的 `metrics_database` SQLite 文件（默认 `/var/lib/host-hive/agent-metrics.db`），控制中心不保存副本。
- 读取经既有任务长轮询唤醒的 pull channel（`internal/server/pending`）：下发请求唤醒挂起轮询，等待 20 秒超时返回 504。

### 关键 API

`GET /api/nodes/:id/monitoring/status`（采集开关、采样间隔、数据覆盖、保留、存储占用）、`PUT /api/nodes/:id/monitoring`（采集开关）、`GET /api/nodes/:id/monitoring/trends?range=1h|6h|24h|7d[&interval=raw|hour]`、`GET /api/nodes/:id/monitoring/export?format=csv`、`POST /api/nodes/:id/monitoring/cleanup`。完整清单见根 `README.md` 的「HTTP API」。

共享类型在 `pkg/types/monitoring.go`（`MetricHistory`/`MetricAggregate`/`MonitorSetting`、trend samples 与 Agent 上报结构）。图中的采样数字、覆盖时间与存储占用均为示例。