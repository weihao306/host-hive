# Host Hive

Host Hive 是面向个人及小团队的服务器管理控制台。目前提供本机 Linux 主机概览、资源快照持久化、节点管理、Nginx 反向代理网站配置和基于 acme.sh 的 SSL 证书管理。

## 当前功能

- 本机总览：显示主机名、操作系统、架构、处理器型号与主频、逻辑 CPU 数、系统负载、运行时间、内存和根分区使用情况。
- 节点管理：从本地数据库读取节点，列表在主机名旁显示节点的一个 IPv4 地址（首个启用的非回环网卡），支持按名称、主机名、IP 或 ID 搜索，以及按在线状态和本机筛选；Agent 可进入待审批列表，审批通过后才接收资源指标。可停用远程节点（立即拒绝后续上报）或删除节点及其快照；本机节点不可操作。
- 节点详情与网站页：详情页摘要展示节点 ID、主机名和 IPv4 地址；「网站服务」展示 Nginx 安装状态与版本，已安装时可通过「管理网站」进入当前节点的网站页；未安装时可在本机 RedHat 系 Linux 上通过 dnf/yum 安装。网站页支持创建和编辑 URL/UNIX Socket 反向代理、Rewrite、每站点访问日志、启用/停用和删除；本机节点同步应用配置，Agent 节点通过 `website.apply` 任务异步下发（站点先显示“生效中”，Agent 回报后转为已启用/异常）；编译安装和 Docker 安装尚未支持。
- 网站编辑器含「基础配置」「域名管理」「URL 代理」「重定向」「代理配置」和「配置文件」分区：域名管理允许为主域名添加、删除和选择别名（支持通配符及显式端口），主域名仍是站点标识；URL 代理为站点维护多条路径级反向代理规则，每条规则在 server 块中生成一个 `location`；重定向为站点维护多条路径级重定向规则，每条启用的规则生成一个精确匹配的 `location`（`return 301/302`）；代理配置分区维护站点级 Nginx 能力，含缓存策略（`proxy_cache` 系列指令、静态资源缓存与清除缓存）、内容压缩（gzip）、IP 黑名单/白名单（allow/deny）、HTTP Basic 认证（密码以 `$apr1$` 哈希写入节点密码文件，不落库）和 WebSocket 升级支持，能力关闭时不渲染任何指令；配置文件分区直接编辑该站点的 Nginx 配置原文（带行号和语法着色），保存前由节点执行 `nginx -t`，校验失败时显示 nginx 报出的出错行号且现有配置保持不变，也可一键恢复为按基础配置自动生成的 server 块。
- 网站页展示代理目标连通性：本机节点由控制中心探测、Agent 节点由 Agent 在自己主机上探测后上报，网站列表在代理目标旁显示「可用 / 不可用 / 未检测」，并附连接时延与检测时间。探测只建立传输层连接（TCP 或 UNIX Socket），不发送应用层请求，因此结果只表示 `ip:port` 可连接，不代表上游服务本身正常。
- 网站页 Nginx 状态栏支持服务操作：启动（同时设置开机自启）、停止（保留开机自启设置）、重启、重载配置，以及在 RedHat 系系统通过 dnf/yum 卸载；本机节点同步执行（仅回环请求），Agent 节点通过固定任务异步执行。
- SSL 证书管理：基于 acme.sh 管理各节点的 ACME 环境（安装、升级、续期检查）和 ACME 账户设置（默认 CA、邮箱、EAB 凭据）；签发证书支持 HTTP 自动/webroot/standalone 和 DNS 自动/手动 TXT 验证，签发后可续期、重新签发、吊销和删除，并部署到网站（写入 443 server 配置、`nginx -t` 后 reload，取消部署恢复 HTTP-only）。DNS 提供商凭据值使用 AES-256-GCM 加密存储，仅在任务执行时解密注入。证书续期由 acme.sh 自身安装的 cron 定时任务完成，续期后通过 `--install-cert --reloadcmd "nginx -s reload"` 自动重新部署；Host Hive 不另做续期调度。
- 外观：页面支持跟随系统、白天和黑夜主题。
- 本机终端：控制节点可直接启动交互式 PTY，无需安装 Agent 或 SSH 服务；非 root 运行时仅提供当前交互账号，root 运行时可选择 root 及 UID 不小于 1000 的交互账号。支持输入输出、调整窗口尺寸、多会话、断开清理和会话元数据记录，沿用终端 HTTPS 与认证限制。
- 文件属性（本机与 Agent）：文件行和目录行的「属性」打开只读弹窗，显示类型、大小、权限、属主和修改时间。目录递归统计文件数、子目录数与合计大小，达到 20 万条目上限时提示统计截断。Agent 通过 WSS 文件通道在目标节点读取，复用白名单和符号链接校验。
- 文件管理（本机节点）：节点控制台「文件」页支持目录浏览、隐藏文件开关、按名称/大小/时间排序、当前目录名称过滤、历史导航、绝对路径跳转、文件下载和路径属性。软链接按解析后的目标显示图标：目录链接显示目录图标、文件链接按目标扩展名显示文件类型图标，并在右下角叠加链接角标；悬挂链接仅显示链接图标。点击文件名可打开预览/编辑框；普通 UTF-8 文本可按白名单权限编辑，超过 5 MiB 的文本仅预览前 512 KiB，白名单只读文本仅可查看，二进制或无效 UTF-8 文件明确提示无法预览。编辑器提供行号/当前行、语法着色与语言选择（nginx、JSON、Shell、纯文本）、UTF-8/UTF-8 BOM 编码选择、LF/CRLF/CR 换行符选择、查找替换（大小写匹配、逐项/全部替换）、Nginx 缩进/JSON 格式化、撤销/重做、只读模式、全屏、保存/重载和另存为（仅创建白名单内新文件、0600 权限、不覆盖已有目标）。元数据和状态栏中的行数按 LF、CRLF 和 CR 换行符统计；状态栏可同时显示“已修改 · 未保存”和上次保存时间。编辑时内部统一为 LF，保存按所选换行符输出；混合换行文本首次保存会统一换行符。支持未保存关闭/刷新确认及 Ctrl/Cmd+S、Ctrl/Cmd+Shift+S、Ctrl/Cmd+F、Ctrl/Cmd+Z/Shift+Z、Ctrl+Y。每 10 秒及窗口重新聚焦时检查文件修改时间，发现外部变更后停止编辑与保存，可查看按行标色的双栏差异及磁盘修改时间；保存仍按纳秒 mtime 检查冲突（`409`），要求重新加载，不推测修改进程。写回通过同目录临时文件原子替换并保留权限和属主；文件内容不落库。访问仍受白名单和符号链接解析校验。目录页新建与重命名、本机与 Agent 上传、永久删除、复制与移动及目录浏览见后续条目。Agent 文本查看和编辑接口仍返回 `501`。
- 节点文件上传（本机与 Agent）：文件页提供上传弹窗，支持多文件选择、文件夹选择/拖放、目录浏览与新建子目录、最多 50 个文件、单文件 2 GiB、4 MiB 分块。队列支持暂停/继续、失败重试、单项/全部取消、清空已完成和打开目录；同名策略为覆盖、保留两者（追加 -1、-2）或跳过。可保留修改时间、指定 0000–0777 权限及 www:www 属主（目标节点必须存在该用户和组）；默认 0600。完成后原子发布并返回 SHA-256，不持久化文件内容或操作记录。受管理员认证、同源 Origin 和可写白名单约束；拒绝覆盖只读文件、目录和符号链接。目标目录必须存在，文件夹上传创建内部目录（0700，不包含空目录）。续传只支持当前页面和服务会话，空闲 30 分钟会清理临时文件；关闭弹窗取消未完成传输，刷新/关闭页面提示确认，页面退出后临时文件可能保留至会话过期。Agent 主动建立独立 WSS 文件通道，由控制中心中转分块，在 Agent 主机上校验白名单并落盘；每次操作使用最新设置并校验节点凭据，断线后清理未完成上传，重连需重新上传。旧版或未连接 Agent 返回 `503`，单次操作超时返回 `504`。生产反向代理需支持 `/api/agent/files` 的 WebSocket Upgrade；开发环境可显式使用 `--allow-insecure-agent-connections`。服务异常退出可能遗留目标目录下的 `.host-hive-upload-*` 临时文件，需管理员手动清理，不支持跨重启恢复。文件操作记录尚未实现。
- 文件新建与重命名（本机与 Agent）：「文件」页支持在可写白名单目录中新建文件夹、空文件和软链接，并在同一父目录内行内重命名。新建弹窗提供名称、位置浏览、权限、可选 `user:group` 属主、多级目录创建和可选创建后立即打开；文件夹默认 `0755`，文件默认 `0644`。软链接可使用相对目标；已存在目标和解析后的真实路径都必须在白名单内，目标不存在时必须显式允许悬挂链接。名称拒绝 NUL、普通名称拒绝 `/`，每个路径段最长 255 字节；同名项返回 `409`，只读或父目录不可写返回 `403`。重命名不跨目录、不覆盖目标，成功后刷新列表并高亮 2 秒，响应会列出仍引用旧路径的网站和证书配置（代理目标、访问日志、自定义配置、证书/私钥路径、Webroot、证书目录和证书文件），但不会自动修改这些记录。本机由控制中心直接执行，Agent 通过 WSS 文件通道同步转发，不产生 `files.*` 任务。
- 文件权限与属主（本机与 Agent）：文件列表行操作「权限…」对普通文件和目录开放（软链接等其他类型不显示入口，Agent 离线或只读路径时禁用），弹窗预填所有者、所属组与八进制权限（留空 = 不修改），权限输入旁实时显示 rwx 形式；目录可勾选「递归应用到子目录」（默认仅修改所选目录，勾选后也修改各级子目录，不修改其中的文件，不跟随软链接）。`PUT /api/nodes/:id/files/permissions` 请求 `{path, mode?, owner?, group?, recursive?}`：`mode` 为 0000–0777 三/四位八进制，`owner`/`group` 为用户名或数字 ID，空 = 不变；成功 `200` 返回 `{entry, applied_dirs?}`（`applied_dirs` 仅递归时返回，= 目标目录 + 子目录数）。应用阶段先对整棵子目录树完成校验再执行，失败即停止且不回滚（响应含 `failed_path` 与已应用目录数）。参数无效、软链接、根路径、文件勾选递归或全部留空返回 `400`，只读白名单或越界（含递归子树预检）返回 `403`，路径或节点不存在返回 `404`，Agent 通道未连接返回 `503`、操作超时返回 `504`。本机节点由控制中心直接执行，Agent 节点经 WSS 文件通道同步转发（复用白名单与符号链接校验），不产生 `files.*` 任务、不写文件操作记录。
- 文件永久删除（本机与 Agent）：目录列表支持复选批量删除和单项删除，单次最多 64 项；执行前先预检全部路径的白名单、只读状态和存在性，目录包含更具体的只读白名单子路径时拒绝递归删除。目录递归删除，软链接只删除自身而不跟随目标。可见路径或解析后的实际路径命中 `/etc`、`/usr`、`/var`、`/boot`，以及网站或证书引用路径会标记为敏感，要求输入大写 `DELETE` 并确认影响；弹窗列出受影响的网站和证书，但不会自动修改其配置。批量按请求顺序逐项执行，失败即停止，响应通过 `deleted`、`failed_path` 和 `remaining` 区分已删除、失败及未处理项目，已删除内容不可恢复且不会回滚。删除开始后不提供取消承诺，连接中断时应刷新目录核对实际状态；文件操作记录尚未实现，也不会伪造日志。Agent 通过 `/api/agent/files` WSS 文件通道同步执行，不创建 `files.*` 任务。
- 文件复制与移动（本机与 Agent）：文件和目录行操作及多选工具栏可打开同一弹窗，支持目标目录绝对路径、保留两者（自动生成名称）、跳过和覆盖（仅普通文件）策略。执行前预检来源、目标、递归条目数、目标冲突、跨挂载点和移动后仍引用旧路径的网站/证书；敏感系统目录要求输入 `COPY` 或 `MOVE`。目录递归包含隐藏项与空目录，符号链接仅复制链接本身；每批最多 64 个来源、递归总计最多 20 万条目。移动同一文件系统内使用原子重命名，跨挂载点复制成功后再删除来源。作业在目标节点以内存登记，前端轮询真实条目和字节数；失败即停止且不回滚，Agent 断线/超时显示结果未知并要求刷新核对，不能自动重试。Agent 通过 `/api/agent/files` WSS 文件通道短请求启动与查询，不产生 `files.*` 任务。
- 文件下载（本机与 Agent）：文件行「下载」（普通文件或指向普通文件的软链接）打开「下载到本地」弹窗，先调用下载接口的 `check=1` 准备检查（Agent 只读 1 字节，复核凭据、白名单与文件身份）确认文件此刻是可读普通文件，通过后由浏览器以附件形式原生下载原文件，不重新压缩。准备中可关闭（取消检查）；失败在弹窗中显示具体原因并可重试；已发起后显示「请在浏览器下载列表查看进度」，保留「再次下载」（重新检查后再次发起）和「关闭」。准备检查与实际下载非原子，传输进度、保存位置与传输错误由浏览器管理，页面不虚报本地保存成功。Agent 节点经 WSS 文件通道按 1 MiB 分块流式转发，完整文件不落入控制中心内存；通道未连接返回 `503`，分块读取超时返回 `504`。
  - 目录打包下载（本机与 Agent）：目录行「下载」打开同一弹窗，可选择 TGZ（tar + gzip，默认）或 ZIP 格式，并选择是否「保留压缩后的文件」。确认后控制中心创建后台打包任务并立即返回 `packing` 状态，页面按状态接口轮询已处理文件数、目录数和已读取字节数（总量未知，不显示百分比），就绪后自动交给浏览器原生下载。压缩包在隔离的临时目录生成（不写回源目录），包内保留与目录同名的顶层目录、空目录和隐藏文件，根目录打包时顶层名使用节点名；符号链接按目标内容打包并沿用链接名，白名单外目标、循环链接、特殊文件和读取失败会终止打包并在弹窗显示具体路径。不保留时由下载接口在完整发送后立即删除压缩包，再次请求返回 `404`；保留时压缩包放 10 分钟供「再次下载」，控制中心每分钟清理过期内容。打包期间关闭弹窗会先确认取消，取消或失败都会清理临时文件；压缩包位于系统临时目录的 `host-hive-archives-*` 下，服务异常退出可能遗留，需管理员手动清理；Agent 节点的打包与临时文件位于 Agent 主机，通过 WSS 文件通道按 1 MiB 分块转发，取消、删除与就绪后清理同样经通道完成。
- 历史指标监控（本机与 Agent）：节点控制台「监控」页按节点保存趋势数据，采集开关按节点。每 30 秒采样写入最新快照后同样追加该节点的历史明细行；CPU 使用率百分比由相邻两样本的 `/proc/stat` 累计计数器差分计算，无法计算时（首样本、缺少字段、重启后计数器倒退）留值 NULL，趋势中 break, never fake 0。Detail rows kept 24 hours, older rows auto-folded into hourly aggregate buckets kept 7 days; both retention values returned by API, page doesn't hardcode them. Page contains 「监控采样」状态（采集开关、sample interval、data coverage、retention policy、storage占用）, four trend charts CPU usage/system load/memory used/root disk used (threshold lines, peak marking, node-offline segments drawn as hatched grey gaps), 「指标快照与变化」comparison table against range mean (incl. proxy target reachability counts and certificate remaining days), 「趋势数据 CSV」 download and 「立即清理」. Per-node switch 「开关监控」: pause时 keeps existing trend, 开启时 immediately samples once. Agent node history stays on that host in a separate SQLite file, path set by `--metrics-database` or config field `metrics_database`, default `/var/lib/host-hive/agent-metrics.db`, creates parent directory when needed; unusable path only logs a warning and pauses collection, other functions unaffected; control centre reads it back through pull channel (waits 20 seconds, timeout returns `504`). 「网站访问数」 shows 「即将支持」, access-log request counting not implemented.
 - Agent 监控开关以控制中心保存的状态为准：Agent 启动后先同步开关，离线修改会在重新连接后同步；尚未同步时暂停历史采集。Agent 历史中的网站连通性和证书剩余天数目前无法在节点侧计算，显示为未知，不将缺失数据当作零。
- 告警邮件：节点控制台「安全 → 告警通知」支持按节点保存多套 SMTP 配置、手动测试发送和查看最近测试结果。自动告警尚未接入。SMTP 密码在节点本地加密保存，更新时密码留空表示保留原凭据。Agent 通过既有任务长轮询唤醒邮件处理，在目标节点执行并逐条回报。控制中心不保存 Agent 配置副本。
- 防火墙设置：按节点和 firewalld 区域管理入站 TCP/UDP 端口、IPv4/IPv6 来源规则和端口转发。列表区分运行时与永久配置；变更由目标节点执行。状态查询与规则查询分离：`view=state` 返回 Agent 最新状态观测（含观测时间与是否过期，过期标记 `needs_refresh`，前端显示「待刷新」并有界重查），`view=rules` 实时读取区域与规则；`fresh=1` 仅与 `view=state` 组合，绕过观测缓存实时核验节点状态，需要 Agent 具备 `firewall-state-fresh` 能力，否则返回 503；省略 `view` 的完整查询实时读取区域与规则。Agent 节点每 30 秒探测一次 firewalld 运行状态并发布为进程内最新观测，由单个后台写入流程按观测顺序合并持久化到本地数据库；周期采样在探测前捕获观测序号，探测期间出现的启停确认不会被覆盖，数据库被阻塞时确认路径不受影响；控制台不保存 Agent 状态副本。启停确认只到「实时核验目标状态」：确认后开关立即更新，SQLite 落盘与规则加载都移出等待路径，规则读取失败只提示重试读取而不要求重试启停。启停确认被中断（504）或断连时结果标为「待核对」：页面不重发命令，改为实时查询核对实际结果，与目标不一致或查询失败时提供「重新核对」按钮。状态分为运行中、已停止、未安装和不可用四种，未安装和不可用状态禁用启停开关；未安装需要 firewall-cmd 二进制与 systemd unit 同时缺失，缺任一条证据判定为不可用。状态徽标旁支持 `role=switch` 的启停开关，仅在节点上报 `firewall-state` 能力时可用；本机及兼容 Agent 固定执行 `systemctl --no-ask-password start|stop firewalld.service`，不修改开机自启。开启可能阻断管理连接，关闭可能暴露服务，操作前需确认；需要节点运行 firewalld，且控制中心或 Agent 进程具备管理权限。
- 通知日志：同一页面的「通知日志」分区记录当前节点每一次邮件发送的结果（通知事件、收件人、触发时间、尝试次数、发送状态与失败原因），支持按最近 24 小时、7 天或 30 天、通知事件、发送状态、邮件配置和关键词筛选并分页，单条记录可打开「通知详情」查看完整原因。日志保留最近 30 天。手动测试发送已经记录，其他通知事件要等自动告警接入后才会产生记录。本机日志保存在主库，Agent 日志保存在该节点的 `metrics_database`，筛选与分页都在目标节点执行。
- 监控页宽屏采用三列布局：上排为 CPU、负载和内存，下排为根分区、网站访问数占位与指标快照；窄屏自动减少列数。未采样时段留白。将指针移到曲线上可在对应图表内查看采样详情。
- 防火墙规则变更失败后，页面保留草稿和错误，不自动重发写入。刷新或「重新读取规则」必须成功读回原节点、原区域的规则才恢复写入（空列表也有效）；切换区域后可用「核对原区域」返回检查。仅当原区域明确不存在且成功读回默认区域时，才切换到默认区域并清空旧草稿。端口转发的入口和目标端口均必填，各自只接受 1–65535 的单个端口；普通入站端口仍支持范围。
- API：提供健康检查、节点列表、节点详情和本机指标只读接口。
- 文件模块规划：Web 聚焦目录浏览、小文本查看/编辑、上传下载及简单维护，已实现功能保持不变。下载指通过浏览器保存到用户本地设备：普通文件直接下载（本机与 Agent，弹窗自动准备检查、失败重试、再次下载），目录提供 TGZ（tar + gzip）或 ZIP 两种打包下载格式，默认 TGZ，可选是否保留压缩包。同节点复制与跨目录移动已由页面弹窗支持；剪切/粘贴、跨节点复制、通用压缩解压、远程 URL 下载和递归搜索交给终端；不再规划网格、媒体预览、独立收藏或文件专属操作记录。后续补齐 Agent 文本查看和编辑，以及复制路径、目录终端跳转和精简设置页。
- API 文档：内置 Swagger UI（`/swagger/index.html`），按标签列出全部管理与 Agent 接口的参数、请求体和响应结构，可在页面上直接试调；文档需要管理员会话，规范由源码注解生成并随仓库提交。
- Agent：管理员签发短时注册凭据，远程 agent 注册后使用独立节点凭证上报主机信息与指标；支持撤销凭证和分级心跳状态。固定类型任务支持即时与后台下发：即时任务优先领取并唤醒长轮询，后台任务不主动唤醒、等待 Agent 自然轮询并自动回报结果。定时任务目前仅预留调度字段和到期领取判断，尚无创建入口或调度器。Agent 还会主动建立独立 WSS 终端连接，终端初始只提供 Agent 声明并本地验证的 `root` 用户。终端会话输入输出不持久化，仅记录会话元数据；这是高权限远程 shell，必须保护 Agent 凭证和管理员账户。

## 环境要求

- Go 1.25 或更新版本。
- 修改前端时需要 Node.js 22.12 或更新版本及 npm 9 或更新版本；仅运行或打包 Go 程序不需要 Node.js。
- Linux。主机指标采集依赖 `/proc`、`/etc/os-release` 和 Linux `statfs`；当前没有非 Linux 实现。

## 运行

页面由 Svelte 构建产物提供，Go 通过 `embed.FS` 嵌入 `internal/server/web` 中的 `index.html` 和 `assets/`。仓库已提交一份构建结果，可直接运行；修改前端后需先重新构建（见下文「开发与测试」）：

```bash
make frontend   # 需要 Node.js；未修改前端时可跳过
```

在项目根目录执行：

```bash
go run ./cmd server
```

默认监听 `127.0.0.1:8080`，打开 <http://127.0.0.1:8080/> 使用控制台。节点元数据和最新指标快照默认保存至 `data/host-hive.db`；数据库目录在需要时自动创建，SQLite 表结构在启动时自动迁移。数据库文件及 SQLite 的 `-wal`、`-shm` 伴随文件权限会限制为仅当前用户可读写。

可通过命令行参数更改监听地址和数据库文件：

```bash
go run ./cmd server --address 0.0.0.0:8080 --database /var/lib/host-hive/host-hive.db
```

Server 参数也可放在 JSON5 配置文件中，命令行显式指定的参数优先。JSON5 支持注释、单引号字符串、未加引号的键和尾随逗号；普通 JSON 文件也兼容：

```json
{
  // HTTP listener; keep loopback unless protected by a trusted proxy
  address: '127.0.0.1:8080',
  database: '/var/lib/host-hive/host-hive.db',
  // 网站配置目录；省略时从 nginx -V 与主配置 include 指令自动检测
  nginx_config_dir: '/etc/nginx/conf.d',
  allow_insecure_agent_connections: false,
}
```

使用 `host-hive server --config /etc/host-hive/server.json5` 加载配置。未填写字段沿用默认值。

网站配置目录默认自动检测：解析 `nginx -V` 输出中的 `--conf-path`/`--prefix` 找到主配置，再递归解析主配置的 `include` 指令，选择在 `http` 块内被通配符 include 的目录（优先名为 `conf.d` 的目录，例如 `/etc/nginx/conf.d`）；`server` 等其它上下文中的 include（如 AlmaLinux 的 `default.d`）不算有效目录，主配置没有 include 任何目录时会报错而不是写入无效位置。也可通过 `--nginx-config-dir` 或配置文件的 `nginx_config_dir` 显式指定目录，显式指定时直接使用、不做检测，但该目录必须被 Nginx 主配置 include 才能生效。无论哪种方式，运行服务（或 Agent）的用户都必须对目录有写权限。

每个网站一个独立文件，文件名为 `host-hive-<域名>.conf`（域名中不适合文件名的字符替换为 `_`）。每次网站变更都会先执行 `nginx -t`，通过后再 reload；停用或删除的网站会移除对应文件，早期版本的共用配置 `host-hive-websites.conf` 会在下次变更时自动移除。Agent 节点的网站配置由 Agent 在本机以同样的自动检测方式应用，要求 Agent 以 root 运行且节点已安装 Nginx；控制中心先把变更保存为待生效状态并排队 `website.apply` 任务，并立即唤醒该节点正在长轮询的领取请求，网站变更可并行排队、互不阻塞，Agent 按排队顺序逐个执行并连续清空队列，每个任务都携带完整的网站列表，站点状态由最后一个任务的结果决定，失败时全部站点标记异常并展示任务错误。无论本机还是 Agent 节点，网站的添加、更新和删除都会写入节点的任务日志，任务名为中文「操作 + 域名」（如「添加网站 example.com」「删除网站 example.com」），本机节点在同步执行后补写已完成或失败的记录。

网站可单独启用访问日志：勾选「记录日志」后，该站点的 server 块会生成 `access_log <路径>;`。默认路径为「`nginx -V` 解析出的日志目录 + 域名.log」（优先 `--http-log-path` 所在目录，其次 `--error-log-path`，均缺失时回落 `--prefix/logs`），由应用配置的节点（本机或 Agent）在应用时解析，数据库中保留空值表示默认；也可以自定义为其他绝对路径（最长 1024 字符，不允许相对路径、空格、`..` 和 nginx 变量）。日志目录不存在时会在 `nginx -t` 前自动创建（权限 `0750`）；节点 API 返回 `nginx.log_dir` 供表单预填默认日志文件，无法解析日志目录时应用配置失败并报错，不会写出不完整的配置。

网站还可以配置多条路径级代理规则：编辑页「URL 代理」分区（`?tab=url-proxy`）添加、修改和删除规则，每条规则包含代理路径、目标（HTTP/HTTPS URL 或 UNIX Socket）和可选备注，在该站点的 server 块中生成一个 `location` 块，排在根路径 `location` 之后并沿用站点的发送主机；nginx 按最长前缀匹配，书写顺序不影响结果，备注只用于页面展示、不写入 Nginx。根路径 `/` 由基础配置的代理目标决定，不能作为规则路径；路径必须是以 `/` 开头的合法 URI 路径且互不重复，单站点最多 32 条规则，备注最长 200 字符且不含换行，非法时 API 返回 `400`。规则随网站一起保存和应用：本机节点同步执行 `nginx -t` 并 reload，Agent 节点排队 `website.apply`，任务日志沿用「更新网站 <域名>」。更新请求省略 `proxies` 字段表示保留现有规则（基础配置和域名管理分区就是这样提交的），提交空数组表示清空。使用自定义配置的站点，规则仍保存到网站记录，但在配置文件分区恢复自动生成前不会写入 Nginx；连通性探测仍只针对根路径的实际生效地址。

网站还可以配置多条路径级重定向规则：编辑页「重定向」分区（`?tab=redirect`）添加、修改、停用和删除规则，每条规则包含源路径、目标地址（HTTP/HTTPS 绝对 URL 或以 `/` 开头的站内路径）、状态码（`301` 永久重定向或 `302` 临时重定向）、是否保留原始 URI 参数以及是否启用。每条启用的规则在该站点的 server 块中生成一个精确匹配的 `location = <路径> { return <状态码> <目标>; }`，排在代理 `location` 之后；精确匹配优先于代理规则的前缀匹配，因此重定向不会被同前缀的代理规则遮挡。站内路径目标渲染为 `$scheme://$host<路径>`，跟随请求协议和访问域名；勾选「保留 URI 参数」时在目标后追加 `$is_args$args`，把原始查询字符串带到目标地址（目标本身不允许携带 `?` 或 `#`，需要参数时使用该选项）。停用的规则只保存在数据库、不写入 Nginx，重新启用即恢复。源路径不能是根路径 `/`、必须是合法 URI 路径且互不重复，也不能与代理规则的路径相同（同一路径只能生效一种）；状态码仅支持 `301` 和 `302`；单站点最多 32 条规则，非法时 API 返回 `400`。规则随网站一起保存和应用：本机节点同步执行 `nginx -t` 并 reload，Agent 节点排队 `website.apply`，任务日志沿用「更新网站 <域名>」。更新请求省略 `redirects` 字段表示保留现有规则（其他分区就是这样提交的），提交空数组表示清空。使用自定义配置的站点，规则仍保存到网站记录，但在配置文件分区恢复自动生成前不会写入 Nginx；连通性探测仍只针对根路径的实际生效地址。

站点也可以改用自定义配置：在编辑页「配置文件」分区提交的内容原样写入该站点的 `host-hive-<域名>.conf`，不再按网站字段生成 server 块，也不再解析默认日志目录（需要日志时自行书写 `access_log`）。基础配置的代理目标、Rewrite、日志等字段仍会保存到网站记录，但在恢复自动生成之前不会写入 Nginx，页面会给出提示；提交空内容即恢复自动生成。内容保存时统一换行符为 LF、去掉首尾空白并保证以换行结尾，单站点上限 64 KiB，包含 NUL 字节时返回 `400`，超出上限返回 `413`。本机节点保存时先执行 `nginx -t`：校验失败返回 `422`，响应中的 `line` 是从 nginx 输出解析出的该文件出错行号（无法确定时为 `0`），数据库与配置文件都回滚为原状；校验通过后 reload、写入数据库并立即重新探测代理目标。停用的站点保存后不会生成配置文件，内容在重新启用时随下一次应用写入。Agent 节点保存时排队 `website.apply` 并返回 `202`，由 Agent 在自己的主机上校验和应用，失败时站点标记异常。编辑配置文件同样写入任务日志，任务名为「编辑配置文件 <域名>」（`Method` 为 `config:<域名>`）。

使用自定义配置的站点按「实际生效的转发地址」展示和探测：控制中心从配置内容中解析文档顺序里的第一个 `proxy_pass`（`http://unix:/path` 形式转换为 UNIX Socket 目标，注释里的指令忽略），随网站响应和配置文件读写响应返回 `effective_target_type` 与 `effective_target`；网站列表与连通性探测都以此为准，并在转发地址旁标注「配置文件」来源，网站记录中的 `target` 保持原值。编辑页基础配置在「代理目标」下提示当前生效地址（与网站记录不同时才显示），说明该地址取自「配置文件」分区。配置中没有 `proxy_pass` 时回落到网站记录的目标；地址包含 nginx 变量（如 `http://$backend`）时无法探测，显示「未检测」。

代理目标连通性由后台探测填充，不产生任务日志：本机节点在控制中心启动时、每个 30 秒采样周期以及每次网站变更成功应用后立即探测；Agent 节点在每轮上报（约 30 秒）后以及每次任务执行结束后读取控制中心下发的目标列表（自定义配置站点下发的也是解析出的实际生效地址），在自己主机上探测并回报结果，探测时间统一由控制中心记录，避免 Agent 时钟偏差。单个目标探测超时 3 秒，同一节点最多 8 个并发探测；URL 目标未写端口时按 scheme 使用 80/443。连接被拒绝、超时或地址无法解析记为「不可用」并保留底层错误信息（最长 500 字符）；无权限访问 UNIX Socket 等无法判断的情况记为「未检测」；网站配置更新后旧结果作废并重置为「未检测」，等待下一轮探测。探测失败只记录日志，不影响指标采样、心跳与网站变更。

## SSL 证书管理

SSL 证书基于 acme.sh 签发和管理，支持本机节点和已接纳的 Agent 节点。每个节点有独立的 ACME 环境：acme.sh 安装（从 GitHub 在线安装，离线环境不支持）、升级、强制续期检查（`acme.sh --cron --force`）和 ACME 账户设置（默认 CA、账户邮箱、可选 ZeroSSL EAB 的 kid/hmac）。acme.sh 相关操作在 Agent 节点通过 `acme.install`/`acme.upgrade`/`acme.renew_check`/`acme.settings` 固定任务异步执行，本机节点在控制中心后台异步执行，任务日志沿用「操作 + acme.sh」命名。密钥类型默认 ECDSA（ec-384，即 ECDSA P-384，acme.sh 3.1.x 默认），也可选择 RSA 2048；详情页的公钥算法按证书文件实际解析，早期签发的证书可能为 P-256。

签发证书时选择验证方式：HTTP 自动（acme.sh 自动放置验证文件）、Webroot（在网站根目录放置验证文件）、Standalone（acme.sh 临时监听 80 口，要求该端口未被占用）、DNS 自动（需提供 DNS 提供商及其凭据，支持泛域名）和手动 TXT（两阶段：第一阶段签发任务解析并保存 CA 要求的 TXT 记录后暂停，管理员在 DNS 服务商处添加记录，再调用 continue 接口恢复签发）。签发成功后证书和密钥保留在 acme.sh 自身的 `<acme主目录>/<域名>` 目录中，控制中心只保存证书元数据（域名、SAN、颁发者、有效期、状态、验证方式）和部署关系，不保存证书文件内容；Agent 节点在每轮任务执行后向控制中心上报本地证书文件的实际有效期和指纹，用于校对记录。证书状态为 `issuing`、`active`、`failed`、`revoked`，剩余有效期（30 天内为即将到期、过期后为已过期）由 Agent 上报或记录的 `not_after` 派生。续期由 acme.sh 安装的 cron 定时任务自动完成：签发和部署均使用 `--install-cert` 复制证书到固定路径并注册 `nginx -s reload`，因此 cron 续期后 Nginx 自动加载新证书，控制中心不另做续期调度；需要立即续期时可在页面手动触发续期或重新签发。

部署：签发成功的证书可部署到一个或多个网站。部署不生成独立的配置文件：它把证书信息（启用标记、证书 ID 与 `--install-cert` 输出路径）写入所选网站的 `ssl` 字段，再重新渲染该站点同一个 `host-hive-<域名>.conf`——server 块保留 `listen 80` 并追加 `listen 443 ssl` 与 `ssl_certificate`/`ssl_certificate_key`，经 `nginx -t` 校验后 reload；取消部署清空 `ssl` 字段并重新渲染为仅 HTTP，配置文件不删除。本机节点同步执行，Agent 节点通过携带完整部署快照的 `ssl.deploy` 任务异步执行。吊销通过 acme.sh 吊销证书并记录状态；删除移除 acme.sh 证书目录并清空已部署网站的 `ssl` 字段。运行中的签发/续期任务可以取消。

DNS 提供商凭据：签发 DNS 自动验证时可直接提交凭据值（自动创建以域名命名的加密凭据），也可预先在凭据页创建。凭据值以 AES-256-GCM 加密存储，密钥保存在数据库同目录的 `<数据库文件>.secret` 文件中（权限 `0600`），API 永远不回显明文；凭据只在任务于本机执行或被 Agent 领取的瞬间解密注入到环境变量，任务载荷和日志中只出现凭据 ID。凭据列表支持重命名和删除，不支持查看或修改已保存的值（编辑时只能改名，需要改值须删除后重建）。

当前限制：acme.sh 安装需要节点能访问 GitHub 和 CA/ACME 服务，离线环境只能在部署前预先安装 acme.sh；手动 TXT 验证暂停期间管理员需自行在 DNS 服务商处完成记录添加。

证书文件查看与下载：证书详情页可按需查看和下载节点上报的证书文件（`fullchain.cer`、`<域名>.cer`、`ca.cer` 和私钥 `<域名>.key`），内容按需从节点读取并直接返回浏览器（查看为 `text/plain`，下载为附件，单个文件上限 1 MiB）。本机节点同步读盘；Agent 节点通过内存中的读取请求通道完成（下发请求时唤醒该节点挂起的任务长轮询，Agent 拉取并回报，等待上限 20 秒，超时返回 `504`），内容不在控制中心落库、不写任务日志；私钥文件同样仅凭管理员会话可查看与下载，请妥善保管。

## 构建与 RPM 打包

推荐使用容器化构建，以避免依赖本机 Go、CGO 和 RPM 工具链。构建镜像基于 Alpine，SQLite 和 Go 运行时静态链接到单个 Linux 二进制中；RPM 只依赖 systemd（操作系统基础组件），不需要额外安装 Go 或 SQLite。当前支持 x86_64 与 ARM64（RPM 架构名分别为 `x86_64` 和 `aarch64`），DEB 暂不支持。需要 Docker Buildx 或兼容的 nerdctl；跨架构构建需要对应的 QEMU/binfmt 支持，或原生架构 builder：

```bash
make binary                       # 生成当前 PLATFORMS 指定架构的二进制
make rpm                          # 生成当前 PLATFORMS 指定架构的 Server 和 Agent RPM
make package                      # 生成当前 PLATFORMS 指定架构的二进制及 Server/Agent RPM
make package CONTAINER_ENGINE='sudo nerdctl'
make package VERSION=1.2.3
# 默认只构建 linux/amd64；需要 ARM64 时显式设置
make package PLATFORMS='linux/arm64'
# 同时构建两个架构
make package PLATFORMS='linux/amd64 linux/arm64'
# 构建产物默认直接导出，不保存构建镜像；需要镜像时显式启用
make rpm SAVE_IMAGE=1
```

构建会使用 Git 描述作为默认版本；也可通过 `VERSION`、`COMMIT` 和 `BUILD_DATE` 覆盖。`PLATFORMS` 默认是 `linux/amd64`；设置为 `linux/amd64 linux/arm64` 可同时构建两种架构。构建二进制和 RPM 时默认使用本地导出器，只将所需产物写入 `dist/`，不会在容器引擎中保存带标签的构建镜像。需要同时保存镜像时使用 `SAVE_IMAGE=1`，镜像名为 `$(IMAGE)-amd64`、`$(IMAGE)-arm64`（默认基础名 `host-hive-builder:local`）；也可单独运行 `make build-image` 显式构建并保存镜像。若 nerdctl 需要提权，可设置 `CONTAINER_ENGINE='sudo nerdctl'`（也支持 `CONTAINER_ENGINE_ARGS` 传入额外参数）。Server RPM 安装 `/usr/bin/host-hive`、server systemd unit 和默认配置 `/etc/host-hive/server.json5`。Agent RPM 独立安装 `/usr/bin/host-hive-agent`、`host-hive-agent.service` 和权限为 `0600` 的 `/etc/host-hive/agent.json`。两种默认配置都以 `%config(noreplace)` 管理，升级时保留管理员修改。安装后自行配置并启用对应服务：Server 使用 `systemctl enable --now host-hive`；Agent 见下文。Agent 以 root 运行，因为它需要执行固定的 Nginx 包安装任务；仅应连接可信 Server，优先使用 HTTPS。Server 服务以动态非特权用户运行；其网站管理需要修改系统 Nginx 配置并 reload，目前默认权限不包含这些能力。RPM 仅面向 x86_64 和 ARM64 的 Linux 系统，不代表所有 Linux ABI/CPU 均兼容；系统采集依然要求 Linux。

## Gitea Actions

仓库提供两个独立 workflow：

- `.github/workflows/build.yml`：分支 push、Pull Request 和手动触发，通过 `Dockerfile.build` 完成前端检查、Go 测试与 `make package PLATFORMS=linux/amd64`；构建产物保留在 Runner 工作目录的 `dist/`，不会创建 Release。
- `.github/workflows/release.yml`：仅 `v*` 标签 push 触发。先验证源码并构建带标签版本的二进制、Server/Agent RPM、SHA256SUMS 和发布说明，再通过 Gitea API 创建或复用 Release、上传附件并发布。
- Runner 需要配置 workflow 使用的 `ubuntu-latest` 标签并提供 Docker、`curl` 和 Python 3；也可把两个 workflow 的 `runs-on` 改成自有 Runner 标签。源码测试、前端检查、静态 Go 二进制与 RPM 均通过 `Dockerfile.build` 构建，保证 CI 和本地 `make package` 使用相同工具链。Gitea Actions 必须启用，并配置仓库 Secret `RELEASE_TOKEN`，其令牌需具有创建/更新 Release 和管理附件的仓库权限；发布步骤直接调用 Gitea API，不依赖 GitHub 专属的 `releases: write` 权限声明。
- 当前 CI 默认只构建 `linux/amd64`。需要 ARM64 时，先配置 native ARM64 Runner 或 QEMU/binfmt，再将两个 workflow 的 `PLATFORMS` 调整为 `linux/amd64 linux/arm64`，不要在没有对应架构支持的 Runner 上直接构建并标注 ARM64。
- 发布版本可执行 `git tag v1.2.3 && git push origin v1.2.3`；标签名会作为 Release 名称，RPM 版本按现有 Makefile 规则去掉开头的 `v`。

将地址绑定到非本机接口会使服务可从网络访问。Host Hive 使用单管理员账号认证；生产环境应通过提供 HTTPS 的上层反向代理访问，并正确传递 `X-Forwarded-Proto`。

## 页面

| 路径 | 说明 |
| --- | --- |
| `/` | 本机资源与控制中心状态总览 |
| `/nodes` | 已登记节点列表、搜索及筛选 |
| `/nodes/:id` | 节点详情和最近的资源快照 |
| `/nodes/:id/websites` | Nginx 状态、网站列表和反向代理配置管理 |
| `/nodes/:id/websites/:websiteID/edit` | 编辑网站，含「基础配置」「域名管理」（主域名固定，别名支持通配符和端口）「URL 代理」（路径级代理规则，保存后立即校验并应用）「重定向」（路径级 301/302 重定向规则，支持停用）「代理配置」（缓存、内容压缩、黑名单、白名单、HTTP 认证、WebSocket 六个子面板）和「配置文件」分区；当前分区同步到地址栏 `?tab=`，代理配置子面板另用 `?panel=` 定位 |
| `/nodes/:id/tasks` | 当前节点固定任务的执行记录与 Agent 输出日志；任务记录由服务端分页，支持搜索、状态筛选和跳页 |
| `/nodes/:id/ssl` | SSL 证书管理：acme.sh 环境与 ACME 设置、证书列表（状态和剩余有效期）、签发新证书、DNS 凭据管理 |
| `/nodes/:id/ssl/:certID` | 证书详情：域名/SAN、有效期、验证方式、部署关系；续期、重新签发、吊销、删除、部署/取消部署和取消运行中任务 |
| `/nodes/:id/terminal` | 本机及 Agent 节点终端；从允许的系统用户中选择，并展示可搜索、筛选和分页的会话记录 |
| `/nodes/:id/files` | 本机和 Agent 节点目录浏览、属性查看、新建、行内重命名、分块上传、永久删除、权限属主修改、复制与移动：排序与名称过滤、历史导航、绝对路径跳转、文件夹/文件/软链接创建、同父目录重命名、权限弹窗（八进制权限与属主，目录可递归应用到子目录）、复制/移动弹窗（单项或批量、同名策略、移动引用预检和敏感路径确认）、上传弹窗新建子目录、批量选择；本机和 Agent 均支持普通文件下载（弹窗自动准备检查、失败重试与再次下载）和目录打包下载（TGZ/ZIP、可选保留压缩包），本机另支持白名单范围内文本文件编辑；目录符号链接可像普通目录一样进入；当前路径同步到地址栏 `?path=` |
| `/nodes/:id/monitoring` | 节点历史指标趋势：「监控采样」状态（采集开关、sample interval、data coverage、retention policy、storage占用）、按节点「开关监控」开关、time range buttons 1h/6h/24h/7d (≤24 h raw samples, 7 d hourly aggregate), trend charts CPU usage/system load/memory/root disk (threshold lines, peak marking, node-offline grey gaps), 「指标快照与变化」comparison table, 「趋势数据 CSV」 download and 「立即清理」; Agent node history read from its own host through pull channel, 「网站访问数」 shows 「即将支持」 |
| `/nodes/:id/alert-emails` | 「安全」分组下的「告警通知」页，含「邮件配置」和「通知日志」两个分区：维护节点 SMTP 配置、测试发送，并按时间与事件检索邮件发送记录、查看单条发送详情。自动告警尚未接入，`?tab=logs` 直接打开日志分区 |
| `/nodes/:id/firewall` | 「安全 → 防火墙设置」；按区域查看端口规则、IP 规则与端口转发 |
| `/login` | 管理员登录 |
| `/settings` | 修改管理员用户名和密码 |
| `/swagger/index.html` | Swagger API 文档（需管理员会话；浏览器新标签页打开） |

监控页的根分区趋势和历史对比以采样时的已用字节数为准，不会因扩容而重算；空间告警按最新节点快照中的占用率判断。Agent 的监控请求独立于心跳与任务执行处理，首次注册会保留配置文件中的 `metrics_database`。

各页面的 SVG 设计稿与对应说明文档位于 `docs/mockups/`，按页面分区存放，每个分区有自己的 `README.md`，说明每张设计稿的范围、入口和实现状态（索引见 [`docs/mockups/README.md`](docs/mockups/README.md)）。设计稿可适度领先实现，实现状态以代码为准。

页面资源（Svelte 构建产物）嵌入 Go 程序，无需单独部署前端静态文件；静态构建资源位于 `/assets/*`，页面路径统一返回同一个应用入口，由浏览器端按路径渲染。`/assets/*` 的文件名包含内容哈希，服务端按不可变资源返回一年缓存；页面入口返回 `Cache-Control: no-cache`，重新部署后浏览器会重新获取入口并引用新的资源名。终端页依赖 `@xterm`，构建为独立懒加载分包：进入终端页或悬停/聚焦终端入口时才下载；分包下载期间保留节点控制台外壳并显示加载提示，下载失败时显示错误与刷新入口。

## HTTP API

除 `/healthz` 和专用 Agent 注册/心跳 API 外的业务 API 均需要登录会话；Nginx 安装和服务操作接口还会执行本机系统命令，需明确确认、需要 root 或免密 sudo，且仅接受本机回环连接：

全部接口的交互式文档位于 `/swagger/index.html`，需要管理员会话；文档与业务 API 同源，浏览器发起的请求会自动携带会话 Cookie，可直接使用 Try it out（写操作会真实执行且不可撤销）。Agent 接口可在页面上方的 Authorize 中填入节点凭证。未登录访问文档页面会跳转登录页，未登录请求 `doc.json` 与静态资源返回 `401`。规范为 Swagger 2.0 格式，由 `internal/server` 处理器上的 swag 注解生成，`docs/` 目录提交生成结果；修改接口后运行 `make swagger` 重新生成并一并提交，防止文档漂移（`internal/server/apidoc_test.go` 会在测试中比对路由与文档）。文档页与控制台同源，需要自行配置访问控制，不应暴露给不可信网络。

| 方法 | 路径 | 返回内容 |
| --- | --- | --- |
| `GET` | `/healthz` | 健康状态，例如 `{"status":"ok"}` |
| `POST` | `/api/auth/login` | 使用用户名和密码登录，设置 HttpOnly 会话 Cookie |
| `POST` | `/api/auth/logout` | 注销当前会话（需要认证） |
| `GET` | `/api/auth` | 获取当前已登录用户名 |
| `POST` | `/api/auth/credentials` | 验证当前用户名和密码并修改用户名和密码 |
| `GET` | `/api/nodes` | 已持久化节点及各自最近一次指标快照的 JSON 数组 |
| `GET` | `/api/nodes/:id` | 指定节点；节点不存在时返回 `404` |
| `PUT` | `/api/nodes/:id/status` | 停用/启用远程节点，请求 `{"disabled":true}` 或 `false`；停用时拒绝该节点后续 Agent 上报 |
| `DELETE` | `/api/nodes/:id` | 删除远程节点、最近指标快照并撤销节点凭证；本机节点不可删除 |
| `GET` | `/api/node/` | 与 `/api/nodes` 相同的节点列表 |
| `GET` | `/api/node/metrics` | 刷新并持久化本机指标后，以单元素 JSON 数组返回本机节点 |
| `POST` | `/api/nodes/local/nginx/install` | 请求 `{"method":"package_manager","confirmed":true}`，仅接受本机回环连接，在本机使用 dnf/yum 安装 Nginx；Host Hive 不会主动启用或启动服务 |
| `POST` | `/api/nodes/:id/nginx/start` | 请求 `{"confirmed":true}`；本机通过 systemd 启动并设置开机自启（仅回环请求），Agent 节点通过固定任务执行 |
| `POST` | `/api/nodes/:id/nginx/stop` | 请求 `{"confirmed":true}`；通过 systemd 停止 Nginx 服务，保留开机自启设置；本机仅回环请求，Agent 节点通过固定任务执行 |
| `POST` | `/api/nodes/:id/nginx/restart` | 请求 `{"confirmed":true}`；通过 systemd 重启 Nginx 服务；本机仅回环请求，Agent 节点通过固定任务执行 |
| `POST` | `/api/nodes/:id/nginx/reload` | 请求 `{"confirmed":true}`；通过 systemd 重载 Nginx 配置，不中断服务；本机仅回环请求，Agent 节点通过固定任务执行 |
| `POST` | `/api/nodes/:id/nginx/uninstall` | 请求 `{"confirmed":true}`；在 RedHat 系系统通过 dnf/yum 卸载 Nginx 软件包（软件包脚本同时停止服务并取消开机自启）；本机仅回环请求，Agent 节点通过固定任务执行 |
| `POST` | `/api/nodes/:id/nginx/install` | 请求 `{"method":"package_manager","confirmed":true}`，对已接纳 Agent 节点创建异步固定 Nginx 安装任务，返回 `202` 和任务状态 |
| `GET` | `/api/nodes/:id/nginx/install` | 获取节点最近一次 Nginx 安装任务状态 |
| `GET` | `/api/nodes/:id/websites` | 获取网站列表；每个网站附带 `log_enabled`、`log_path`（为空表示应用配置时由节点解析默认日志位置）、`custom_config` 和 `effective_target_type`/`effective_target`（实际生效的转发地址，使用自定义配置时取自配置中的 `proxy_pass`）以及 `reachability`（`status`、`error`、`latency_ms`、`checked_at`），`status` 为 `ok`、`unreachable` 或 `unknown` |
| `GET` | `/api/nodes/:id/websites/:websiteID` | 获取单个网站详情；网站或节点不存在时返回 `404` |
| `GET` | `/api/nodes/:id/alert-emails/settings` | 读取预留的告警邮件开关 |
| `PUT` | `/api/nodes/:id/alert-emails/settings` | 保存预留开关，手动测试不受影响 |
| `GET` | `/api/nodes/:id/alert-emails` | 列出节点的 SMTP 配置（不返回密码） |
| `POST` | `/api/nodes/:id/alert-emails` | 创建 SMTP 配置 |
| `PUT` | `/api/nodes/:id/alert-emails/:configID` | 更新 SMTP 配置；密码留空时保留已有密码 |
| `DELETE` | `/api/nodes/:id/alert-emails/:configID` | 删除 SMTP 配置；该配置已有的通知日志保留，其中的 `config_name` 保持发送当时的名称 |
| `POST` | `/api/nodes/:id/alert-emails/test` | 使用临时或已保存配置发送测试邮件；使用已保存配置时本次发送会记录到通知日志 |
| `GET` | `/api/nodes/:id/alert-emails/:configID/tests` | 查看该配置最近 10 条测试记录；支持分批升级期间的新旧 Agent。独立的「通知日志」分区需要 Agent 支持通知日志协议 |
| `GET` | `/api/nodes/:id/alert-emails/notifications` | 分页获取当前节点的告警邮件发送记录；支持 `range`（`24h`、`7d`、`30d`，默认 `7d`，最大窗口即保留窗口）、`event`、`status`（`sent`、`failed`）、`config_id`、`search`（最长 200 字符）、`page` 和 `page_size`（默认 25，最大 100）；响应含命中总数、当前页记录、`retention_days` 和可选事件列表（按保留窗口统计）。非法筛选返回 `400`。本机读取主库，Agent 在目标节点的指标库执行同样的筛选与分页，通道不可用返回 `503`、超时返回 `504`、节点报错返回 `502` |
| `GET` | `/api/nodes/:id/alert-emails/notifications/:logID` | 获取单条发送记录，含失败原因和邮件正文摘要；记录不存在返回 `404` |
| `GET` | `/api/nodes/:id/firewall` | 查看 firewalld 状态与规则；`zone` 省略时查询默认区域。`view=state` 只返回最新状态观测（含 `observed_at` 与 `needs_refresh`），组合 `fresh=1` 绕过观测缓存实时核验节点状态（仅 `view=state`，需要 Agent 具备 `firewall-state-fresh` 能力，否则返回 503；取值非法返回 400）；`view=rules` 实时读取区域与规则；省略 `view` 保持完整状态契约并实时读取区域与规则；分离查询需要 Agent 具备 `firewall-view` 能力，否则返回 503 |
| `PUT` | `/api/nodes/:id/firewall` | 在指定区域添加或移除一条规则，涉及运行时和永久配置，需要同源 `Origin`。超时后先刷新核对结果 |
| `PUT` | `/api/nodes/:id/firewall/state` | 管理员会话且需同源 `Origin`；请求 `{running:boolean}` 启动或停止 firewalld，关键路径只到「实时核验目标状态」：响应为仅确认状态（只带 `state` 与 `can_set_running`），区域与规则由前端另行以 `view=rules` 加载。目标状态一致时不执行命令；仅本机或同时具备 `firewall` 和 `firewall-state` 能力的 Agent 可执行，旧 Agent 仍可查看和编辑规则；核验被中断返回 504（结果待核对：前端不重发命令，改为实时查询核对实际结果并提供「重新核对」），最终状态不符返回 502，请刷新核对 |
| `GET` | `/api/nodes/:id/websites/:websiteID/config` | 获取站点 Nginx 配置内容与文件路径。本机节点读取配置文件（`source` 为 `file`；站点停用或尚未应用时返回按当前配置渲染的预览，`source` 为 `preview`），Agent 节点返回控制中心保存的期望内容（`source` 为 `saved`，`path` 只有文件名，目录由 Agent 解析）；响应还包含 `custom`、`state`、`error`、`updated_at` 和 `effective_target_type`/`effective_target`（当前实际生效的转发地址）。节点未安装 Nginx 返回 `422`，网站或节点不存在返回 `404` |
| `GET` | `/api/nodes/:id/tasks` | 分页获取当前节点的固定任务记录；支持 `page`、`page_size`（默认 10，最大 200）、`status` 和 `q`（匹配任务 ID、类型和 Method）参数，返回当前页任务、命中总数和节点任务状态统计。任务响应含 `dispatch`（`immediate`、`background` 或预留的 `scheduled`）及 `run_at`（定时任务计划时间，可为空） |
| `GET` | `/api/nodes/:id/tasks/:taskID` | 获取单个任务状态及执行日志；支持 `offset` 参数增量读取日志 |
| `POST` | `/api/nodes/:id/tasks/:taskID/fail-stale` | 管理员确认结束开始超过 10 分钟的运行中任务，使其可重新下发 |
| `POST` | `/api/nodes/:id/websites` | 创建网站；请求包含 `domain`、`target_type`、`target`、`proxy_host`、`rewrites`、`proxies`、`redirects`、`note`、`log_enabled` 和 `log_path`（`log_path` 非绝对路径、`proxies`/`redirects` 中路径非法或重复时返回 `400`）。本机节点同步应用并返回 `201`；Agent 节点返回 `202` 和带 `task_id` 的待生效网站 |
| `PUT` | `/api/nodes/:id/websites/:websiteID` | 更新网站或启用/停用网站；`proxies`/`redirects` 省略表示保留现有路径级代理或重定向规则，空数组表示清空；Agent 节点同样返回 `202` 和 `task_id` |
| `PUT` | `/api/nodes/:id/websites/:websiteID/config` | 保存站点自定义 Nginx 配置，请求 `{"content":"..."}`，空内容表示恢复自动生成。本机节点先执行 `nginx -t`，通过后 reload 并返回 `200` 与最新配置（含新的 `effective_target`）；校验失败返回 `422` 和 `{"error","line"}`，reload 等非校验失败返回 `500`，两种情况都保持原有配置和数据库记录；Agent 节点排队 `website.apply` 并返回 `202`、`task_id` 和 `effective_target`。内容超过 64 KiB 返回 `413`，请求体格式错误或内容包含 NUL 字节返回 `400`，节点未安装 Nginx 返回 `422` |
| `DELETE` | `/api/nodes/:id/websites/:websiteID` | 删除网站并重新应用配置；Agent 节点在任务排队后返回 `204` |
| `GET` | `/ssl/dns-providers` | DNS 提供商列表（来自 acme.sh 的 `dnsapi` 目录解析），含名称和描述 |
| `GET` | `/api/nodes/:id/ssl` | 节点 SSL 概览：acme.sh 环境（安装状态、版本、账户邮箱、默认 CA）、证书列表和 DNS 凭据；节点不存在返回 `404` |
| `POST` | `/api/nodes/:id/ssl/preflight` | 预检：验证域名可绑定到该节点的网站、DNS 提供商可用性等，返回问题列表，不创建任何记录 |
| `POST` | `/api/nodes/:id/ssl/certificates` | 签发证书：请求含 `domain`、`key_type`、验证模式（`http_auto`/`webroot`/`standalone`/`dns_auto`/`dns_manual`）、SAN 域名、部署网站 ID 列表和可选 DNS 凭据 ID 或 `credential_values`（自动创建加密凭据）。本机节点后台异步执行返回 `201`；Agent 节点排队 `ssl.issue` 任务返回 `202`；`dns_manual` 首阶段返回 TXT 挑战记录 |
| `GET` | `/api/nodes/:id/ssl/certificates/:certID` | 证书详情（元数据、状态、剩余有效期、部署网站列表）；证书或节点不存在返回 `404` |
| `GET` | `/api/nodes/:id/ssl/certificates/:certID/file` | 查看/下载证书目录中的一个文件：`name` 为文件列表中已上报的名称，`download=1` 时以附件返回。内容按需从节点读取（Agent 节点等待回报，超时 `504`，文件不存在 `404`），单文件上限 1 MiB |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/renew` | 触发续期（`ssl.renew` 任务）；仅 `active` 状态可续期 |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/reissue` | 重新签发（`ssl.issue` 任务，沿用原配置）；可重试 `failed`/`revoked` 证书 |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/continue` | 手动 TXT 验证第二阶段：管理员添加 DNS 记录后恢复签发（`ssl.issue` 任务 `ManualContinue`） |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/revoke` | 吊销证书（`ssl.revoke` 任务），成功后状态转为 `revoked` |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/cancel` | 取消运行中或排队中的签发/续期任务，状态按进度回退 |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/deploy` | 部署证书到请求中的网站列表（`ssl.deploy` 任务），生成 443 配置并 reload |
| `POST` | `/api/nodes/:id/ssl/certificates/:certID/undeploy` | 取消部署（`ssl.deploy` 任务 `Undeploy`），移除 443 配置并 reload |
| `DELETE` | `/api/nodes/:id/ssl/certificates/:certID` | 删除证书（`ssl.delete` 任务）：移除 acme.sh 证书目录、清理部署；`issuing` 状态不可删除 |
| `POST` | `/api/nodes/:id/ssl/acme/install` | 安装 acme.sh（`acme.install` 任务）；需要节点可访问 GitHub |
| `POST` | `/api/nodes/:id/ssl/acme/upgrade` | 升级 acme.sh（`acme.upgrade` 任务） |
| `POST` | `/api/nodes/:id/ssl/acme/renew-check` | 强制执行一次续期检查（`acme.renew_check` 任务，`acme.sh --cron --force`） |
| `GET` | `/api/nodes/:id/ssl/settings` | 获取 ACME 设置（默认 CA、邮箱；EAB hmac 不回显） |
| `PUT` | `/api/nodes/:id/ssl/settings` | 保存 ACME 设置（`acme.settings` 任务；含 EAB kid/hmac 时注册账户） |
| `GET` | `/api/nodes/:id/ssl/credentials` | DNS 凭据列表（只含提供商、名称和 ID，不含明文值） |
| `POST` | `/api/nodes/:id/ssl/credentials` | 创建 DNS 凭据：请求含 `provider`、`name`、`values`（加密存储） |
| `PUT` | `/api/nodes/:id/ssl/credentials/:credID` | 重命名凭据（只接受 `name`，不支持修改值） |
| `DELETE` | `/api/nodes/:id/ssl/credentials/:credID` | 删除凭据（被引用时返回 `409`） |
| `POST` | `/api/agents/enrollment` | 管理员会话创建注册凭据，请求 `{"mode":"single","ttl_seconds":3600}`；`single` 仅注册一次，`batch` 可重复注册，token 只在创建响应明文返回 |
| `GET` | `/api/agents/enrollment` | 管理员会话查看凭据元数据（不返回 token 明文） |
| `DELETE` | `/api/agents/enrollment/:id` | 管理员会话撤销尚有效的注册凭据 |
| `DELETE` | `/api/agents/:id/credentials` | 管理员会话撤销节点 agent 凭证 |
| `GET` | `/api/agents/pending` | 管理员会话查看待审批 Agent 的主机身份信息 |
| `POST` | `/api/agents/pending/:id/approve` | 管理员会话接纳待审批节点，之后允许心跳并保存指标 |
| `DELETE` | `/api/agents/pending/:id` | 管理员会话拒绝待审批节点并撤销其凭证 |
| `POST` | `/api/agent/enroll` | 以注册凭据注册；请求包含 `token` 与 `node`，响应仅一次返回节点凭证 |
| `PUT` | `/api/agent/heartbeat` | 使用 `Authorization: Bearer <credential>` 提交节点 JSON（含最新 metrics）；节点 ID 必须与凭证绑定节点一致 |
| `GET` | `/api/agent/tasks/next` | Agent 领取本节点下一个待执行任务，响应 `{"task":{...}}`，没有任务时为 `{"task":null}`。任务响应含 `dispatch` 和 `run_at`。即时任务优先且会唤醒挂起请求；后台任务不主动唤醒，待自然轮询领取；到期的定时任务可被领取，但目前没有创建入口或调度器。带 `?wait=<秒>` 时长轮询：没有可领取任务则挂起，直到即时任务入队、非任务唤醒（如证书文件读取请求下发）或等待超时（上限 55 秒，缺省和非法值按不等待处理）；因非任务唤醒返回空结果时携带 `"wake":true`，Agent 据此立即拉取证书文件读取请求并重新领取；反向代理的读超时必须大于该等待时间（Nginx 默认 60 秒）；不带 `wait` 时保持一次性查询语义 |
| `GET` | `/api/agent/websites` | Agent 使用节点凭证获取本节点待探测连通性的网站目标，响应 `{"websites":[{"id","target_type","target"}]}` |
| `PUT` | `/api/agent/websites/reachability` | Agent 上报在自己主机上的探测结果，请求 `{"results":[{"id":"site_x","status":"ok","latency_ms":3}]}`；只能写入凭证所属节点自己的网站，未知网站 ID 被忽略，单次超过 500 条返回 `413`，请求体格式错误返回 `400` |
| `GET` | `/api/agent/ssl/certificates` | Agent 使用节点凭证获取本节点应上报的证书列表（`{"certificates":[{"id","domain"}]}`） |
| `PUT` | `/api/agent/ssl/certificates` | Agent 上报本地证书文件的实际状态（`not_after`、指纹、状态），用于校对控制中心的记录；只能写入凭证所属节点自己的证书 |
| `GET` | `/api/agent/ssl/files` | Agent 获取本节点进行中的证书文件读取请求（管理员在页面查看/下载时登记，只在内存中，超时自动作废，不产生任务记录） |
| `PUT` | `/api/agent/ssl/files` | Agent 批量回报证书文件内容（单次最多 50 条，单条上限 1 MiB），控制中心转交给等待中的请求后即丢弃 |
| `GET` | `/api/agent/monitoring` | Agent 使用节点凭证获取本节点进行中监控状态/趋势/清理/开关请求（页面访问时登记，只内存中保留，过期时自动作废，不产生任务记录），单次拉最多 5 条 |
| `PUT` | `/api/agent/monitoring` | Agent 回报本主机历史查询结果；单次响应最多 4000 样本，超出时带 `truncated:true` 标记、请求体超过上限返回 `400`，只能写凭证所属节点自己的数据；未回报时控制中心等待超时 20 秒后返回 `504` |
| `GET` | `/api/agent/firewall` | Agent 用节点凭证领取本节点的防火墙查询、规则变更或启停请求（含剩余期限、可选 `running`、`view` 查询模式与 `fresh` 实时核验标志）；领取后不重复下发 |
| `PUT` | `/api/agent/firewall` | Agent 回报本节点请求的最新规则或启停状态，或执行错误；同时携带规则变更与启停时拒绝冲突请求 |
| `GET` | `/api/nodes/:id/terminal/users` | 获取本机允许的交互账号或已连接 Agent 声明的固定用户列表 |
| `GET` | `/api/nodes/:id/terminal/sessions` | 获取节点最近 200 条终端会话元数据（不含终端内容）；节点不存在时返回 `404` |
| `GET` | `/api/nodes/:id/files` | 列出目录内容，参数 `path`（绝对路径，省略时使用节点设置的默认根目录）和 `show_hidden`；返回条目（目录在前、名称升序）、目录/文件计数、文件合计大小、被过滤的隐藏项数量和所在挂载点容量。路径非绝对路径或目标不是目录返回 `400`，路径不存在返回 `404`，路径不在白名单内或功能停用返回 `403`；Agent 通过文件通道读取，未连接 `503`、操作超时 `504` |
| `POST` | `/api/nodes/:id/files` | 新建条目，请求含 `type`（`dir`/`file`/`symlink`）、父目录 `path`、`name`、可选 `mode` 和 `owner`；仅目录且 `parents:true` 支持多级名称。软链接另支持 `target`、`relative` 和 `allow_dangling`。成功 `201`，返回 `entry` 与空引用列表；请求或名称无效 `400`、越界/只读/父目录不可写 `403`、父目录或节点不存在 `404`、同名项已存在 `409`；Agent 通道未连接 `503`、操作超时 `504` |
| `PUT` | `/api/nodes/:id/files` | 在同一父目录内重命名，请求含源 `path` 和新 `name`。成功 `200`，返回新 `entry`、仍引用旧路径的 `affected_websites` 和 `affected_certificates`；接口不会自动更新网站配置或证书记录。名称无效 `400`、越界/只读 `403`、源不存在 `404`、新名称已存在 `409`；Agent 通道未连接 `503`、操作超时 `504` |
| `PUT` | `/api/nodes/:id/files/permissions` | 修改普通文件或目录的八进制权限与属主，请求含 `path`、可选 `mode`（0000–0777 三/四位八进制）、`owner`/`group`（用户名或数字 ID，空 = 不变）和 `recursive`（仅目录）。成功 `200` 返回 `entry`，递归时另返回 `applied_dirs`（= 目标目录 + 子目录数）；应用阶段先对整棵子目录树完成校验再执行，失败即停止且已应用目录不回滚，响应含 `failed_path` 与已应用目录数。参数无效、软链接、根路径、文件勾选递归或全部留空 `400`、只读白名单或越界（含递归子树预检）`403`、路径或节点不存在 `404`；Agent 通道未连接 `503`、操作超时 `504`，已连接但尚未支持权限修改的旧版 Agent 返回 `404` |
| `POST` | `/api/nodes/:id/files/delete/preflight` | 永久删除预检，请求 `paths` 为 1–64 个绝对路径，不能包含根目录、重复或互为父子目录的路径。校验所有路径后返回条目、敏感原因及受影响的网站和证书，不删除内容；非法请求 `400`、越界/只读 `403`、节点或路径不存在 `404`；Agent 通道未连接 `503`、操作超时 `504` |
| `DELETE` | `/api/nodes/:id/files` | 永久删除 `paths` 中的条目，目录递归删除、软链接只删除自身；敏感路径要求 `confirm` 精确为 `DELETE`。成功及执行中部分失败均返回 `200`，以 `deleted`、`failed_path`、`remaining` 和 `error` 表达结果，失败即停止且已删除项目不回滚；未确认或请求非法 `400`、越界/只读 `403`、节点或路径不存在 `404`；Agent 通道未连接 `503`、操作超时 `504` |
| `GET` | `/api/nodes/:id/files/stat` | 获取本机或 Agent 单个路径的属性，参数 `path`。目录递归统计文件数、子目录数与合计大小，达到 20 万条目上限时 `truncated` 为 `true`。Agent 文件通道未连接返回 `503`，操作超时返回 `504`，已连接但尚未支持属性查询的旧版 Agent 返回 `404`。 |
| `POST` | `/api/nodes/:id/files/archives` | 开始目录打包下载，请求含 `path`、`format`（`tgz`/`zip`）和 `keep`；成功 `202` 返回 `packing` 状态的任务（`id`、`name`、已处理 `files`/`dirs`/`read_bytes`），原因为非目录或格式无效 `400`、越界或功能停用 `403`、节点或路径不存在 `404`、无法创建临时目录 `500`；Agent 通道未连接 `503`、操作超时 `504` |
| `GET` | `/api/nodes/:id/files/archives/:archiveID` | 返回打包任务状态（`packing`/`ready`/`canceling`/`canceled`/`failed`）、进度计数、就绪后的 `size` 与 `expires_at`（10 分钟）；任务不存在或已过期 `404` |
| `GET` | `/api/nodes/:id/files/archives/:archiveID/download` | 以附件下载已就绪的临时压缩包；未就绪 `409`、已取消或已清理/过期 `404`。`keep` 为 `false` 时完整发送后立即删除，为 `true` 时有效期内可重复下载；Agent 节点经 WSS 文件通道按 1 MiB 分块转发 |
| `DELETE` | `/api/nodes/:id/files/archives/:archiveID` | 打包中请求取消，返回 `202` 和 `canceling` 状态，后台任务清理临时文件；其余状态删除临时压缩包并返回 `204`，任务不存在 `404` |
| `GET` | `/api/nodes/:id/files/download` | 下载白名单内的普通文件（`Content-Disposition: attachment`），参数 `path`；附加 `check=1` 时只做可下载准备检查，确认此刻是可读普通文件后返回文件名与当前大小（JSON），不返回内容、不保证随后的下载成功；目录或非普通文件返回 `400`；Agent 节点经 WSS 文件通道按 1 MiB 分块流式转发，每次分块复核凭据、白名单与文件身份，通道未连接 `503`、分块读取超时 `504` |
| `GET` | `/api/nodes/:id/files/content` | 读取白名单内普通文本文件供编辑器打开，参数 `path`；响应含内容、元数据和纳秒精度 `modified_ns`。超过 5 MiB 时 `editable:false`，返回前 512 KiB 文本预览（UTF-8 字符边界截断）；非文本内容不返回预览；白名单只读文件可读但不可编辑；Agent 暂不支持（`501`） |
| `PUT` | `/api/nodes/:id/files/content` | 保存文件，请求含 `path`、`content`、读取时的 `modified_ns`；要求同源 `Origin` 且白名单允许写入。修改时间变化返回 `409`，拒绝覆盖；内容上限 5 MiB、必须为 UTF-8 且不含 NUL。写入原子替换并保留原权限和属主，内容不落库；Agent 暂不支持（`501`） |
| `POST` | `/api/nodes/:id/files/content` | 编辑器另存为，请求含 `path`（新文件绝对路径）、`content`，不需要 `modified_ns`。要求同源 `Origin` 和白名单可写的现有父目录；UTF-8 文本上限 5 MiB、允许 BOM、拒绝 NUL。以 0600 权限原子创建，成功 `201`，目标已存在（含符号链接）`409`，越界/只读 `403`，父目录不存在 `404`，路径或内容无效 `400`，Agent `501` |
| `GET` | `/api/nodes/:id/files/settings` | 获取节点文件设置（启用状态、默认根目录、白名单路径），本机与 Agent 节点均支持；从未保存过时返回默认值（启用、根目录 `/`、白名单仅 `/`） |
| `POST` | `/api/nodes/:id/files/uploads` | 创建本机或 Agent 上传会话，传入 `path`（已存在绝对目录）、`name`（相对文件路径）、`size`、`policy`（`keep_both`/`overwrite`/`skip`）、可选 `modified_ms`、`mode`、`owner_www`；成功 `201`，元数据无效 `400`、越界/只读 `403`、目录或节点不存在 `404`、超过 2 GiB `413`、活动会话超过 50 个 `429`；Agent 通道未连接 `503`、操作超时 `504` |
| `GET` | `/api/nodes/:id/files/uploads/:uploadID` | 返回服务端确认的 `offset` 和 `chunk_size`；要求管理员会话；会话不存在或过期 `404` |
| `PUT` | `/api/nodes/:id/files/uploads/:uploadID?offset=<字节>` | 原始二进制分块（最大 4 MiB），成功 `200` 返回新偏移；偏移冲突 `409`、分块超限 `413`、超出声明大小 `400`；每次重新检查可写白名单 |
| `POST` | `/api/nodes/:id/files/uploads/:uploadID/complete` | 验证大小并原子发布，返回最终 `path`、`status`（`completed`/`skipped`）和上传内容 `sha256`；未传完 `409`；拒绝覆盖只读文件、目录、符号链接 `403`。短期保留完成回执，重复完成请求不会再次发布文件 |
| `DELETE` | `/api/nodes/:id/files/uploads/:uploadID` | 取消上传并清理临时文件 `204`，即使白名单设置已撤销写权限仍可取消；会话不存在 `404`，所有写操作要求同源 Origin |
| `POST` | `/api/nodes/:id/files/directories` | 上传弹窗新建子目录，传入绝对 `path`；父目录必须存在且可写，目录权限 0700。成功 `201`，非法路径 `400`、越界/只读 `403`、父目录不存在 `404`、已存在 `409`；Agent 通道未连接 `503`、操作超时 `504` |
| `PUT` | `/api/nodes/:id/files/settings` | 保存节点文件设置，请求含 `enabled`、`default_root` 和 `whitelist`；要求同源 `Origin`。白名单路径必须是绝对路径、互不重复且最多 32 条，启用时白名单不能为空，默认根目录必须位于白名单内，非法时返回 `400` |
| `GET` | `/api/nodes/:id/monitoring/status` | 节点监控状态：`enabled` 采集开关、`sample_interval_seconds`, `retention`（detail hours / aggregate bucket hours / aggregate days）, `coverage`（first and last sample times and row counts）and `storage_bytes`（SQLite file size, not returned when in-memory database） |
| `PUT` | `/api/nodes/:id/monitoring` | 按节点采集开关，请求 `{"enabled":false}`. Requires same-origin `Origin`; invalid body returns `400`, node not found returns `404`. Enabling on local node immediately samples once; existing history never deleted. Agent node writes the switch and pushes it to Agent for immediate effect |
| `GET` | `/api/nodes/:id/monitoring/trends` | Historical trend samples. Parameter `range` (1h / 6h / 24h / 7d) and optional `interval` (raw or hour): ≤24 h defaults to raw, 7 d defaults to hourly aggregate; explicit interval still bounded by retention, cannot return already-folded detail rows. Returns `samples` array in ascending time, each item containing cpu usage / load average / memory used / disk used / proxy reachability counters / certificate remaining days; uncomputable values returned as null, never fabricated 0. Invalid range or interval returns `400` |
| `GET` | `/api/nodes/:id/monitoring/export` | CSV trend download, parameter `format=csv` and `range`, returned as attachment; gap values are empty cells |
| `POST` | `/api/nodes/:id/monitoring/cleanup` | Runs fold/drop now, returns `{detail_removed, buckets_folded, aggregate_removed}`, node not found returns `404` |
| `GET` | `/api/nodes/:id/terminal/ws` | 管理员会话建立浏览器终端 WebSocket；终端数据只在内存中转发 |
| `GET` | `/api/agent/files` | Agent 使用节点凭据主动建立 WSS 文件通道；顺序转发目录浏览、文件夹/文件/软链接创建、同父目录重命名、删除预检/永久删除、权限与属主修改与分块上传，文件内容只在内存中转，断线清理未完成上传 |
| `GET` | `/api/agent/terminal` | Agent 使用节点凭证主动建立终端 WebSocket；生产环境必须使用 WSS |

首次启动时生成 8 位用户名和 16 位密码（仅 ASCII 字母和数字），只向 stdout 输出一次，请立即保存。凭证存为 bcrypt 哈希。遗失时可运行 `host-hive auth reset --database data/host-hive.db` 重置；`host-hive auth change` 需交互式验证当前凭证后修改。两条命令均支持 `--database`，密码不会作为命令行参数传入。重置和修改会注销已有 Web 会话。Cookie 使用 HttpOnly、SameSite=Lax；HTTPS 终止由上层代理负责，代理需设置可信的 `X-Forwarded-Proto: https`。

指标中的内存、磁盘容量单位为字节；内存已用量按 `MemTotal - MemAvailable` 估算，磁盘指标针对根分区 `/`。系统负载包含 1、5、15 分钟平均值。处理器型号读取 `/proc/cpuinfo` 的 `model name`；主频按 `cpufreq base_frequency`、型号字符串中的标称频率、`cpufreq cpuinfo_max_freq`、`cpu MHz` 的顺序取首个可用值（单位 MHz）。型号缺失的平台显示占位文案，主频无法确定时只显示型号。累计 processor counters read from `/proc/stat` cpu 汇总 row（total = sum of all fields, idle includes idle and wait fields）; used only for historical trend's CPU usage percentage by adjacent-sample diff, values outside [0, total] or counter regression (e.g. restart) recorded as NULL. Agent nodes report this field too; older version Agent's report without it leaves the gap, not filled with 0.Agent 连续约一个心跳周期（30 秒）未上报时显示“连接异常”，连续三个周期（90 秒）未上报时显示“连接失败”；收到新心跳后恢复为“连接稳定”。终端连接默认只允许 HTTPS/WSS；仅在显式设置 `allow_insecure_agent_connections: true` 或使用 `--allow-insecure-agent-connections` 时允许开发环境 HTTP/WS，并在启动时告警。每节点及每管理员最多 10 个活动终端会话；单次最长 30 分钟、空闲 10 分钟，消息上限 64 KiB；关闭凭证、停用节点、Agent 断开或 Server 重启都会结束会话。终端不记录命令审计，仅记录所有者、节点、用户、时间、结束原因、字节计数和 PTY 尺寸。

## 数据采集

服务启动时会尝试采集本机数据，并在运行期间每 30 秒采样一次并写入 SQLite。采集失败会记录日志，不会以不完整指标覆盖数据。总览页面每 30 秒刷新，并可手动刷新；`/api/node/metrics` 请求会立即触发一次本机采集。Database keeps, besides元数据 and latest snapshot, per-node history detail rows (local node in main database, Agent node writes its own separate file on that host); CPU usage percent stored as NULL when cannot be computed. Detail rows kept 24 hours, older ones auto-folded into 1-hour aggregate buckets kept 7 days; folding and removal run at append stage, can also trigger manually via 「立即清理」. Enabled by default, can pause per-node switch, existing history not deleted when paused.Agent 注册接口推荐仅通过 HTTPS 暴露；现有 HTTP 注册、心跳和固定任务领取接口保持不变（任务领取新增可选的 `?wait=<秒>` 长轮询参数，旧 Agent 不带该参数时行为不变），HTTP 会输出未加密连接警告，注册 token 和节点凭证可能被窃听。终端使用 Agent 主动建立的独立 WebSocket,不替代 these HTTP interfaces.注册凭据有效期为 60 至 86400 秒，单次凭据只能使用一次，批量凭据可重复注册直至过期或撤销。节点凭证以 SHA-256 哈希存储并可撤销。超过 90 秒未上报的 Agent 节点标记为离线。

## 本机与 Agent 终端安全与限制

终端支持控制节点本机和 Agent 节点，通过 WebSocket 传输 PTY 输入输出。本机无需 SSH 服务或 Agent：Server 非 root 运行时仅允许当前具有交互 shell 的系统账号，root 运行时允许 root 和 UID 不小于 1000 的交互账号；不会自动提权。RPM 的 Server 默认使用动态非特权用户，若该账号没有交互 shell，则没有可选终端用户。Agent 必须以 root 运行，才会从本机账号数据库声明具有可交互 shell 的用户；PTY 按所选账号的 UID、GID 和附加组运行。本机 PTY 在所选账号主目录启动，使用独立环境，不传递控制中心环境中的敏感变量。Server 和 Agent 均校验用户 ID，浏览器不能自由指定系统用户名。SSH 密钥或免密 SSH 设置不会授予额外终端权限。每节点仅保留一条 Agent 连接，最多并行运行 10 个终端会话；每管理员最多 10 个活动会话。连接被替换时会关闭旧会话。会话最长 30 分钟，10 分钟无输入结束，20 秒应用心跳，60 秒无消息判定断开，单消息上限 64 KiB。输出超过每秒 1 MiB 时结束会话，不将内容写入日志或数据库。浏览器断开时关闭本机 PTY 并终止 shell 进程组。浏览器仅持有管理员 Cookie，不接收 Agent 地址或凭据。

生产环境应由 HTTPS 反向代理终止 TLS 并支持 WebSocket Upgrade。当前终端只信任来自回环代理的 `X-Forwarded-Proto: https`；代理必须覆盖该头、保留原始 Host，Server 上游监听端口必须保持私有。跨主机代理不能直接使用该头绕过 TLS 要求。仅在隔离开发环境显式开启 `allow_insecure_agent_connections` 才允许浏览器及 Agent 使用 WS。不要启用终端输入输出的代理抓包或请求体日志。异常重启时，下次 Server 启动会将遗留 running 元数据标记为 `server_restarted`；未正常结束前的字节计数可能不完整。

## Agent 部署

节点管理的“添加节点”弹窗默认显示最近 5 条注册凭据，可展开查看全部凭据。

Server 和 agent 使用同一个 `host-hive` 二进制，通过子命令选择运行模式。在节点管理页面点击“添加节点”，选择单次接入或批量接入、是否需要审批并生成 token；token 只展示一次，可复制 agent 命令。审批模式下注册只保存主机身份信息，接纳后才保存资源指标。单次 token 注册成功即失效；批量 token 可用于多台主机注册，但可在凭据列表随时撤销，且仅赋予注册权限，不可作为节点心跳凭证：

```bash
host-hive agent --server https://host-hive.example.com --token <一次性注册凭据> --name web-01
```

Agent 配置支持 JSON5 和普通 JSON，可填写 `server`、`token`、`name` 和可选的 `metrics_database`。命令行参数覆盖文件中的值，配置文件默认为 `/etc/host-hive/agent.json`。首次注册成功后，程序会用节点凭据替换 token，后续启动从文件读取 server 和凭据。包含注册 token 的初始配置应限制为仅服务用户可读。

Agent 在启动时自动创建本地 SQLite 数据库及缺失的父目录，默认路径为 `/var/lib/host-hive/agent-metrics.db`，可用 `metrics_database` 或 `--metrics-database` 覆盖。数据库保存监控历史、SMTP 配置和告警邮件通知日志（保留最近 30 天，过期记录在写入新记录时清理）。如果路径不可用，Agent 仍会运行心跳和任务，邮件操作会返回本地数据库不可用的错误。

安装 `host-hive-agent` RPM 后, edit `/etc/host-hive/agent.json` setting `server`, `token`, optional `name`, and optional `metrics_database`, then execute `systemctl enable --now host-hive-agent`.首次注册成功会将 token 替换为节点凭据；文件保持 `0600`。服务以 root 运行以支持已审批的 Nginx 包安装任务，切勿将该 Agent 暴露给不可信 Server。

Agent 首次注册后会把节点凭证保存到 `/etc/host-hive/agent.json`（目录权限 `0700`、文件权限 `0600`），后续启动省略 `--token` 即可；可用 `--config` 指定其他凭证文件位置。Agent 并行运行心跳和任务循环，并维护独立的文件通道：心跳、网站连通性探测和证书文件状态上报每 30 秒一轮，任务领取用长轮询（服务端最多挂起 25 秒后返回空结果，任务入队或证书文件读取请求下发时立即被唤醒，后者以 `wake` 标记返回并触发文件请求拉取），因此任务延迟只取决于执行耗时；网络或采集失败时按指数退避重试，最长 30 秒，收到 SIGINT/SIGTERM 后停止循环并关闭文件通道。`--server` 支持 HTTP 和 HTTPS；使用远程 HTTP 时会输出安全警告，生产环境应使用 HTTPS。可在 systemd 中配置 `ExecStart=/usr/bin/host-hive agent --server https://host-hive.example.com --name web-01` 并设置 `Restart=on-failure`；首次启动时应安全地向服务进程提供 `--token`，避免将其长期写入 world-readable 配置或脚本。

## 开发与测试

后端按功能组织：`cmd/command` 只负责 CLI 配置与启动，Agent 运行循环和执行器位于 `internal/agent`；`internal/server` 负责服务生命周期与模块组装，认证、Agent 接入、节点、Nginx、网站、SSL、文件、终端和任务查询分别位于其功能子包。各 HTTP 模块声明所需的 `Store` 接口并持有自己的连接、会话或任务状态，通过组装层回调连接跨模块操作。

本机能力分为 `internal/system/{host,nginx,website,acme,files}`，系统信息解析和命令错误处理等公共基础能力位于 `internal/platform`。持久化仍由同一个 `storage.Store` 管理 SQLite 连接与事务，代码按 Agent、任务、网站、SSL 等职责拆分文件。完整目录与改动入口见 [项目结构](docs/project-structure.md)。

HTTP 功能测试放在对应的 `internal/server/<功能>` 子包，使用该功能的路由和临时数据库运行。网站、SSL 和 Agent 的跨模块 HTTP 流程测试也随功能放置，通过 `internal/server/internal/testkit` 共享真实处理器、会话与数据库夹具；根目录保留服务组装、静态资源和 Swagger 测试。

运行全部 Go 测试：

```bash
go test ./...
```

前端源码位于 `frontend/`，使用 Svelte + Vite + TypeScript。常用命令：

```bash
make frontend        # 安装依赖、构建并复制产物到 internal/server/web
make frontend-check  # 安装依赖并运行 svelte-check
(cd frontend && node --test tests/FileEditorModal.test.mjs)  # 编辑器生产工具函数回归测试
cd frontend && npm run dev    # Vite 开发服务器，仅用于本地开发预览
```

修改任何 API 路由、请求或响应结构后，需要同步更新处理器上的 swag 注解并重新生成文档：

```bash
make swagger   # 运行 swag，生成 docs/docs.go 与 docs/swagger.json
```

`docs/` 下的生成结果随仓库提交，`internal/server/apidoc_test.go` 会在测试中比对注册路由与文档覆盖情况，防止接口与文档漂移。新增非 API 的纯页面路由时，需在 `internal/server/apidoc_test.go` 的 `uiOnlyRoutes` 中登记。

Vite 开发服务器只用于开发，不用于生产部署；生产环境仍只需要一个 Go 二进制。容器化构建（`Dockerfile.build`）会先在 Node.js 阶段构建 Svelte 前端，再编译 Go；Node.js 和前端源码不进入最终产物。

构建包可使用 Docker，也可用 `CONTAINER_ENGINE=nerdctl`；这些工具仅为开发打包依赖，不进入应用运行依赖。

## 许可证

本项目使用 [AGPL License](LICENSE)。
