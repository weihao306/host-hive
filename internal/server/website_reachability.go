package server

import (
	"context"
	"errors"
	"net/http"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

// checkNodeWebsites 探测一个节点全部网站的代理目标连通性并写入数据库。
// 只有本机节点走这条路径：Agent 节点的目标地址相对于 Agent 主机，
// 由 Agent 自己探测后通过 reportAgentWebsiteReachability 上报。
// 探测只建立传输层连接（TCP 或 UNIX Socket），不关心上游具体服务。
func (s *Server) checkNodeWebsites(ctx context.Context, nodeID string) error {
	websites, err := s.store.ListWebsites(ctx, nodeID)
	if err != nil {
		return err
	}
	if len(websites) == 0 {
		return nil
	}
	probe := s.probeWebsites
	if probe == nil {
		probe = system.ProbeWebsites
	}
	return s.store.SaveWebsiteReachability(ctx, nodeID, probe(ctx, websites))
}

// refreshNodeWebsites 探测本机网站的连通性并忽略失败：探测结果是辅助信息，
// 失败不应影响采样周期或已经生效的网站变更，只记录警告。
func (s *Server) refreshNodeWebsites(ctx context.Context, nodeID string) {
	if err := s.checkNodeWebsites(ctx, nodeID); err != nil {
		s.logger.Warn("probe website upstream reachability", "node_id", nodeID, "error", err)
	}
}

// agentWebsiteTarget 是下发给 Agent 的探测目标，只包含探测所需字段。
type agentWebsiteTarget struct {
	ID         string `json:"id"`
	TargetType string `json:"target_type"`
	Target     string `json:"target"`
}

// listAgentWebsites 返回凭据所属节点需要探测连通性的网站目标列表。
func (s *Server) listAgentWebsites(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	websites, err := s.store.ListWebsites(c.Request.Context(), nodeID)
	if err != nil {
		s.logger.Error("list agent websites", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list websites"})
		return
	}
	targets := make([]agentWebsiteTarget, 0, len(websites))
	for _, website := range websites {
		// 使用自定义配置的站点下发配置中实际生效的 proxy_pass，Agent 才能探测到真正的上游。
		targetType, target := system.EffectiveWebsiteTarget(website)
		targets = append(targets, agentWebsiteTarget{ID: website.ID, TargetType: targetType, Target: target})
	}
	c.JSON(http.StatusOK, gin.H{"websites": targets})
}

// reportAgentWebsiteReachability 保存 Agent 在其主机上探测到的代理目标连通性结果。
// 结果只能写入凭据所属节点自己的网站，探测时间由控制中心统一记录。
func (s *Server) reportAgentWebsiteReachability(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Results []types.WebsiteReachabilityReport `json:"results"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid reachability report"})
		return
	}
	if err := s.store.SaveWebsiteReachability(c.Request.Context(), nodeID, request.Results); err != nil {
		if errors.Is(err, storage.ErrWebsiteReachabilityTooLarge) {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "reachability report too large"})
			return
		}
		s.logger.Error("save agent website reachability", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save reachability"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
