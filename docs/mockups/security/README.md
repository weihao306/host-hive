# 安全：设计与实现

对应节点控制台「安全」分组下的「告警通知」页 `/nodes/:id/alert-emails`，按节点维护多套 SMTP 告警邮件配置、手动测试发送与通知日志。「安全」是可折叠分组，子项包括「告警通知」和「防火墙设置」，分组本身没有页面。

## 设计稿

页面分区同步到地址栏 `?tab=`：「邮件配置」（默认）、「通知事件」（禁用占位，`available: false`）、「通知日志」（`?tab=logs`）。

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-alert-notifications.svg`](node-alert-notifications.svg) | 告警通知页整体设计（早期合并稿）：邮件配置、通知事件、通知日志三分区同页。 | 部分实现，作为整体布局参考。当前页面拆分为「邮件配置」与「通知日志」两个可用分区；「通知事件」分区保留为禁用占位（自动告警未接入）。实现细节以下方两稿和代码为准。 |
| [`node-alert-email-settings.svg`](node-alert-email-settings.svg) | 「邮件配置」分区：SMTP 配置列表（配置名称、SMTP 服务器、发件人/收件人数，编辑/设为默认/删除），编辑表单（服务器、端口、加密方式、用户名、密码或授权码、发件人、收件人），测试发送。 | 已实现（「设为默认」除外）。「设为默认」是设计稿示例，当前没有按配置默认的概念，列表操作只有编辑与删除。密码加密保存、接口不回显，更新时留空表示保留原凭据。手动测试发送独立于任务领取执行并写入通知日志（使用已保存配置时）。 |
| [`node-alert-logs.svg`](node-alert-logs.svg) | 「通知日志」分区：按时间窗口（最近 24 小时/7 天/30 天）、通知事件、发送状态、邮件配置与关键词筛选并分页，列表（发送时间、通知事件、收件人、发送状态、说明），打开「通知详情」查看完整原因。 | 已实现。保留最近 30 天（保留天数由接口返回）。当前只有手动测试发送会产生记录；图中「SSL 证书即将到期」「网站上游不可达」「根分区空间不足」等事件是自动告警示例，自动告警尚未接入。 |

## 设计方案

- 告警通知以**节点为中心**：每套 SMTP 配置、通知日志都归属一个节点。配置页的「最近测试记录」用旧版测试记录格式投影通知日志，配合 pull channel 的 `logs` kind，兼容分批升级期间的新旧 Agent；「通知日志」筛选列表需要支持 `notifications`/`notification` kind 的 Agent。
- **自动告警尚未接入**：「通知事件」分区保留为禁用占位，当前只有手动测试发送会产生通知日志记录。`alert_email_settings` 的开关字段（`enabled`/`push_enabled`）是自动告警的预留位。
- 密码安全：SMTP 密码复用 ACME 凭据的 AES-256-GCM 密钥加密保存，接口不返回密码明文；更新时密码留空表示保留原凭据，新密码只在保存时提交。
- 测试发送的行为约束：使用已保存配置时同步写入一条通知日志（事件 `test`）；临时（未保存）配置的直接发送**不落**通知日志记录。
- 通知日志保留最近 30 天（`storage.AlertNotificationRetention()`），过期行在写入新行时清理；保留天数随列表返回，客户端不硬编码。

## 实现方案

### 前端

- 页面：`frontend/src/pages/NodeAlertEmails.svelte`（邮件配置 + 通知日志两分区，`?tab=` 路由）。
- 组件：`lib/components/security/AlertEmailConfigList.svelte`（SMTP 配置列表）、`lib/components/ui/Pagination.svelte`（日志分页）。
- API 封装：`lib/api/alertEmail.ts`、`alertNotification.ts`、`nodes.ts`。类型：`lib/types/alertEmail.ts`、`alertNotification.ts`。

### 后端

- `internal/server/alertemail`：路由（`handler.go`）、配置 CRUD 与节点开关（`config.go`）、通知日志列表/详情（`logs.go`）、手动测试发送（`mailtest.go`）、Agent pull channel（`agent_channel.go`）、挂起请求登记表（`pending_store.go`）。
- 测试发送的唯一实现在 `pkg/email/alerttest.go`：`TargetFromInput`/`TargetFromSaved`（归一化与校验）、`MergeTestOverrides`（请求覆盖、空密码保留已存）、`RunTest`（构建主题/正文、返回 `Summary`）、`TestNotificationEntry`（test 事件行，configID 为空返回 false 即不写日志）、`TestConfigName`、`NodeDescription`、`SplitRecipients`。控制中心处理器与 Agent 只做入口工作（HTTP 状态映射、pull channel 回报、存储写入），不在那里重复解析、发送或记录整形。
- SMTP 提交客户端在 `pkg/email`：`email.go`（隐式 TLS、STARTTLS、明文直连与 `AUTH LOGIN`）、`validate.go`（`Target` 校验、默认端口、测试邮件文本与摘要）、`alerttest.go`（测试发送编排）。控制中心本机测试发送与 Agent 节点上的发送共用此包。

### 存储

- `internal/storage/alert_email.go`：告警邮件配置与节点开关（`alert_email`、`alert_email_settings`）。
- `internal/storage/alert_notification.go`：告警通知日志与 30 天保留窗口（`ListAlertNotifications`/`GetAlertNotification`/`ListAlertEmailTests`）。

### Agent 侧

- `internal/agent/alert_email.go`：告警邮件 pull-channel 请求执行、测试发送与逐条回报。
- Agent 节点的 SMTP 配置与通知日志只保存在该节点的 `metrics_database` SQLite 文件，控制中心不保存副本；读写经既有任务长轮询唤醒的 pull channel 在目标节点执行（`GET|PUT /api/agent/alert-emails`）。
- 请求 kind（`pkg/types/alert_email.go` 常量）：`configs`、`config_create`、`config_update`、`config_delete`、`test`、`logs`、`notifications`、`notification`。配置与测试这类有副作用的请求被领取即移除并必须回报，否则等待中的控制台请求 504；请求载荷带 `remaining_millis` 供 Agent 限制自身耗时。筛选与分页都在目标节点完成。

### 关键 API

`GET|PUT /api/nodes/:id/alert-emails/settings`、`GET|POST /api/nodes/:id/alert-emails`、`PUT|DELETE /api/nodes/:id/alert-emails/:configID`、`POST /api/nodes/:id/alert-emails/test`、`GET /api/nodes/:id/alert-emails/notifications`、`GET /api/nodes/:id/alert-emails/notifications/:logID`、`GET /api/nodes/:id/alert-emails/:configID/tests`。完整清单见根 `README.md` 的「HTTP API」。

图中的配置、收件人和发送记录均为示例。

## 防火墙设置

入口：节点控制台「安全 → 防火墙设置」`/nodes/:id/firewall`。

| 设计稿 | 内容 | 实现状态 |
| --- | --- | --- |
| [端口规则](node-firewall-ports.svg) | 查看、开放及移除区域中的 TCP/UDP 端口或范围。 | 已实现 |
| [IP 规则](node-firewall-sources.svg) | IPv4/IPv6 地址或 CIDR，允许、丢弃或拒绝入站流量。 | 已实现 |
| [端口转发](node-firewall-forwards.svg) | 将 TCP/UDP 入口转发到本机端口或 IPv4 地址。 | 已实现 |

- 按区域显示当前规则，分别标注运行时与永久配置；新增和删除前显示实际影响的规则和区域。
- 首版支持已运行的 firewalld，不自动安装、启动、停用或重载，不接管区域绑定、服务或高级规则。
- 在目标节点读写 firewalld，控制中心不维护规则副本。Agent 通过按节点授权的专用请求通道读写，旧版本显示不可用。操作失败后重新读取规则；请求超时不自动重试。

### 实现方案

- 页面和分区：`frontend/src/pages/NodeFirewall.svelte`；`?tab=ports|sources|forwards`，默认端口规则。选择区域后重新读取该区域；增删确认显示目标节点、区域和规则。
- 控制中心：`internal/server/firewall` 提供 `GET|PUT /api/nodes/:id/firewall`。GET 不传 `zone` 时使用默认区域；PUT 校验同源、明确的区域和结构化规则。
- 执行：`internal/system/firewall` 读写目标节点的 firewalld。Agent 由 `internal/agent/firewall.go` 通过 `GET|PUT /api/agent/firewall` 领取、执行并逐条回报；请求有执行期限，领取后不重复下发。
- 保存：规则由 firewalld 管理，列表合并运行时和永久配置；停止时不显示规则。两层写入不是原子操作，部分失败或超时后应刷新核对。带日志、速率限制等额外条件的富规则不在当前管理范围。
