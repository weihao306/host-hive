package server

import (
	// docs 是 swag 生成的 OpenAPI 规范包，init 时把规范注册给 gin-swagger 读取。
	_ "host-hive/docs"

	"github.com/gin-gonic/gin"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
)

// Host Hive 控制中心 HTTP API。
//
// 文档由 swag 从各处理器的注解生成，运行 make swagger 重新生成 docs/ 下的规范。
//
// @title Host Hive API
// @version 1.0
// @description Host Hive 控制中心的 HTTP API。接口分两类认证方式：
// @description - 管理接口（/api/auth、/api/nodes、/api/agents 等）使用登录后的会话 Cookie host_hive_session。
// @description   文档页与控制台同源，浏览器发起请求时会自动携带该 Cookie，因此可以直接使用 Try it out。
// @description - Agent 接口（/api/agent/*）使用 Authorization: Bearer <节点凭据>。凭据只在注册响应中明文返回一次，
// @description   需要点击右上角 Authorize 手工填入 AgentBearer。
// @description 除 /healthz 和 Agent 注册接口外，所有接口都要求已认证；未认证时页面请求跳转 /login，
// @description API 与文档资源返回 401。写操作还要求请求携带与 Host 一致的 Origin 头，浏览器会自动附带。
// @description 警告：Try it out 会真实执行请求。Nginx 安装与卸载、服务启停、删除节点、删除网站都会立即作用于
// @description 目标主机，删除类操作不可撤销；浏览生产环境的文档时不要执行写操作。
// @license.name AGPL-3.0
// @license.url https://www.gnu.org/licenses/agpl-3.0.txt
// @BasePath /
// @tag.name 系统
// @tag.description 健康检查
// @tag.name 认证
// @tag.description 管理员登录、会话与凭证管理
// @tag.name 节点
// @tag.description 本机与 Agent 节点的信息、指标和状态
// @tag.name Nginx
// @tag.description Nginx 安装与服务操作；本机节点同步执行且仅接受回环连接，Agent 节点排队固定任务
// @tag.name 网站
// @tag.description 反向代理站点的增删改查与站点配置文件编辑
// @tag.name 任务
// @tag.description Agent 固定任务的执行记录与日志
// @tag.name 终端
// @tag.description Web 终端的会话记录、可选用户和 WebSocket 连接
// @tag.name Agent 接入
// @tag.description 管理员会话使用的注册凭据、待审批节点和节点凭证管理
// @tag.name Agent 上报
// @tag.description Agent 使用节点凭据调用的注册、心跳、任务领取与结果上报接口
// @securityDefinitions.apikey AgentBearer
// @description Agent 节点凭据，请求头形如 Authorization: Bearer <credential>。凭据只在注册响应中明文返回一次。
// @in header
// @name Authorization

// registerSwaggerRoutes 在 /swagger 下挂载 API 文档页面。
// 文档完整枚举了控制台接口，因此与页面一样要求管理员会话；未认证时的响应方式见 requireDocsAuth。
func registerSwaggerRoutes(r *gin.Engine, s *Server) {
	r.GET("/swagger/*any", s.auth.RequireDocs(), ginSwagger.WrapHandler(swaggerFiles.Handler))
}
