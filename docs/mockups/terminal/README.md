# 终端：设计与实现

对应节点终端页 `/nodes/:id/terminal`，通过安全 WebSocket 在本机或 Agent 节点上执行交互式命令。

## 设计稿

| 设计稿 | 内容与入口 | 实现状态 |
| --- | --- | --- |
| [`node-terminal.svg`](node-terminal.svg) | 终端页：Agent 终端会话（已连接状态、运行用户、已连接时长），多会话标签（最多 10 个，新建/关闭/切换），全屏与断开连接，PTY 输出区（聚焦提示），会话安全说明。 | 已实现。图中以 Agent 节点为例；本机节点同样支持（直接启动交互式 PTY，无需 SSH 或 Agent）。 |

## 设计方案

- 终端是**节点控制台内的 Web PTY**，不是独立产品：浏览器经 WebSocket 连接控制中心，再由控制中心转发到节点上的 PTY。
- 多会话：每节点最多 10 个并行会话，支持新建/关闭/切换标签，单会话最长 30 分钟、空闲 10 分钟。
- 运行用户由服务端校验，浏览器不能自由指定系统用户名：本机为非 root 时是发起连接的当前交互账号、root 时为 root 及 UID ≥ 1000 的交互账号；Agent 初始只声明 root。
- 会话安全是明确的设计约束：会话记录（所有者、节点、用户、时间、结束原因、字节计数、PTY 尺寸）可搜索、筛选和分页，但**终端输入输出内容不持久化**；断开凭证、停用节点、Agent 断开或 Server 重启都会结束会话。
- 生产环境必须 HTTPS/WSS。

## 实现方案

### 前端

- 页面：`frontend/src/pages/Terminal.svelte`（依赖 `@xterm`，构建为独立懒加载分包，进入终端页或悬停/聚焦终端入口时才下载）。
- 组件：`lib/components/layout/NodeShell.svelte`。API 封装：`lib/api/nodes.ts`、`tasks.ts`、`client.ts`。

### 后端

- `internal/server/terminal`：
  - `terminal.go`：连接与会话模型、节点注册表、限额常量、节点守卫与会话清理。
  - `terminal_browser.go`：浏览器终端 WebSocket——认证与配额校验、输入/resize 转发、关闭。
  - `terminal_agent.go`：Agent 终端 WebSocket——握手与旧连接替换、心跳凭据复核、输出回传。
  - `terminal_local.go`：本机 PTY 启动与读写。
- 复用 `auth.Handler` 的会话校验做浏览器侧认证；跨功能连接（停用/删除节点时关闭终端）通过组装层回调完成。

### 存储

- `internal/storage/terminal.go`：终端会话元数据（所有者、节点、用户、时间、结束原因、字节计数、PTY 尺寸），**不存输入输出**。

### Agent 侧

- `internal/agent/terminal.go`：WSS 终端连接与 PTY 会话；Agent 主动连接 `GET /api/agent/terminal`，接收控制中心转发的输入并在本地 PTY 执行、回传输出。

### 关键 API 与 WebSocket

- `GET /api/nodes/:id/terminal/users`（可用运行用户）、`GET /api/nodes/:id/terminal/sessions`（会话记录，搜索/筛选/分页）。
- 浏览器 WebSocket：`/api/nodes/:id/terminal/ws`；Agent WebSocket：`/api/agent/terminal`。
- WebSocket 消息类型（浏览器侧）：`users`、`opened`、`output`、`input`、`exit`、`error`、`close`、`pong`；客户端输入帧为 `{"type":"input","data":...}`。

图中命令与输出仅为示例。