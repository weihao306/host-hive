# 安全：设计与实现

对应节点控制台「安全」分组下的「告警通知」页 `/nodes/:id/alert-emails`，按节点维护多套 SMTP 告警邮件配置、手动测试发送与通知日志。「安全」是可折叠分组，子项包括「告警通知」「防火墙设置」和「SSH 管理」，分组本身没有页面。

## 设计稿

页面分区同步到地址栏 `?tab=`：「邮件配置」（默认）、「通知事件」（禁用占位，`available: false`）、「通知日志」（`?tab=logs`）。

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-alert-notifications.svg`](node-alert-notifications.svg) | 告警通知页整体设计（早期合并稿）：邮件配置、通知事件、通知日志三分区同页。 | 部分实现，作为整体布局参考。当前页面拆分为「邮件配置」与「通知日志」两个可用分区；「通知事件」分区保留为禁用占位（自动告警未接入）。实现细节以下方两稿和代码为准。 |
| [`node-alert-email-settings.svg`](node-alert-email-settings.svg) | 「邮件配置」分区：SMTP 配置列表（配置名称、SMTP 服务器、发件人/收件人数，编辑/设为默认/删除），编辑表单（服务器、端口、加密方式、用户名、密码或授权码、发件人、收件人），测试发送。 | 已实现（「设为默认」除外）。「设为默认」是设计稿示例，当前没有按配置默认的概念，列表操作只有编辑与删除。密码加密保存、接口不回显，更新时留空表示保留原凭据。手动测试发送独立于任务领取执行并写入通知日志（使用已保存配置时）。 |
| [`node-alert-logs.svg`](node-alert-logs.svg) | 「通知日志」分区：按时间窗口（最近 24 小时/7 天/30 天）、通知事件、发送状态与关键词筛选并分页，列表（发送时间、通知事件、收件人、发送状态、说明），打开「通知详情」查看完整原因。 | 已实现。保留最近 30 天（保留天数由接口返回）。当前只有手动测试发送会产生记录；图中「SSL 证书即将到期」「网站上游不可达」「根分区空间不足」等事件是自动告警示例，自动告警尚未接入。 |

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
- 支持已运行 firewalld 的启停，不自动安装、重载或修改开机自启，不接管区域绑定、服务或高级规则。状态徽标旁的开关仅在节点能力明确支持时可用；开启可能阻断管理连接，关闭可能暴露服务，操作前要求确认。
- 状态查询与规则查询分离：页面加载先读取最新状态观测（观测过期时徽标标记「待刷新」并有界重查），状态为运行中时再实时加载区域与规则；规则读取失败只提供「重新读取规则」，不要求重试启停。
- 启停点击后立即显示「启动中…／停止中…」并禁止重复点击与规则写入；节点实时核验目标状态后立即确认，开关立即更新，规则另行加载；超时或断连显示「结果待核对」：页面不重发命令，改为实时查询状态核对实际结果，与目标不一致或查询失败时提供「重新核对」按钮。停止时保留草稿但隐藏规则。
- 在目标节点读写 firewalld，控制中心不维护规则副本。Agent 通过按节点授权的专用请求通道读写，只有同时具备 firewall 和 firewall-state 能力的旧版兼容节点才下发启停；旧版本仍可查看及编辑规则，但开关显示不可用，且不支持分离查询时页面按旧契约读取完整状态。Agent 每 30 秒探测运行状态，由单个后台写入流程按观测顺序合并持久化到节点本地数据库；周期采样在探测前捕获观测序号，不能覆盖探测期间出现的确认结果。

### 实现方案

- 规则写入失败后保留草稿与错误，只发 GET 核对。刷新、「刷新并核对」和「重新读取规则」都必须读回原区域规则才恢复写入，合法的空列表也算成功。切换区域可浏览其他规则，点「核对原区域」返回核对；原区域明确不存在且默认区域成功读回后才清空旧草稿，提示重新填写。
- 端口转发分别校验「入口端口」与「目标端口」：空白提示「请填写入口端口」或「请填写目标端口」，范围、越界或非数字提示对应字段「必须为 1–65535 的单个端口」。普通入站端口支持范围。

- 页面和分区：`frontend/src/pages/NodeFirewall.svelte`；`?tab=ports|sources|forwards`，默认端口规则。状态徽标旁提供 `role=switch` 的启停控件，缺少能力字段时禁用；选择区域后重新读取该区域；增删及启停确认显示目标节点和风险提示。状态查询、启停动作与规则加载为三个独立关注点：状态观测（`view=state`）过期时标记「待刷新」并有界重查，规则（`view=rules`）在状态为运行中时加载，读取失败只提供「重新读取规则」；启停执行中显示「启动中…／停止中…」并禁止重复点击与规则写入，确认后开关立即更新，超时或断连显示「结果待核对」并实时查询状态核对（具备 `firewall-view` 能力时用 `view=state&fresh=1` 绕过观测缓存，旧版 Agent 用完整查询），不重发命令，核对不一致或查询失败时提供「重新核对」按钮，开关标签显示「待核对」。不具备 `firewall-view` 能力的旧版 Agent 按旧契约完整状态查询并同时充当状态与规则视图。
- 控制中心：`internal/server/firewall` 提供 `GET|PUT /api/nodes/:id/firewall` 和管理员会话、同源校验的 `PUT /api/nodes/:id/firewall/state`。GET 不传 `zone` 时使用默认区域；`view=state` 只回报最新状态观测（含 `observed_at` 与 `needs_refresh`），`view=rules` 实时读取区域与规则，省略 `view` 保持旧契约并实时读取区域与规则；分离查询需要 Agent `firewall-view` 能力，否则返回 503；`view=state` 组合 `fresh=1` 绕过观测缓存实时核验节点状态（取值非法或用于其他查询模式返回 400），需要 Agent `firewall-state-fresh` 能力，否则返回 503。规则 PUT 校验同源、明确的区域和结构化规则；启停请求使用 `running` 布尔值，关键路径只到「实时核验目标状态」，响应为仅确认状态（只带 `state`），规则由前端另行加载。
- 执行：`internal/system/firewall` 读写目标节点的 firewalld，启停固定执行 `systemctl --no-ask-password start|stop firewalld.service`，不使用 shell、提权或 enable/disable；仅确认模式（`SetRunningConfirm`）在目标状态一致时直接返回，否则执行与完整启停相同的命令与失败语义，但完成后只实时核验目标状态、不读取区域与规则。`not_installed` 需要 firewall-cmd 二进制缺失与 systemd 确认 unit 未加载（`LoadState=not-found`）同时成立，缺任一条证据判定为 `unavailable`。Agent 由 `internal/agent/firewall.go` 通过 `GET|PUT /api/agent/firewall` 领取、执行并逐条回报；启停确认后发布进程内观测并立即回报，SQLite 落盘由 `internal/agent/firewall_state.go` 的单个后台写入流程按观测顺序合并持久化（周期采样在探测前捕获观测序号，探测期间出现的确认结果不被覆盖），请求有执行期限，领取后不重复下发，同时携带规则变更与启停时拒绝冲突请求。
- 保存：规则由 firewalld 管理，列表合并运行时和永久配置；停止时不显示规则。Agent 防火墙状态只保存在节点本地数据库（`node_id`、`state`、`observed_at`、`last_error`），启动时用最新记录播种进程内观测；两层写入不是原子操作，部分失败或超时后应刷新核对。带日志、速率限制等额外条件的富规则不在当前管理范围。

## SSH 管理

入口：节点控制台「安全 → SSH 管理」`/nodes/:id/ssh`。页面顶部固定展示 SSH 服务状态和最近 24 小时登录概览；基本设置、账号与公钥、登录日志三个页签分别对应 `?tab=settings|accounts|logs`。配置变更使用独立的「变更确认与回退」流程，不在基本设置页直接提交。

| 设计稿 | 内容 | 实现状态 |
| --- | --- | --- |
| [基本设置](node-ssh-settings.svg) | 当前生效值与修改草稿分开展示，包含监听端口、密码登录、公钥登录和 root 登录策略。 | 待实现 |
| [账号与公钥](node-ssh-accounts.svg) | 本地系统账号、登录限制、最近成功登录，以及选定账号的 AuthorizedKeysFile 公钥导入与移除。 | 待实现 |
| [登录日志](node-ssh-logs.svg) | 按时间、结果、账号和来源 IP 筛选，列表显示认证方式和归一化原因，详情展示失败原因。 | 待实现 |
| [变更确认与回退](node-ssh-change.svg) | 试运行倒计时、重新登录检查清单、确认保留与节点独立回退。 | 待实现 |

- 服务状态、开机自启和实际监听分别核对；状态读取失败时显示「不可用」或「待核对」，不把未知值写成 0。
- 配置变更先预检候选配置、实际监听和端口冲突，再试运行 3 分钟；服务健康、端口可达或 Agent 在线都不能代替重新登录确认。
- 防火墙规则仍在「防火墙设置」中处理，SSH 管理不自动开放端口。
- 页面顶部状态卡、页签与内容区分层排布，状态卡分别展示运行状态、自启、实际监听与观测时间；「查看失败记录」落到失败筛选，日志记录可打开详情，分页使用游标。
- 预检通过后才进入「变更确认与回退」试运行 3 分钟；试登确认前禁用「确认保留」，超时由节点独立回退。
