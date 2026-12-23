// Package firewall owns the console node-level firewall API: read and change
// firewalld rules (open ports, source IP allow/drop/reject, port forwards) on
// the target node. 防火墙规则只保存在目标节点的 firewalld 里，控制中心主数据库
// 不保存任何副本：本机节点由控制中心直接调用 firewall-cmd，Agent 节点通过
// GET/PUT /api/agent/firewall 的 pull channel 在目标节点执行（与监控历史、
// 告警邮件的节点本地执行约定一致）。旧版 Agent 的心跳能力里没有 firewall
// 标识：状态查询如实返回 state=unavailable，规则变更返回 501「版本过旧」，
// 而不是把请求下发到无法执行的节点。
package firewall

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/pending"
	"host-hive/internal/server/respond"
	"host-hive/internal/server/schema"
	systemfirewall "host-hive/internal/system/firewall"
	"host-hive/pkg/types"
)

// apiError 与 apiStatus 是 swagger 文档中错误与状态响应的共享模型别名。
type apiError = schema.ApiError   // @name server.apiError
type apiStatus = schema.ApiStatus // @name server.apiStatus

// Store 是本功能使用的窄存储接口：防火墙不落控制中心数据库，只需要查节点与
// 解析 Agent 凭据。
type Store interface {
	GetNode(ctx context.Context, id string) (types.Node, error)
	AgentNode(ctx context.Context, token string) (string, error)
}

// localFirewallBudget 是本机节点一次防火墙操作的总时间预算：单条 firewall-cmd
// 命令另有 10 秒上限，一次读改写通常由 6-8 条命令组成；超过总预算视为节点
// 异常并终止，避免请求无限挂起。预算与节点异常一起通过 context 传给执行层，
// 排队或执行中途过期时不再开始新的写入。
const localFirewallBudget = 15 * time.Second

// FirewallAPI 是处理器使用的 firewalld 接口：本机节点路径直接执行，测试用
// stub 替换；真实实现是 internal/system/firewall.Client。ctx 携带请求剩余
// 时间预算，执行层据此避免过期后开始新的写入。
type FirewallAPI interface {
	Status(ctx context.Context, zone string) (types.FirewallStatus, error)
	Apply(ctx context.Context, change types.FirewallChange) (types.FirewallStatus, error)
}

// apiFailure 是一条可直接写给客户端的错误（状态码与文案），由 pull channel
// 的失败路径产生。
type apiFailure struct {
	status int
	text   string
}

func (f *apiFailure) write(c *gin.Context) {
	respond.Error(c, f.status, f.text)
}

// Handler 提供防火墙的控制台 API 与 Agent pull channel。fw 只存在于进程内存：
// 等待 Agent 回报的请求与监控、告警邮件通道同形，超时作废。
type Handler struct {
	store    Store
	logger   *slog.Logger
	wakeNode func(nodeID string)
	api      FirewallAPI

	mu sync.Mutex
	fw *pending.Store[types.AgentFirewallRequest, types.AgentFirewallResult]
	// Wait 限制一次 pull channel 往返；firewall-cmd 单条命令有独立超时，
	// 20 秒足够覆盖多次命令的读改写。
	Wait time.Duration
}

// New 把功能接到共享存储与 Agent 唤醒回调（agents.WakeNode，与监控、告警邮件
// 使用同一个回调）。
func New(store Store, logger *slog.Logger, wake func(nodeID string)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{
		store:    store,
		logger:   logger,
		wakeNode: wake,
		api:      systemfirewall.NewClient(),
	}
}

// Register mounts routes on a console group protected by session authentication.
func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/firewall", s.GetStatus)
	r.PUT("/nodes/:id/firewall", s.Update)
}

// GetStatus 返回节点防火墙状态。
//
// @Summary 节点防火墙状态
// @Description 返回节点 firewalld 状态（running/stopped/unavailable）、区域列表与指定区域的规则；zone 省略时使用默认区域。每条规则标注是否位于运行时与持久配置。firewalld 未运行时区域与规则查询依赖运行中的 daemon，直接返回 stopped 与空区域、空规则，不报错也不伪装成查无规则；运行中的读取失败会如实报错。本机节点由控制中心直接读取；Agent 节点经专用 pull channel 在目标节点读取，旧版 Agent（心跳能力不含 firewall）返回 state=unavailable。需要管理员会话。
// @Tags 防火墙
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param zone query string false "区域名称，省略时使用默认区域"
// @Success 200 {object} types.FirewallStatus "防火墙状态与规则"
// @Failure 400 {object} apiError "区域名称无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在或区域不存在"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 504 {object} apiError "节点未响应或读取超时"
// @Router /api/nodes/{id}/firewall [get]
func (s *Handler) GetStatus(c *gin.Context) {
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	zone := strings.TrimSpace(c.Query("zone"))
	if zone != "" && !systemfirewall.ValidZone(zone) {
		respond.Error(c, http.StatusBadRequest, "区域名称无效")
		return
	}
	if node.ConnectionType != types.NodeConnectionAgent {
		ctx, cancel := context.WithTimeout(c.Request.Context(), localFirewallBudget)
		defer cancel()
		status, err := s.api.Status(ctx, zone)
		if err != nil {
			s.writeFirewallError(c, err)
			return
		}
		c.JSON(http.StatusOK, status)
		return
	}
	if !s.agentSupportsFirewall(node) {
		// 旧版 Agent 无法执行防火墙查询：如实返回不可用，不伪造状态。
		c.JSON(http.StatusOK, types.FirewallStatus{State: types.FirewallStateUnavailable, Zones: []string{}, Rules: []types.FirewallRule{}})
		return
	}
	result, fail := s.requestAgentFirewall(c, node, types.AgentFirewallRequest{Zone: zone})
	if fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, result.Status)
}

// Update 修改节点防火墙规则。
//
// @Summary 修改节点防火墙规则
// @Description 在节点 firewalld 的指定区域添加或移除一条端口、IP 或转发规则，zone 必须显式指定；同时写入运行时与持久配置。控制中心先校验并归一化参数，再在本机直接执行或经专用 pull channel 下发到目标节点（Agent 端会再校验一次）。成功响应携带变更后重新读取的实际状态；失败时尽量恢复原状态，命令被中断或无法完全恢复时错误会明确说明状态不确定、需要刷新。旧版 Agent（心跳能力不含 firewall）返回 501。写请求要求同源 Origin。需要管理员会话。
// @Tags 防火墙
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body types.FirewallChange true "要执行的规则变更；zone 必填"
// @Success 200 {object} types.FirewallStatus "变更后的最新状态"
// @Failure 400 {object} apiError "请求格式无效、区域或规则参数无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "缺少 Origin 或与当前站点不一致"
// @Failure 404 {object} apiError "节点不存在或区域不存在"
// @Failure 422 {object} apiError "firewalld 未运行或待移除的规则不存在"
// @Failure 501 {object} apiError "Agent 版本过旧，不支持防火墙管理"
// @Failure 502 {object} apiError "节点执行失败"
// @Failure 503 {object} apiError "节点上的 firewalld 不可用"
// @Failure 504 {object} apiError "节点未响应或执行超时（状态不确定，请刷新后核对）"
// @Router /api/nodes/{id}/firewall [put]
func (s *Handler) Update(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := respond.Node(c, s.store, s.logger, c.Param("id"))
	if !ok {
		return
	}
	var change types.FirewallChange
	if !respond.ReadJSON(c, &change) {
		return
	}
	change.Zone = strings.TrimSpace(change.Zone)
	// 变更必须指定明确且存在的区域：空区域在 GET 时回落默认区域，在写操作里
	// 会把规则落到调用方没有看到的区域，因此直接拒绝。
	if change.Zone == "" {
		respond.Error(c, http.StatusBadRequest, "请指定区域名称")
		return
	}
	if !systemfirewall.ValidZone(change.Zone) {
		respond.Error(c, http.StatusBadRequest, "区域名称无效")
		return
	}
	// 控制中心先校验并归一化，再执行或下发：无效参数不触达节点，Agent 端
	// 归一化一次作为兜底（旧版 Agent 不支持本通道，不会收到请求）。
	normalized, err := systemfirewall.NormalizeChange(change)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	change = normalized
	if node.ConnectionType != types.NodeConnectionAgent {
		ctx, cancel := context.WithTimeout(c.Request.Context(), localFirewallBudget)
		defer cancel()
		status, err := s.api.Apply(ctx, change)
		if err != nil {
			s.writeFirewallError(c, err)
			return
		}
		c.JSON(http.StatusOK, status)
		return
	}
	if !s.agentSupportsFirewall(node) {
		respond.Error(c, http.StatusNotImplemented, "Agent 版本过旧，不支持防火墙管理；请升级该节点的 Agent")
		return
	}
	result, fail := s.requestAgentFirewall(c, node, types.AgentFirewallRequest{Zone: change.Zone, Change: &change})
	if fail != nil {
		fail.write(c)
		return
	}
	c.JSON(http.StatusOK, result.Status)
}

// writeFirewallError 把本机节点的执行结果映射为标准 JSON 响应：*Error 用它
// 自带的状态码与说明，其余错误统一 500，不向浏览器泄漏内部细节。
func (s *Handler) writeFirewallError(c *gin.Context, err error) {
	var apiErr *systemfirewall.Error
	if errors.As(err, &apiErr) {
		respond.Error(c, apiErr.Code, apiErr.Message)
		return
	}
	s.logger.Error("firewall operation failed", "error", err)
	respond.Error(c, http.StatusInternalServerError, "防火墙操作失败")
}

// agentSupportsFirewall 判断 Agent 节点是否支持防火墙管理：依据心跳上报的
// capabilities 中的 firewall 标识；未上报该标识的旧版 Agent 视为不支持。
func (s *Handler) agentSupportsFirewall(node types.Node) bool {
	return slices.Contains(node.Capabilities, types.AgentCapabilityFirewall)
}

// requestAgentFirewall 向 Agent 节点下发一次防火墙请求并等待回报：超时未回报
// 返回 504；节点回报 ok=false 时以其自带的原因返回，状态码仅限业务相关取值
// （其余一律按 502，避免假 401/403 触发前端登录流程）。
func (s *Handler) requestAgentFirewall(c *gin.Context, node types.Node, request types.AgentFirewallRequest) (*types.AgentFirewallResult, *apiFailure) {
	id, err := pending.NewID()
	if err != nil {
		return nil, &apiFailure{http.StatusInternalServerError, err.Error()}
	}
	request.ID = id
	result, err := s.firewallRequests().Do(c.Request.Context(), node.ID, id, request, s.Wait)
	if err != nil {
		return nil, agentFirewallFailure(err)
	}
	if !result.OK {
		// 只透传与防火墙业务语义相关的状态码：401/403 会让浏览器误判会话
		// 过期或触发登录流程，节点回报的其余非预期状态码一律按 502 处理。
		code := result.Code
		switch code {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity,
			http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable,
			http.StatusGatewayTimeout:
		default:
			code = http.StatusBadGateway
		}
		message := strings.TrimSpace(result.Error)
		if message == "" {
			message = "该节点未能完成此操作"
		}
		return nil, &apiFailure{code, message}
	}
	return &result, nil
}

// agentFirewallFailure 把登记表返回的等待错误映射为客户端响应：超时与请求取消
// 按既有约定返回 504，登记表已关闭返回 503。
func agentFirewallFailure(err error) *apiFailure {
	switch {
	case errors.Is(err, pending.ErrTimeout), errors.Is(err, pending.ErrCanceled):
		return &apiFailure{http.StatusGatewayTimeout, err.Error()}
	case errors.Is(err, pending.ErrClosed):
		return &apiFailure{http.StatusServiceUnavailable, err.Error()}
	default:
		return &apiFailure{http.StatusInternalServerError, err.Error()}
	}
}
