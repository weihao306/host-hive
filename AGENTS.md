# Host Hive AI 开发指南

本文档用于帮助 AI 代理理解 Host Hive 项目，并在修改代码时遵循统一约定。

## 项目概况

Host Hive 是面向个人及小团队的服务器管理控制台，使用 Web 面板查看和管理服务器节点。当前实现以控制中心所在的 Linux 主机为主，提供主机信息、资源快照、节点列表和节点详情；可在受支持的本机 RedHat 系 Linux 上通过包管理器安装 Nginx。

当前已实现：

- 本机 Linux 主机信息采集：主机名、操作系统、架构、首个非回环网卡的 IPv4 地址、逻辑 CPU 数、处理器型号与主频（`/proc/cpuinfo` 的 `model name` 和 `cpu MHz`、cpufreq sysfs；未提供时为空或 0）、系统负载、运行时间、内存和根分区磁盘使用情况。
- Nginx 安装和版本检测。
- 本机 RedHat 系 Linux 的 Nginx dnf/yum 包管理器安装；安装需要 root 或免密 sudo，不会自动启动服务。
- SQLite 持久化节点元数据和每个节点的最新资源快照。
- Gin HTTP 服务、嵌入式前端页面、节点列表和节点详情。
- 健康检查、节点列表、节点详情和本机指标 API。
- 30 秒后台采样和前端自动刷新。
- 白天、黑夜和跟随系统三种外观主题。
- 管理员单账号认证、会话管理和待审批 Agent 节点接入。
- Agent 固定任务：Nginx 包安装、Nginx 启动/停止/重启/重载/卸载、网站配置下发和 Web 终端。任务通过 `GET /api/agent/tasks/next?wait=<秒>` 领取；即时任务优先且在入队后唤醒该节点挂起的请求，后台任务不主动唤醒、由 Agent 自然轮询领取并自动上报结果。非任务事件（证书文件读取请求）也会唤醒挂起的长轮询：重新查询仍无任务时立即返回 `task:null` 并携带 `wake:true`，Agent 据此拉取文件请求并跳过回退轮询间隔后立即重新领取。Agent 执行器按固定任务类型注册处理器。定时任务目前仅预留 `run_at` 字段和领取时的到期判断，没有创建入口或调度器。Agent 执行即时任务后连续清空可领取队列；不带 `wait` 时保持一次性查询语义。心跳与连通性探测仍是独立的 30 秒周期循环。
- 本机和 Agent 节点的 Nginx 反向代理网站管理：创建、更新、启停和删除；本机节点同步执行 `nginx -t` 并 reload，Agent 节点通过 `website.apply` 任务异步下发，要求 Agent 以 root 运行。网站变更在任务日志中有记录，任务名为中文「操作 + 域名」（任务 `Method` 为 `<操作>:<域名>`），本机节点在执行后补写已结束的任务记录。
- 网站每站点访问日志：添加/编辑网站可勾选「记录日志」，server 块生成 `access_log`；默认位置为「nginx -V 解析出的日志目录 + 域名.log」（数据库留空表示默认，由应用配置的节点在应用时解析），也可自定义为绝对路径；日志目录在 `nginx -t` 前自动创建，节点 `nginx.log_dir` 随主机信息上报并用于表单预填。
- 网站路径级代理规则：编辑页「URL 代理」分区（`?tab=url-proxy`）增删改规则，保存在 `websites.proxies`（JSON 序列化，单站点最多 32 条，备注最长 200 字符）。每条规则在 server 块中生成一个 `location`（排在根路径之后，沿用站点 `proxy_host`，nginx 按最长前缀匹配），根路径 `/` 由站点代理目标决定、不能作为规则路径，路径必须合法且互不重复，备注不写入 Nginx。更新请求省略 `proxies` 表示保留现有规则、空数组表示清空；规则随网站一起校验和应用（本机 `nginx -t` 后 reload，Agent 排队 `website.apply`），连通性探测仍只针对根路径的实际生效地址。
- 网站路径级重定向规则：编辑页「重定向」分区（`?tab=redirect`）增删改和停用规则，保存在 `websites.redirects`（JSON 序列化，单站点最多 32 条）。每条启用的规则在 server 块中生成 `location = <路径> { return 301/302 <目标>; }`（精确匹配，排在代理 `location` 之后），停用的规则只存库不渲染。源路径不能为 `/`、不能与代理规则路径重复；目标为 http/https 绝对 URL 或站内路径（渲染为 `$scheme://$host<路径>`），不允许携带 `?`/`#`，勾选「保留 URI 参数」时追加 `$is_args$args`。更新请求省略 `redirects` 表示保留现有规则、空数组表示清空；规则随网站一起校验和应用（本机 `nginx -t` 后 reload，Agent 排队 `website.apply`），连通性探测仍只针对根路径的实际生效地址。
- 网站配置文件直接编辑：编辑页「配置文件」分区（`?tab=config`）提交站点 Nginx 配置原文，保存在 `websites.custom_config`（上限 64 KiB，统一 LF、去首尾空白并补尾换行，拒绝 NUL）。非空时原样写入 `host-hive-<域名>.conf`，跳过 server 块自动生成与默认日志目录解析；基础配置表单仍写库但不写入 Nginx，空内容恢复自动生成。接口为 `GET/PUT /api/nodes/:id/websites/:websiteID/config`：本机节点先 `nginx -t`，失败返回 422 与从 nginx 输出解析的出错行号 `line`（数据库和配置文件回滚），通过后 reload 并重新探测代理目标；Agent 节点排队 `website.apply`（`Method` 为 `config:<域名>`，任务名「编辑配置文件 <域名>」）并返回 202。读取接口按来源返回 `source`：本机节点 `file`（文件缺失时 `preview`），Agent 节点 `saved`。
- 自定义配置站点的「实际生效转发地址」：网站响应和配置文件读写响应附带 `effective_target_type`/`effective_target`，由控制中心解析配置中的第一个 `proxy_pass`（注释行忽略，`http://unix:/path` 转 UNIX Socket 目标），解析不到时回落网站记录的 `target`；网站列表、连通性探测和下发给 Agent 的探测目标都以此为准（含 nginx 变量时探测记为 `unknown`），前端列表在转发地址旁标注「配置文件」来源，编辑页在「代理目标」下提示当前生效地址，`target` 字段保持原值不被覆盖。
- 网站代理目标连通性探测与展示：只建立传输层连接（TCP 或 UNIX Socket，3 秒超时），结果为 `ok`/`unreachable`/`unknown`，前端显示「可用 / 不可用 / 未检测」。本机节点由控制中心在启动、每个采样周期和网站变更后探测；Agent 节点通过 `GET /api/agent/websites` 取目标、在自己主机探测后用 `PUT /api/agent/websites/reachability` 上报（每轮心跳后以及每次任务执行结束后各探测一次），探测时间由控制中心统一记录，网站配置更新后结果重置为 `unknown`。探测不写任务日志。
- Swagger API 文档页：`/swagger/index.html` 由 gin-swagger 提供，规范来自 `internal/server` 处理器上的 swag 注解，生成结果提交在 `docs/docs.go` 和 `docs/swagger.json`（Swagger 2.0）。文档路由全部要求管理员会话：未登录时 HTML 入口 303 跳转 `/login`，`doc.json` 与静态资源返回 401 JSON。会话 Cookie 无法在 Swagger 2.0 中声明为 securityScheme，`/api/agent/*` 使用 `AgentBearer`（header `Authorization`）。侧边栏「系统」分组的「API 文档」入口在新标签页打开。
- 本机和 Agent 节点的 SSL 证书管理（设计稿 docs/mockups/ssl/）：基于 acme.sh 签发证书，验证方式为 HTTP 自动/webroot/standalone 和 DNS 自动/手动 TXT（手动 TXT 两阶段，第一阶段暂停并返回 TXT 挑战记录，`POST /api/nodes/:id/ssl/certificates/:certID/continue` 恢复）；支持续期、重新签发、吊销、删除和部署到网站。部署不生成独立配置文件：把证书信息（启用、证书 ID 与 `--install-cert` 输出路径）写入所选网站的 `ssl` 字段并重新渲染该站点同一个 `host-hive-<域名>.conf`（保留 `listen 80`，追加 `listen 443 ssl` 与 `ssl_certificate`/`ssl_certificate_key`），本机节点同步 `nginx -t` 后 reload，Agent 节点排队 `ssl.deploy` 任务（携带完整部署快照，`Undeploy` 标志表示取消部署并恢复 HTTP-only）；签发/续期通过 `--install-cert --reloadcmd "nginx -s reload"` 落盘，自动续期依赖 acme.sh 自身 cron，控制中心不另做调度。节点级 acme.sh 管理（安装/升级/强制续期检查）和 ACME 账户设置（默认 CA、邮箱、EAB）。DNS 提供商凭据值 AES-256-GCM 加密存储（密钥在 `<数据库>.secret`，`0600`；`credential_values` 随签发请求提交时自动创建加密凭据），仅在任务执行时解密注入环境变量，任务载荷只携带凭据 ID。证书状态 issuing/active/failed/revoked，剩余有效期（30 天内即将到期、过期后已过期）由 `not_after` 派生；Agent 通过 `GET/PUT /api/agent/ssl/certificates` 上报本地证书文件有效期与指纹。SSL 固定任务类型 `acme.install`/`acme.upgrade`/`acme.renew_check`/`acme.settings`/`ssl.issue`/`ssl.renew`/`ssl.revoke`/`ssl.delete`/`ssl.deploy`，Method 为 `<操作>:<域名>`（acme.* 用 acme.sh 占位域名），任务日志记录 SSL 操作。本机节点由控制中心后台 goroutine 异步执行（`CreateLocalAgentTask` + 取消注册表）。存储层新增 `retryOnBusy`（SQLite WAL 读→写事务升级遇 `database is locked` 立即返回时按 50×20ms 重试），包裹读后写类任务/证书写回方法。前端页面 `/nodes/:id/ssl` 和 `/nodes/:id/ssl/:certID`。证书文件查看与下载：`GET /api/nodes/:id/ssl/certificates/:certID/file?name=<文件>&download=1`，按需读取节点上报的文件（`ParseCertificateFiles` 登记全部 `.cer`/`.key`，含终端实体证书与私钥）并直接返回浏览器（查看 `text/plain`、下载附件，单文件上限 1 MiB）；本机节点同步读盘，Agent 节点通过内存读取请求通道（下发请求即唤醒该节点挂起的任务长轮询，领取返回后 `GET/PUT /api/agent/ssl/files` 拉取与回报，默认等待 20 秒，超时 504、文件不存在 404），内容与私钥均不落库、不写任务日志，仅管理员会话可访问。凭据值查看/修改仍不支持（凭据编辑仅重命名，acme.sh 安装需节点在线）。
- 节点文件只读浏览（设计稿 `docs/mockups/files/`）：节点控制台「文件」页（`/nodes/:id/files`）支持目录列表（目录在前、名称升序，返回类型、大小、权限、所有者/组和修改时间）、显示隐藏文件、客户端排序与当前目录名称过滤、后退/前进/上级导航、面包屑跳转、手输绝对路径（同步到 `?path=`）、附件下载和属性弹窗。本机直接读盘，Agent 经 WSS 文件通道在目标节点执行。`GET /api/nodes/:id/files/stat` 复用白名单和符号链接校验，目录递归统计文件数、子目录数和合计大小，达到 20 万条目上限时返回 `truncated`。Agent 文件通道未连接时返回 `503`，操作超时返回 `504`。
- 文件访问范围按节点保存在 `file_settings`（`internal/storage/files.go`，白名单 JSON 序列化）。最多 32 条，路径必须是绝对路径且互不重复，启用时白名单不能为空，默认根目录必须位于白名单内。未配置时默认启用，根目录及白名单均为 `/`。访问校验绝对路径、白名单最长前缀和符号链接解析结果。路径越界或功能停用返回 `403`，非绝对路径或列表目标不是目录返回 `400`，路径不存在返回 `404`。设置接口 `GET|PUT /api/nodes/:id/files/settings` 适用于本机和 Agent，写入要求同源 `Origin`。挂载点与容量由 `system.MountInfo` 解析 `/proc/self/mountinfo` 并调用 `Statfs` 得到。文件列表和属性处理器在 `internal/server/files/files.go`，前端页面在 `frontend/src/pages/NodeFiles.svelte`。

- 本机和 Agent 节点文件永久删除（设计稿 docs/mockups/files/node-files.svg 和 node-files-delete.svg）：页面支持单项删除和批量复选，单次最多 64 项；先调用 `POST /api/nodes/:id/files/delete/preflight` 预检，校验全部路径的可写白名单、只读状态和存在性后返回条目、系统/引用敏感原因及受影响的网站和证书，再调用 `DELETE /api/nodes/:id/files` 按请求顺序逐项执行。目录递归删除，软链接只删除自身；拒绝根目录、重复路径、互为父子目录的选择，以及包含更具体只读白名单子路径的目录。可见路径或解析后的实际路径命中 `/etc`、`/usr`、`/var`、`/boot`，或命中网站、证书引用路径时，请求 `confirm` 必须精确为 `DELETE`，敏感确认由控制中心复核并补充 Agent 节点的数据库引用。失败即停止，响应以 `deleted`、`failed_path`、`remaining` 和 `error` 表达部分失败；已删除项目不回滚，没有事务恢复，也不生成文件操作记录，页面不承诺删除中取消。Agent 通过 `/api/agent/files` WSS 文件通道同步执行，不创建 `files.*` 任务。处理器在 `internal/server/files/file_delete.go`，弹窗为 `frontend/src/lib/components/files/FileDeleteModal.svelte`。
- 文件权限与属主修改（本机与 Agent，设计稿 docs/mockups/files/node-files-permissions.svg）：文件列表行操作「权限与属主…」对普通文件和目录开放，Agent 离线或只读路径时禁用；弹窗预填所有者、所属组与八进制权限（留空 = 不修改），权限输入旁实时显示 rwx 形式，目录可勾选「递归应用到子目录」（默认仅修改所选目录；勾选后也修改各级子目录，不修改其中的文件，不跟随软链接）。API 为 `PUT /api/nodes/:id/files/permissions`，请求 `{path, mode?, owner?, group?, recursive?}`：`mode` 为 0000–0777 三/四位八进制，`owner`/`group` 为用户名或数字 ID、空 = 不变；成功 `200` 返回 `{entry, applied_dirs?}`（`applied_dirs` 仅递归时返回，= 目标目录 + 子目录数）。应用阶段先对整棵子目录树完成校验再执行，失败即停止且不回滚（响应含 `failed_path` 与已应用目录数）；参数/软链接/根路径/文件勾选递归/全空返回 400，只读白名单或越界（含递归子树预检）返回 403，路径或节点不存在返回 404，Agent 通道未连接返回 503、操作超时返回 504。本机节点由控制中心直接执行，Agent 节点经 WSS 文件通道同步转发（复用白名单与符号链接校验），不产生 `files.*` 任务、不写文件操作记录。处理器在 `internal/server/files/file_permissions.go`，弹窗为 `frontend/src/lib/components/files/FilePermissionsModal.svelte`。
- 本机和 Agent 节点文件复制与移动（设计稿 docs/mockups/files/node-files-copy-move.svg）：文件或目录行操作及多选工具栏打开同一弹窗；来源最多 64 项，目标必须是已存在的可写白名单目录。同名策略为保留两者（默认，追加 ` (N)`）、跳过或覆盖普通文件（目录不合并）。复制递归包含隐藏项和空目录，符号链接只复制链接自身；特殊文件拒绝，单批扫描上限 20 万条目。来源只读允许复制，移动要求来源可写。移动不能指向自身或其子目录；同文件系统用 rename，跨挂载点在显式确认后复制再删除。预检返回目标冲突、大小/条目数、挂载点差异和移动后仍引用旧路径的网站/证书；`/etc`、`/usr`、`/var`、`/boot` 敏感路径要求输入精确的 `COPY` 或 `MOVE`。API 为 `POST /api/nodes/:id/files/transfers/preflight`、`POST /api/nodes/:id/files/transfers`、`GET /api/nodes/:id/files/transfers/:transferID`；后台作业在目标节点内存运行和保留 10 分钟，按真实条目与字节数轮询，失败即停止且不回滚，无取消接口。Agent 通过 `/api/agent/files` WSS 文件通道短请求转发，不创建 `files.*` 任务；连接中断时结果未知，禁止自动重试，应刷新核对。处理器在 `internal/server/files/transfer_http.go` 等 `transfer_*.go` 文件，弹窗在 `frontend/src/lib/components/files/FileTransferModal.svelte`。

- 本机和 Agent 节点历史指标监控（设计稿 `docs/mockups/monitoring/node-monitoring.svg`）：按节点采集开关（默认开启），每 30 秒采样在 same transaction after latest snapshot appends that node's history detail rows; CPU usage percent by adjacent-sample diff of cumulative `/proc/stat` counters（新 fields `CPUTicksTotal`/`CPUTicksIdle` in `pkg/types/node.go`, collected by `readCPUTicks` in `internal/system/host/local.go`), 无法计算时 (首样本、缺少字段、counter regression after restart) 留值 NULL, trend draws gap, never fake 0. Detail rows kept 24 hours, older rows auto-folded into 1-hour aggregate buckets kept 7 days; fold/drop runs from the append path and page 「立即清理」, retention exported by `storage.MetricRetention()` so clients hardcode nothing. Local node history stays in main DB (`metric_history`/`metric_aggregate`/`MonitorSetting` in `internal/storage/monitoring_models.go` 等 `monitoring_*.go` 文件, `appendNodeHistoryTx` gated on ConnectionType local), Agent node keeps its own SQLite file on that host（agent config field `metrics_database` / flag `--metrics-database`, default `/var/lib/host-hive/agent-metrics.db`, parent dir auto-created, unusable path 中 degrade-and-warn: collection paused, core functions unaffected). Control-plane API in `internal/server/monitoring/`: `GET .../monitoring/status`（含 `sample_interval_seconds`、`retention`、`coverage`、`storage_bytes`）, `PUT /api/nodes/:id/monitoring`, `GET .../monitoring/trends?range=1h|6h|24h|7d[&interval=raw|hour]`, `GET .../monitoring/export?format=csv`（annotated `@Produce plain` + `{file}`）, `POST .../monitoring/cleanup`. Agent 中 reads go through pending-request channel `internal/server/monitoring/agent_channel.go` (waits 20s → 504, ≤5 per fetch), Agent side `internal/agent/monitoring.go`, `drainAgentMonitoring` called at existing `drainAgentSSLFiles` points. Frontend page `/nodes/:id/monitoring`（`frontend/src/pages/NodeMonitoring.svelte`) draws inline SVG charts, no chart library added; 「网站访问数」 「即将支持」.

- 节点告警邮件（设计稿 docs/mockups/security/，页面为节点控制台「安全」分组下的「告警通知」）：按节点保存多套 SMTP 配置，页面分区为「邮件配置」和「通知日志」（`?tab=logs`），「通知事件」分区保留为禁用占位（自动告警未接入）。`alert_email`/`alert_email_settings`/`alert_notification` 表在 `internal/storage/alert_email.go` 和 `internal/storage/alert_notification.go`；SMTP 密码复用 ACME 凭据的 AES-256-GCM 密钥加密保存（`encryptSecret` 在 `internal/storage/ssl_credentials.go`，密钥在 `<数据库>.secret`），接口不返回密码明文，更新时密码留空表示保留原凭据。手动测试发送由 `pkg/email` 提交，使用已保存配置时同步写入一条通知日志（事件 `test`、尝试次数 1、成功即 `sent`、失败原因在 `detail`、正文摘要在 `summary`），临时配置的直接发送不落记录；`alert_email_settings` 的开关字段是自动告警的预留位（默认 `enabled` true、`push_enabled` false），自动告警尚未接入，因此当前只有测试事件会产生记录。通知日志保留最近 30 天（`storage.AlertNotificationRetention()`，过期行在写入新行时清理，`RetentionDays` 随列表返回，客户端不硬编码），列表支持 `range`（24h/7d/30d，默认 7d，最大窗口即保留窗口）、`event`、`status`、`config_id`、`search`（最长 200 字符，匹配事件中文标签、收件人、失败原因、正文摘要和配置名称）与分页（默认 25、上限 100），非法筛选返回 400，并附带保留窗口内出现过的可选事件列表；列表与单条详情的时间下界都不早于保留截止（`range=30d` 不会退化成没有下界的查询），因此长期没有写入的节点也不会列出或返回过期行。关键词匹配整体加括号，不跨越其他筛选条件。接口为 `GET|PUT /api/nodes/:id/alert-emails/settings`、`GET|POST /api/nodes/:id/alert-emails`、`PUT|DELETE /api/nodes/:id/alert-emails/:configID`、`POST /api/nodes/:id/alert-emails/test`、`GET /api/nodes/:id/alert-emails/notifications`、`GET /api/nodes/:id/alert-emails/notifications/:logID`、`GET /api/nodes/:id/alert-emails/:configID/tests`（配置页「最近测试记录」由通知日志投影为旧版测试记录格式，配合 pull channel 的 `logs` kind 兼容分批升级期间的新旧 Agent；「通知日志」分区的筛选需要 Agent 支持 `notifications`）（`internal/server/alertemail/`）。Agent 节点的配置和通知日志只保存在该节点的 `metrics_database` SQLite 文件（`agent_metrics_dbs` 上的 `RecordAlertNotification`/`ListAlertNotifications`/`GetAlertNotification`/`ListAlertEmailTests`），控制中心不保存副本；读写通过既有任务长轮询唤醒的 pull channel 在目标节点执行（`internal/server/alertemail/agent_channel.go` 的 `GET|PUT /api/agent/alert-emails`，Agent 侧 `internal/agent/alert_email.go`，kind 为 `configs`/`config.*`/`test`/`logs`/`notifications`/`notification`；查询类请求可被重新下发，有副作用的请求被领取即移除）：配置与测试这类有副作用的请求必须回报，否则等待中的控制台请求 `504`；请求载荷带 `remaining_millis` 供 Agent 限制自身耗时；测试发送独立于任务领取执行并在完成时逐条回报；列表与详情查询把控制中心归一化后的查询原样下发到节点执行。侧栏把「安全」渲染为可折叠分组、「告警通知」与「防火墙设置」是其子项，分组本身没有页面；窄屏图标栏模式下子项是与其他项同高的独立图标行。前端页面 `/nodes/:id/alert-emails`（`frontend/src/pages/NodeAlertEmails.svelte`）。

尚未实现：

- SSH 管理和通用命令执行、操作审计。
- 监控功能中 beyond current scope: 网站访问数（access-log request counting）, per-node custom retention, metric alerting and cross-node comparison. Historical metric query itself已实现, see above.
- Nginx 编译安装、Docker 安装及非 RedHat 系发行版的包管理器安装。
- 数据库和计划任务功能。告警通知的通知事件设置和自动告警触发尚未实现，因此通知日志目前只有测试事件。文件模块的后续规划包括 Agent 文本查看和编辑（内容接口仍返回 `501`）、节点级精简设置页、复制路径和目录终端跳转。剪切/粘贴、跨节点复制、压缩解压、递归搜索和远程下载交给终端。网格、媒体预览、独立收藏和文件专属操作记录退出规划。详见 `docs/mockups/files/README.md`。
- 多用户和细粒度权限控制。

不要把前端页面中的占位导航或静态文案当作已完成的后端能力。Nginx 安装 API 会在本机执行系统命令，仅允许回环连接；反向代理仍需自行配置访问控制，不能将其暴露给不可信网络。新增功能时应同时检查 API、持久化、页面状态和错误处理是否完整。

## 开发进度

按页面分区（对应 `docs/mockups/` 设计稿）的简略进度，详情见上文「项目概况」；设计稿领先实现的部分以代码为准。

- 控制中心（control-center/）：✅ 已实现。本机仪表盘、节点接入审批、节点列表管理。
- 概览（overview/）：✅ 已实现。节点详情与资源快照（30 秒采样、自动刷新）。
- 网站（websites/）：🟡 部分实现。已实现：网站列表与增删改启停、访问日志、域名管理（别名）、URL 代理、重定向、代理配置（缓存、内容压缩、IP 黑名单/白名单、HTTP Basic 认证、WebSocket 与清除缓存）、配置文件直编、连通性探测。设计稿中尚未实现：Nginx 编译安装与 Docker 安装（`node-websites-nginx-missing.svg` 中标注即将支持）。
- SSL（ssl/）：✅ 已实现。acme.sh 签发（HTTP/DNS 验证）、续期、吊销、部署到网站、acme.sh 节点管理与 ACME 账户设置、证书文件查看下载。
- 监控（monitoring/）：🟡 部分实现。已实现：按节点采集开关、historical detail rows + 1-hour aggregate buckets (24 h / 7 d fixed retention), CPU usage by adjacent-sample diff, trend API with range/interval, CSV export, manual cleanup, page 「监控采样」状态 + four inline-SVG trend charts + 「指标快照与变化」对比 table; Agent node uses its own metrics SQLite file read through pull channel.设计稿中尚未实现：「网站访问数」 「即将支持」.
- 任务（tasks/）：✅ 已实现。任务日志列表与详情查看（Agent 固定任务执行记录）。
- 终端（terminal/）：✅ 已实现。Web 终端任务。
- 文件（files/）：🟡 部分实现。已实现本机及 Agent 目录浏览、基础属性、新建、行内重命名、上传、永久删除、权限与属主修改、复制与移动、普通文件下载与目录打包下载。属性、目录浏览、新建、重命名、删除、传输和上传由 `internal/server/files/file_channel.go` 同步转发，目标端 `AgentFileHandler` 复用本机处理器，每次使用最新白名单。Agent 在 `cmd/command/cmd_agent_files.go` 主动连接，断线清理未完成上传，重连需重新上传。上传会话空闲 30 分钟失效，服务异常退出可能遗留 `.host-hive-upload-*` 临时文件。
  - 本机支持白名单内普通 UTF-8 文本编辑，包括原子写回、mtime 冲突检测、差异行标色、撤销重做、语法高亮、语言/UTF-8 BOM/换行符选择及全屏。超过 5 MiB 只读预览前 512 KiB，二进制无法预览。另存为通过 `POST /api/nodes/:id/files/content` 创建 `0600` 文件，不覆盖已有目标。
  - 新建支持文件夹、空文件、软链接、多级目录、权限和可选属主。重命名后返回仍引用旧路径的网站和证书记录。上传支持文件和文件夹选择、拖放、暂停、继续、重试、取消、同名策略、修改时间、权限及属主。单文件上限 2 GiB，按 4 MiB 分块，最多 50 个活动上传。文件通过同目录临时文件原子发布，并短期保留回执以支持幂等重试。
  - 普通文件下载先以 `check=1` 检查可读性，Agent 只读 1 字节。准备中可关闭，失败可重试，发起后可再次下载。浏览器管理传输进度与保存结果。Agent 的普通文件和目录压缩包按 1 MiB 分块流式转发。
  - 目录打包下载支持 TGZ（默认）和 ZIP。`POST /api/nodes/:id/files/archives` 返回 `packing` 任务，`GET .../archives/:archiveID` 轮询进度，`.../download` 下载就绪压缩包，`DELETE .../archives/:archiveID` 请求取消（`202`）或删除已就绪压缩包（`204`）。压缩包在隔离临时目录生成，保留顶层目录、空目录和隐藏文件，打包 `/` 时用节点名。符号链接按目标内容打包，遇白名单外目标、循环链接、特殊文件或读取失败时终止并报告路径。可选择保留 10 分钟，后台每分钟清理，服务异常退出可能遗留 `host-hive-archives-*` 临时目录。处理器在 `internal/server/files/archive_*.go`，类型在 `pkg/types/file_archive.go`，打包实现在 `internal/system/files/archive.go`。
  - 文件和目录复制/移动通过 `POST .../transfers/preflight` 预检、`POST .../transfers` 创建节点侧内存作业、`GET .../transfers/:transferID` 轮询；目录递归包含隐藏文件与空目录、符号链接只复制链接自身，最多 20 万条目。移动同挂载点 rename，跨挂载点显式确认后复制并删除；同名支持自动重命名、跳过和普通文件覆盖。Agent 通过 WSS 文件通道启动/查询，不新增任务类型；结果未知时不自动重试。处理器在 `internal/server/files/transfer_http.go` 等 `transfer_*.go` 文件，弹窗为 `frontend/src/lib/components/files/FileTransferModal.svelte`。
  - 文件创建与重命名接口在 `internal/server/files/file_mutations.go`，创建与软链接校验在 `file_mutation_create.go`，旧路径引用检查在 `file_mutation_references.go`。上传会话创建和目录校验在 `file_upload_create.go`，会话续传、完成与取消在 `file_upload.go`。
  - 文件上传、打包和传输共用 `internal/server/files/file_id.go` 生成随机标识。
- 安全（security/）：🟡 部分实现。已实现：节点控制台「安全」分组与「告警通知」子项导航，按节点维护多套 SMTP 告警邮件配置的增删改、手动测试发送，以及「通知日志」分区的分页筛选（时间窗口、事件、发送状态、关键词）与单条详情（本机由控制中心读写主库，Agent 的配置与日志保存在节点本地 `metrics_database` 并通过 pull channel 在目标节点执行；保留最近 30 天）。设计稿中尚未实现：「运维告警」通知事件设置（分区保留为禁用占位）和自动告警触发，因此当前只有测试事件会产生记录。
  - 防火墙设置：通过目标节点的 firewalld 按区域管理端口、IP 和端口转发规则，并支持管理员会话、同源校验的启停开关。状态查询与规则查询在同一 GET 端点上用显式 `view` 参数分离（`view=state` 返回最新状态观测含 `observed_at` 与 `needs_refresh`，`view=rules` 实时读取区域与规则，省略 `view` 保持旧契约并实时读取区域与规则），新行为由 Agent `firewall-view` 能力标识控制，旧 Agent 忽略参数时不会被误读；`view=state` 组合 `fresh=1` 绕过观测缓存实时核验节点状态（启停结果待核对后的重新核对），由 `firewall-state-fresh` 能力标识控制，旧 Agent 返回 503。Agent 节点每 30 秒探测一次运行状态并发布为进程内最新观测，由单个后台写入流程按观测顺序合并持久化到本地数据库（周期采样在探测前捕获观测序号，不能覆盖探测期间出现的确认结果，数据库阻塞时确认路径不受影响），启动时用数据库最新记录播种观测；控制台查询直接读最新观测而不执行系统命令，控制中心不保存副本。启停确认只到「实时核验目标状态」：目标一致时不执行命令，确认后开关立即更新，落盘与规则加载移出等待路径；超时或断连显示「结果待核对」，页面不重发命令，改为实时查询核对实际结果，与目标不一致或查询失败时提供「重新核对」按钮；规则读取失败只提示重试读取。状态分为运行中、已停止、未安装和不可用四种，未安装和不可用状态禁用启停开关；未安装需要 firewall-cmd 二进制与 systemd unit 同时缺失，缺任一条证据判定为不可用。规则保存在 firewalld，控制中心不保存副本；启停固定使用 `systemctl --no-ask-password start|stop firewalld.service`，不修改开机自启。Agent 必须同时具备 `firewall` 和独立的 `firewall-state` 心跳能力才接收启停请求，旧版仍可查看及编辑规则；同时携带规则变更与启停时拒绝冲突请求。
- 尚未开始：SSH 管理、数据库、计划任务、多用户权限。

## 前端组件清单

- 节点防火墙页位于 `frontend/src/pages/NodeFirewall.svelte`；按区域管理端口、IP 和端口转发规则，并分别展示运行时和永久配置；状态徽标旁有 `role=switch` 的启停控件，缺少能力字段时禁用；启停超时或断连后进入「待核对」，用 `view=state&fresh=1`（或旧契约完整查询）实时核对实际结果，不重发命令，并提供「重新核对」按钮。
  - 规则 PUT 失败后保留草稿和错误；完整刷新、确认弹窗的「刷新并核对」与横幅的「重新读取规则」共用规则读取成功分支。仅当前有效请求读回原节点与原区域的规则才解锁，状态响应、取消和其他区域的响应均无效。原区域明确返回不存在后，须成功读回默认区域才清空旧草稿并解锁。端口转发入口与目标各自必填，只接受单个端口，前端和服务端使用一致的字段错误文案。
- 告警邮件配置列表展示组件位于 `frontend/src/lib/components/security/AlertEmailConfigList.svelte`。
- 任务日志详情弹窗位于 `frontend/src/lib/components/tasks/TaskLogModal.svelte`；敏感操作短语输入位于 `frontend/src/lib/components/ui/PhraseConfirmation.svelte`。

## 识图与 OCR

- 需要分析截图、图片、设计稿或 PDF 时，使用 `mcp-vision` 工具，不要仅凭文件名或上下文猜测内容。
- 使用 `analyze_image` 获取图片的布局、视觉元素和界面状态；需要提取图片或 PDF 中的文字时，使用 `ocr_extract`，对文字位置和置信度有要求时使用 `ocr_precise`。
- 识图结果用于实现或验证页面时，应结合源码和实际运行结果交叉确认；对低置信度或不清晰内容应明确标注不确定性。

## 技术结构

```text
cmd/main.go                         程序入口
cmd/command/                        Cobra 命令定义
internal/server/                    Gin 路由、处理器和嵌入式 Web 页面
internal/server/firewall/           节点防火墙状态、规则与启停 API、Agent 挂起请求通道
internal/server/web/                Svelte 构建产物（index.html 和 assets/）
frontend/                           Svelte + Vite + TypeScript 前端源码
internal/storage/                   GORM SQLite 存储和数据库模型
internal/storage/firewall_state.go  Agent 本地防火墙状态存储（最新观测记录）
internal/system/                    Linux 本机信息采集
internal/system/firewall/           firewalld 状态读取、规则校验、固定 systemctl 启停与执行
internal/agent/firewall.go          Agent 节点的规则读取、启停执行与回报
internal/agent/firewall_state.go    Agent 防火墙状态观测、后台持久化与定时同步
pkg/types/                          API 共享数据结构
pkg/types/firewall.go              防火墙规则、状态、启停请求与 Agent 协议类型
pkg/types/agent_protocol.go        Agent 心跳能力常量（含 firewall-state）
docs/                               swag 生成的 API 规范（docs.go 和 swagger.json）
docs/project-structure.md           详细项目结构与开发指引
docs/mockups/                       页面 SVG 设计稿，按页面分区存放（control-center、overview、websites、ssl、tasks、terminal、files、monitoring、security）
data/host-hive.db                   默认 SQLite 数据库
```

主要依赖：Go 1.25、Gin、Cobra、GORM 和 SQLite。模块名为 `host-hive`。前端在 `frontend/` 使用 Svelte 5、Vite 和 TypeScript 开发，构建产物复制到 `internal/server/web/` 后由 Go 通过 `embed.FS` 嵌入；Node.js 仅用于构建，不是运行时依赖。修改前端后执行 `make frontend` 重新构建并复制产物，再运行 `go test ./...` 和 `go build ./cmd` 验证嵌入结果。

API 文档由 swag 从处理器注解生成，修改路由、请求或响应结构后执行 `make swagger` 重新生成 `docs/docs.go` 和 `docs/swagger.json` 并一起提交；`internal/server/apidoc_test.go` 会比对已注册路由与文档覆盖情况，新增非 API 的纯页面路由需登记到该测试的 `uiOnlyRoutes`。

## 运行与验证

验证优先使用不会修改宿主系统的方式。代理应按变更类型采用以下流程：

- 普通 Go 逻辑或 API 行为：运行相关测试，并按变更范围运行 `go test ./...`。
- 依赖 Linux 发行版、包管理器、系统命令或会修改系统状态的行为：除单元测试外，使用匹配目标环境的一次性 Docker 容器验证。例如 RedHat 系 Nginx 包安装使用 `almalinux:10`。
- 验证容器只用于测试，不为验证引入生产代码、Docker 支持或运行时依赖。记录镜像和关键结果；无法运行 Docker 或受环境限制时，在最终说明中明确未执行的验证和原因。
- Docker 使用端口发布时绑定宿主回环接口（如 `-p 127.0.0.1:18080:18080`），不得使用 host 网络。若接口自身要求回环来源，考虑 Docker 端口转发后的来源地址；需要时从容器内向 `127.0.0.1` 发起请求，不要削弱被测安全约束来迁就测试。
- 涉及用户可见页面或浏览器交互的变更，在 Docker/API 验证之外使用可用的 Playwright 工具覆盖关键用户路径和页面错误；不要让浏览器测试绕开服务端安全限制。
- 容器只挂载本次验证需要的二进制和临时数据，不挂载宿主敏感目录或 Docker socket。结束后清理本流程创建的容器和临时数据，不影响其他用户数据。

开发服务器：

```bash
go run ./cmd server
```

默认地址为 `127.0.0.1:8080`，默认数据库为 `data/host-hive.db`。可使用以下参数覆盖：

```bash
go run ./cmd server --address 127.0.0.1:8080 --database data/host-hive.db
```

运行测试：

```bash
go test ./...
```

提交前至少执行：

```bash
go test ./...
git diff --check
```

主机采集代码依赖 Linux 的 `/proc`、`/etc/os-release` 和 `statfs`，当前没有非 Linux 实现。资源指标中的内存和磁盘容量单位为字节，内存使用量按 `MemTotal - MemAvailable` 估算，磁盘指标针对根分区 `/`。

## 开发约定

1. 修改前先查看相关代码、测试和 `README.md`，以当前实现为准，不根据界面设想不存在的能力。
2. 保持变更范围聚焦，沿用现有的 Go、Gin、GORM 和前端代码风格。不要为了小改动引入新的框架或抽象层。
3. 新增或修改 API 时同步更新处理器测试，并明确成功、错误和资源不存在时的 HTTP 状态码及响应结构。
4. 修改数据模型或存储逻辑时补充存储测试，并考虑 SQLite 自动迁移、事务、并发采样和空值序列化行为。
5. 修改本机采集逻辑时保留失败即返回错误的行为，不要用不完整指标静默覆盖已有快照。
6. 修改页面或 API 返回结构时同步检查所有调用它的 JavaScript、HTML 和测试。
7. 前端页面应保持只读功能边界清晰；未实现的操作应明确显示为不可用，不应伪造成功状态。
8. 更新功能、运行方式、API 或当前限制后，必须同步更新 `README.md`。
9. 不要删除或覆盖用户已有的未提交修改；发现相关冲突时先阅读并基于现状工作。
10. 默认使用 ASCII 编辑文件，只有项目已有内容或需求明确需要时才引入其他字符集。
11. 前端页面应与 `docs/mockups/` 下按页面分区存放的 SVG 设计稿保持同步（control-center、overview、websites、ssl、tasks、terminal、files、monitoring、security；新增设计稿放入对应分区）：实现应尽量符合 SVG；SVG 可作为设计目标适度领先实现，但已实现的页面、状态、文案和交互约束不得与 SVG 冲突；新增或调整界面时应同步更新相关 SVG。
12. 新增或修改 API 时同步更新处理器的 swag 注解并运行 `make swagger`，把生成的 `docs/docs.go` 和 `docs/swagger.json` 一并提交；注解中的说明文字避免使用英文双引号（改用「」），防止 swag 解析歧义。

## Git 提交要求

提交信息必须使用 Conventional Commits 风格，并以明确的主题开头：

- 详细说明使用中文逐项列出，每项单独一行并以 `- ` 开头。
- 使用真实换行分隔提交说明，不要把字面量 `\n` 写入提交信息。

```text
<type>: <简短说明：english>

- <第一项提交内容说明>
- <第二项提交内容说明>
```

常用主题：

- `feat`: 新增用户可见功能。
- `fix`: 修复 bug 或错误行为。
- `docs`: 修改 README、开发指南或其他文档。
- `refactor`: 不改变外部行为的代码重构。
- `test`: 新增或调整测试。
- `perf`: 性能改进。
- `build`: 构建、依赖或工具链调整。
- `chore`: 其他维护性变更。

示例：

```text
feat: add remote node registration
fix: preserve latest node metrics on failed sample
docs: update API usage guide
test: cover missing node responses
```

提交前确认：

- 提交只包含当前任务相关文件。
- `go test ./...` 已通过，或在最终说明中明确测试未通过及原因。
- `git diff --check` 没有空白错误。
- 提交主题准确反映变更类型，不使用含糊的 `update`、`changes` 等主题替代 `feat`、`fix`、`docs` 等类型。
