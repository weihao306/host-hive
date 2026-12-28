# SSL：设计与实现

对应节点 SSL 页 `/nodes/:id/ssl` 与证书详情页 `/nodes/:id/ssl/:certID`，基于 acme.sh 签发和管理免费 SSL 证书。

## 设计稿

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-ssl.svg`](node-ssl.svg) | SSL 证书列表页：acme.sh 环境栏（版本、默认 CA、账户邮箱、证书目录、自动续期 cron，及升级/续期检查/ACME 设置入口），统计（全部/有效/30 天内到期/签发中/失败），搜索与状态筛选，证书列表。证书状态与到期时间由节点每 30 秒上报。 | 已实现。 |
| [`node-ssl-acme-missing.svg`](node-ssl-acme-missing.svg) | acme.sh 未安装状态：说明依赖（curl、openssl、crontab，root 或免密 sudo），在线安装（get.acme.sh），Agent 节点经 `acme.install` 任务安装、进度在任务日志查看；「手动上传 tar.gz 离线安装」标注即将支持。 | 在线安装已实现；离线安装未实现，保持「即将支持」。 |
| [`node-ssl-issue.svg`](node-ssl-issue.svg) | 「申请证书」弹窗：主域名与附加域名（最多 100 个）、验证方式（HTTP / DNS）、HTTP 校验方式（自动写入站点配置 / Webroot 目录 / standalone）、签发预检、证书机构与密钥类型、签发后自动部署到网站。 | 已实现。密钥类型与实现一致：EC 选项为 ec-384（acme.sh 3.1.x 默认，即 ECDSA P-384）；列表行显示通用「ECDSA」，详情页的密钥类型与公钥算法按证书文件实际解析（早期签发的证书可能为 P-256）。 |
| [`node-ssl-issue-dns.svg`](node-ssl-issue-dns.svg) | DNS 验证子表单：DNS 服务商（节点 acme.sh 的 dnsapi 插件）、API 凭据（加密保存，为到期自动续期写入节点 `~/.acme.sh/account.conf`）、TXT 记录自动添加/手动添加。 | 已实现。手动 TXT 为两阶段：第一阶段返回 TXT 挑战记录，管理员添加后经 continue 接口恢复签发。 |
| [`node-ssl-detail.svg`](node-ssl-detail.svg) | 证书详情页：域名/SAN、证书机构、序列号、公钥算法、生效/到期时间、SHA-256 指纹、验证方式、自动续期、部署网站；立即续期、重新签发、吊销、删除、部署管理、取消运行中任务，以及证书文件查看/下载。 | 已实现。证书文件按需从节点读取，内容不落库、不写任务日志。 |
| [`node-ssl-settings.svg`](node-ssl-settings.svg) | 「ACME 设置」弹窗：账户邮箱、默认 CA 与密钥类型、EAB Key ID/HMAC（ZeroSSL）、默认验证方式与 HTTP 校验方式、DNS 服务商与凭据、自动续期开关与续期阈值（天）。 | 已实现。续期执行由节点 acme.sh 自身的 cron 完成，阈值同步为 acme.sh 的 `--days` 参数；关闭自动续期需删除节点上的 cron 条目。 |

## 设计方案

- SSL 功能以节点上的 **acme.sh** 为执行引擎，向 Let's Encrypt / ZeroSSL 等免费 CA 申请证书；控制中心负责编排、存储与展示，不直接实现 ACME 协议。
- 验证方式分 **HTTP**（`/.well-known/acme-challenge/`，需 80 端口公网可达；可选自动写入站点配置 / Webroot 目录 / standalone）与 **DNS**（自动或手动写 TXT，支持泛域名，需 DNS API 凭据）。
- **部署不生成独立配置文件**：把证书信息写入所选网站的 `ssl` 字段并重新渲染该站点同一份 `host-hive-<域名>.conf`（追加 `listen 443 ssl` 与证书指令）；取消部署恢复 HTTP-only。
- 证书状态（issuing/active/failed/revoked）与剩余有效期由 `not_after` 派生；30 天内即将到期、过期后已过期。
- 自动续期依赖 acme.sh 自身的 cron（安装时生成，每天 00:32 执行 `acme.sh --cron`），控制中心不另做调度；续期阈值同步为 `--days` 参数。
- DNS 凭据值用 AES-256-GCM 加密存储，仅在任务执行时解密注入环境变量；任务载荷只携带凭据 ID，不回传明文。

## 实现方案

### 前端

- 页面：`frontend/src/pages/SSLCertificates.svelte`（列表 + 申请/ACME 设置弹窗）、`SSLCertDetail.svelte`（详情与生命周期操作）。
- 组件：`lib/components/ssl/`——`AcmeStatusBar`（acme.sh 环境栏）、`CertificateFilters`（筛选）、`CertificateRow`（行）；`lib/components/ui/PhraseConfirmation.svelte`（敏感操作短语确认）。
- API 封装：`lib/api/ssl.ts`、`nodes.ts`、`tasks.ts`、`websites.ts`。类型：`lib/types/ssl.ts`。

### 后端

- `internal/server/ssl`：证书列表/详情/统计（`ssl.go`）、签发参数构建（`issue.go`）、续期/重签/吊销/删除/取消（`actions.go`）、签发预检（`preflight.go`）、部署与取消部署（`deploy.go`）、acme.sh 管理与 ACME 账户设置（`settings.go`）、DNS 提供商与凭据（`credentials.go`）、Agent 证书状态读取（`agent.go`）、本机 SSL 任务执行与取消注册表、秘密注入（`ssl_local.go`）、证书文件查看/下载与 Agent 读取请求（`ssl_file.go`）、证书文件请求登记簿接线（`pending_store.go`）。
- `internal/system/acme`：acme.sh 管理器与常量（`acme.go`）、环境检测（`detect.go`）、安装/升级/账户设置（`install.go`）、证书操作（`certificates.go`）、证书文件解析（`files.go`）、命令执行与输出处理（`command.go`）。

### 存储

- `internal/storage/ssl.go`：证书记录与文件状态。
- `internal/storage/ssl_credentials.go`：DNS 凭据与 AES-256-GCM 加解密（密钥在 `<数据库>.secret`，`0600`）。
- `internal/storage/ssl_settings.go`：节点 ACME 设置。
- `internal/storage/ssl_tasks.go`：本机任务状态与 SSL 任务完成后的回写。
- `internal/storage/ssl_deployments.go`：证书部署与网站 SSL 状态。

### Agent 侧与任务

- `internal/agent/ssl.go`：`acme.*`/`ssl.*` 执行、证书状态与文件请求回报。
- 固定任务类型：`acme.install`/`acme.upgrade`/`acme.renew_check`/`acme.settings`/`ssl.issue`/`ssl.renew`/`ssl.revoke`/`ssl.delete`/`ssl.deploy`，Method 为 `<操作>:<域名>`（`acme.*` 用 acme.sh 占位域名）。本机节点由控制中心后台 goroutine 异步执行（`CreateLocalAgentTask` + 取消注册表）；Agent 节点排队任务。
- 证书文件读取走内存 pull channel（`internal/server/pending`）：下发请求即唤醒该节点挂起的任务长轮询，领取返回后 `GET/PUT /api/agent/ssl/files` 拉取与回报，默认等待 20 秒，超时 504；内容与私钥不落库、不写任务日志。

### 关键 API

`GET /api/nodes/:id/ssl`、`POST /api/nodes/:id/ssl/certificates`、`GET /api/nodes/:id/ssl/certificates/:certID`、`.../renew|reissue|revoke|cancel|deploy|undeploy|continue`、`GET .../file`、`POST /api/nodes/:id/ssl/preflight`、`GET|PUT /api/nodes/:id/ssl/settings`、`GET|POST /api/nodes/:id/ssl/credentials`、`POST /api/nodes/:id/ssl/acme/{install,upgrade,renew-check}`、`GET /api/ssl/dns-providers`。完整清单见根 `README.md` 的「HTTP API」。

签发、续期、吊销、部署等操作的状态与输出可在任务日志页查看。图中的域名、序列号、指纹和有效期均为示例。