package websites

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// checkNodeWebsites 探测一个节点全部网站的代理目标连通性并写入数据库。
// 只有本机节点走这条路径：Agent 节点的目标地址相对于 Agent 主机，
// 由 Agent 自己探测后通过 reportAgentWebsiteReachability 上报。
// 探测只建立传输层连接（TCP 或 UNIX Socket），不关心上游具体服务。
func (s *Handler) CheckNode(ctx context.Context, nodeID string) error {
	websites, err := s.store.ListWebsites(ctx, nodeID)
	if err != nil {
		return err
	}
	if len(websites) == 0 {
		return nil
	}
	probe := s.Probe
	if probe == nil {
		probe = websiteops.ProbeWebsites
	}
	return s.store.SaveWebsiteReachability(ctx, nodeID, probe(ctx, websites))
}

// refreshNodeWebsites 探测本机网站的连通性并忽略失败：探测结果是辅助信息，
// 失败不应影响采样周期或已经生效的网站变更，只记录警告。
func (s *Handler) RefreshNode(ctx context.Context, nodeID string) {
	if err := s.CheckNode(ctx, nodeID); err != nil {
		s.logger.Warn("probe website upstream reachability", "node_id", nodeID, "error", err)
	}
}

// agentWebsiteTarget 是下发给 Agent 的探测目标，只包含探测所需字段。
type agentWebsiteTarget = schema.AgentWebsiteTarget // @name server.agentWebsiteTarget

// listAgentWebsites 返回凭据所属节点需要探测连通性的网站目标列表。
//
// @Summary Agent 获取待探测的网站目标
// @Description 返回凭据所属节点需要探测连通性的代理目标，只包含探测所需的 id、target_type 和 target。
// @Description 使用自定义配置的站点下发的是配置中实际生效的 proxy_pass 地址，Agent 才能探测到真正的上游；
// @Description 含 nginx 变量的目标应记为 unknown。Agent 每轮心跳后以及每次任务执行结束后各探测一次。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentWebsiteListResponse
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 500 {object} apiError "无法读取网站数据"
// @Security AgentBearer
// @Router /api/agent/websites [get]
func (s *Handler) ListAgentWebsites(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	websites, err := s.store.ListWebsites(c.Request.Context(), nodeID)
	if err != nil {
		s.logger.Error("list agent websites", "node_id", nodeID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "could not list websites")
		return
	}
	targets := make([]agentWebsiteTarget, 0, len(websites))
	for _, website := range websites {
		// 使用自定义配置的站点下发配置中实际生效的 proxy_pass，Agent 才能探测到真正的上游。
		targetType, target := websiteops.EffectiveWebsiteTarget(website)
		targets = append(targets, agentWebsiteTarget{ID: website.ID, TargetType: targetType, Target: target})
	}
	c.JSON(http.StatusOK, gin.H{"websites": targets})
}

// reportAgentWebsiteReachability 保存 Agent 在其主机上探测到的代理目标连通性结果。
// 结果只能写入凭据所属节点自己的网站，探测时间由控制中心统一记录。
//
// @Summary Agent 上报网站连通性探测结果
// @Description 保存 Agent 在自己主机上的探测结果。status 为 ok（传输层连接成功）、unreachable（连接失败）
// @Description 或 unknown（未探测或无法探测，例如无权限访问 UNIX Socket、目标含 nginx 变量）。
// @Description 只能写入凭据所属节点自己的网站，未知网站 ID 被忽略；探测时间由控制中心统一记录，
// @Description 避免 Agent 时钟偏差。单次超过 500 条返回 413。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body reachabilityReportRequest true "探测结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的探测结果"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 413 {object} apiError "单次上报超过 500 条"
// @Failure 500 {object} apiError "无法保存探测结果"
// @Security AgentBearer
// @Router /api/agent/websites/reachability [put]
func (s *Handler) ReportAgentWebsiteReachability(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	var request struct {
		Results []types.WebsiteReachabilityReport `json:"results"`
	}
	if c.ShouldBindJSON(&request) != nil {
		respond.Error(c, http.StatusBadRequest, "invalid reachability report")
		return
	}
	if err := s.store.SaveWebsiteReachability(c.Request.Context(), nodeID, request.Results); err != nil {
		if errors.Is(err, storage.ErrWebsiteReachabilityTooLarge) {
			respond.Error(c, http.StatusRequestEntityTooLarge, "reachability report too large")
			return
		}
		s.logger.Error("save agent website reachability", "node_id", nodeID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "could not save reachability")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
