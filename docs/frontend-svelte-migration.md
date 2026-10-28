# Svelte 前端迁移方案

本文档规划将 Host Hive 当前的 HTML + 原生 JavaScript 前端迁移到 Svelte，同时保留现有的 Go 嵌入和单二进制部署方式。

## 1. 目标与约束

- 使用 Svelte 组件重构当前页面和交互逻辑。
- 保留现有页面 URL、HTTP API、登录会话和权限行为。
- 保留 Go 使用 `embed.FS` 嵌入前端资源的方式。
- 生产环境继续只需要一个 Go 二进制，不需要 Node.js、npm 或独立静态文件服务器。
- 保留现有 Docker 构建、RPM 打包和 `go run ./cmd server` 运行方式。
- 不借迁移之机实现远程命令、历史监控或其他尚未完成的后端功能。

当前前端位于 `internal/server/web`，包括总览、节点、节点详情、网站、任务日志、登录和设置页面，以及页面级 JavaScript、CSS、主题和账户菜单脚本。Go 在 `internal/server/handler.go` 中通过以下方式嵌入资源：

```go
//go:embed web
var webFiles embed.FS
```

迁移后仍由 Go 负责页面入口、认证和静态资源服务，Svelte 只负责浏览器端渲染和交互。

## 2. 推荐技术方案

采用 **Svelte + Vite + TypeScript**，不使用 SvelteKit。Svelte 使用 Vite 构建为普通 HTML、JavaScript 和 CSS 文件，再由 Go 通过 `embed.FS` 嵌入。项目已有 Go 页面路由和 API 认证，不需要 SvelteKit 的服务端渲染、Server Load 或 adapter。

建议固定 Node.js、npm、Svelte、Vite 及插件版本，并提交 `package-lock.json`。

### 2.1 推荐目录结构

```text
frontend/
├── package.json
├── package-lock.json
├── vite.config.ts
├── svelte.config.js
├── tsconfig.json
└── src/
    ├── main.ts
    ├── App.svelte
    ├── app.css
    ├── lib/
    │   ├── api/{client,auth,nodes,websites,tasks,agents}.ts
    │   ├── components/{layout,dashboard,nodes,common}/
    │   ├── stores/{auth,theme,app}.ts
    │   ├── types/{auth,node,metrics,website,task,agent}.ts
    │   └── utils/
    └── pages/
        ├── Login.svelte
        ├── Overview.svelte
        ├── Nodes.svelte
        ├── NodeDetail.svelte
        ├── Websites.svelte
        ├── TaskLogs.svelte
        └── Settings.svelte
```

Vite 构建产物最终进入：

```text
internal/server/web/
├── index.html
└── assets/
    ├── index-<hash>.js
    ├── index-<hash>.css
    └── ...
```

不要提交 `node_modules`，也不要将 Node.js 运行时打包到 RPM 或最终容器镜像中。

## 3. 页面与路由设计

### 3.1 页面映射

| URL | Svelte 页面 |
| --- | --- |
| `/login` | `Login.svelte` |
| `/` | `Overview.svelte` |
| `/nodes` | `Nodes.svelte` |
| `/nodes/:id` | `NodeDetail.svelte` |
| `/nodes/:id/websites` | `Websites.svelte` |
| `/nodes/:id/tasks` | `TaskLogs.svelte` |
| `/settings` | `Settings.svelte` |

### 3.2 路由策略

第一阶段不引入复杂路由库。Go 继续为每个已有页面路径注册路由，但统一返回构建后的 `index.html`。Svelte 根据 `window.location.pathname` 和路径参数选择页面。

这样可以保证直接刷新页面仍然正常，Go 继续在页面入口执行认证，未登录用户仍由 Go 重定向到 `/login`，也不需要独立的 SPA history fallback 服务器。页面内部可以继续使用普通链接：

```svelte
<a href="/nodes">节点管理</a>
```

如果后续需要无刷新导航，再引入轻量路由库。页面和 API 权限始终由 Go 服务端控制；隐藏前端页面不构成安全措施。

## 4. Go 嵌入与静态资源集成

### 4.1 资源布局

迁移后的嵌入目录只包含构建产物，继续使用：

```go
//go:embed web
var webFiles embed.FS
```

Go 读取 `web/index.html`，并从 `web/assets` 创建子文件系统，映射到 `/assets/*path`。资源文件名由 Vite 生成 hash，因此 Go 不应硬编码具体 JavaScript 或 CSS 文件名。

### 4.2 `registerStaticRoutes` 调整

1. 创建 `fs.Sub(webFiles, "web/assets")`。
2. 读取 `web/index.html`。
3. 注册 `/assets/*path` 静态资源路由。
4. 为现有页面 URL 注册统一返回 `index.html` 的处理器。
5. 保留页面认证中间件。
6. 保留 `/favicon.ico` 的现有行为。

迁移后应继续满足：

- `/login` 未登录可访问。
- 受保护页面仍由 `requirePageAuth` 保护。
- 业务 API 仍由 `requireAPIAuth` 保护并在未登录时返回 `401`。
- Cookie、HttpOnly、SameSite 和注销行为不变。
- 静态资源认证策略不能因改为 Vite 资源而意外放开业务资源。

如果 `/static/*` 改为 `/assets/*`，必须同步修改测试和文档。迁移期间可以暂时兼容旧路径，但最终只保留一种正式资源路径。

## 5. 前端模块设计

### 5.1 API Client

使用统一 API Client 封装 `fetch`，按领域拆分为 `client.ts`、`auth.ts`、`nodes.ts`、`websites.ts`、`tasks.ts` 和 `agents.ts`。

统一处理 JSON 请求头、Cookie、非 2xx 响应、服务端错误消息、网络错误、`401` 跳转 `/login`，必要时支持 `AbortController`。

### 5.2 类型与公共组件

根据现有 Go API 和 `pkg/types` 定义 TypeScript 类型，字段名称必须与 JSON 保持一致，重点覆盖节点、指标、Nginx 任务、网站代理、任务日志和 API 错误。

建议抽取：

```text
src/lib/components/layout/
├── AppShell.svelte
├── Sidebar.svelte
├── Topbar.svelte
├── Breadcrumb.svelte
├── AccountMenu.svelte
├── ThemeControl.svelte
└── PageHeading.svelte
```

### 5.3 主题

保留现有主题协议：`localStorage` key 为 `host-hive-theme`，值为 `system`、`light`、`dark`，继续支持 `prefers-color-scheme`，登录页也能加载主题样式。组件销毁时清理媒体查询监听器。必要时在 `index.html` 中内联初始化主题，减少首次渲染闪烁。

## 6. 分阶段迁移步骤

### 阶段 0：建立构建基础

创建 `frontend/` 项目，固定 Node/npm 版本，提交 lockfile，配置 `npm run check` 和 `npm run build`，将产物复制到 `internal/server/web`，确认 Go 可以嵌入构建结果。此阶段不改变页面功能。

```bash
npm ci
npm run check
npm run build
go test ./...
go build ./cmd
```

### 阶段 1：公共布局、主题和账户菜单

迁移侧边栏、顶部栏、面包屑、主题切换、管理员菜单、注销、全局 CSS 变量、卡片、按钮、错误提示和响应式布局。验证登录页、主题持久化、注销和页面 URL。

### 阶段 2：登录和设置

实现 `Login.svelte`、`Settings.svelte`、认证 API 模块和账户菜单，保留：

```text
POST /api/auth/login
POST /api/auth/logout
GET  /api/auth
PUT  /api/auth/credentials
POST /api/auth/credentials
```

保持登录失败、会话失效、凭证修改和注销的错误处理，不在前端保存密码。

### 阶段 3：总览

实现 `Overview.svelte` 以及主机摘要、指标卡片、节点信息和服务状态组件，保留：

```text
GET /healthz
GET /api/node/metrics
```

保持首次加载、30 秒自动刷新、手动刷新、并发请求保护、指标展示、错误提示和定时器清理。安全处理缺失字段、空数组、零总量和无效数值，不使用拼接 HTML 渲染 API 数据。

### 阶段 4：节点管理和节点详情

实现节点搜索筛选、状态标签、操作确认、Nginx 状态及安装/启动操作，保留：

```text
GET    /api/nodes
GET    /api/nodes/:id
PUT    /api/nodes/:id/status
DELETE /api/nodes/:id
POST   /api/nodes/:id/nginx/install
GET    /api/nodes/:id/nginx/install
POST   /api/nodes/:id/nginx/start
```

明确处理本机节点不可操作、远程节点停用和删除、异步安装任务及权限错误。未实现功能继续显示为不可用。

### 阶段 5：网站和任务日志

最后迁移网站表单、Rewrite 编辑器、Nginx 状态操作、任务状态轮询和增量日志：

```text
GET    /api/nodes/:id/websites
POST   /api/nodes/:id/websites
PUT    /api/nodes/:id/websites/:websiteID
DELETE /api/nodes/:id/websites/:websiteID

GET  /api/nodes/:id/tasks
GET  /api/nodes/:id/tasks/:taskID
POST /api/nodes/:id/tasks/:taskID/fail-stale
```

使用 `offset` 增量读取日志，页面离开时停止轮询，避免重复追加，并正确区分运行中、成功、失败、过期和手动结束。轮询失败不能直接将任务标记为失败。

## 7. 构建集成

### 7.1 前端脚本

建议至少提供：

```json
{
  "scripts": {
    "dev": "vite",
    "build": "vite build",
    "check": "svelte-check --tsconfig ./tsconfig.json",
    "check:format": "prettier --check ."
  }
}
```

### 7.2 Makefile

可以增加以下目标：

```makefile
.PHONY: frontend frontend-check

frontend:
	cd frontend && npm ci
	cd frontend && npm run build

frontend-check:
	cd frontend && npm ci
	cd frontend && npm run check
```

普通 Go 单元测试不应隐式执行 npm，以免测试依赖网络和 Node 环境。

### 7.3 Dockerfile.build

增加独立的前端构建阶段：

```dockerfile
FROM node:<固定版本>-alpine AS frontend-builder
WORKDIR /src/frontend
COPY frontend/package*.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run check && npm run build

FROM golang:1.25-alpine AS builder
WORKDIR /src
COPY . .
COPY --from=frontend-builder /src/frontend/dist ./internal/server/web
```

最终构建阶段仍只输出 Go 二进制和 RPM。Node.js、npm、`node_modules` 和前端源码不应进入最终运行时或 RPM 依赖。

## 8. 测试与验收

### 8.1 Go 与前端检查

更新 `internal/server/handler_test.go`，覆盖所有页面路径、页面认证、静态资源认证、`/assets/*`、`404`、`/favicon.ico` 和 API 认证行为。

```bash
cd frontend
npm ci
npm run check
npm run build
cd ..
go test ./...
git diff --check
go build ./cmd
docker build -f Dockerfile.build .
```

### 8.2 浏览器验证

使用 Playwright 或项目可用的浏览器测试工具验证：登录、总览加载和刷新、主题持久化、节点搜索筛选、节点详情、网站页面、任务日志增量更新、注销、受保护 URL 重定向以及浏览器控制台错误。不得绕过服务端权限，也不得修改生产数据库或系统 Nginx 配置。

## 9. 迁移策略与提交拆分

建议整体切换，而不是长期维护新旧两套页面：

1. 在 `frontend/` 建立新项目。
2. 逐阶段完成页面迁移。
3. Go 在切换点统一返回 Svelte Shell。
4. 完成 Go、前端和浏览器验证。
5. 删除旧 HTML、JavaScript 和 CSS。

建议提交拆分：

```text
build: add svelte vite frontend scaffold
feat: serve bundled svelte application from go
feat: migrate shared layout and authentication pages
feat: migrate overview dashboard to svelte
feat: migrate node management pages to svelte
feat: migrate website and task pages to svelte
test: cover bundled frontend routes and assets
docs: update frontend development workflow
```

## 10. 风险与控制措施

- **Vite 资源路径错误：** 确认 `index.html` 使用 `/assets/index-xxx.js` 等生产路径，并通过 Go 集成测试读取嵌入资源。
- **SPA 刷新失败：** Go 必须继续注册所有现有页面路径，不能只注册 `/`。
- **误把前端认证当作安全控制：** 页面和 API 权限仍由 Go 服务端认证授权。
- **轮询和监听泄漏：** 总览、任务日志和主题媒体查询必须在组件销毁时清理。
- **构建产物未同步：** 前端开发预览和 Go 集成验证分开执行。

```bash
# 前端开发预览
cd frontend
npm run dev

# Go 集成验证
npm run build
go run ./cmd server
```

Node.js 仅用于构建，不能成为 Go 服务、RPM 或生产容器的运行时依赖。

## 11. README 更新要求

迁移完成后必须同步更新 `README.md`：

- 增加 Node.js 和 npm 的开发环境要求。
- 增加前端安装、检查和构建命令。
- 说明生产运行仍只需要 Go 二进制。
- 保留页面资源嵌入 Go 程序、无需单独部署前端静态文件的说明。
- 说明 Docker 构建会先构建 Svelte，再编译 Go。
- 更新静态资源路径。
- 明确 Vite 开发服务器只用于开发，不用于生产部署。
