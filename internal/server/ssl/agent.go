package ssl

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

// listAgentSSLCertificates 返回 Agent 需要在本机解析的证书列表。
//
// @Summary Agent 读取待解析证书
// @Description 返回凭据所属节点需要解析证书文件的记录（签发中与已生效的证书）；
// @Description Agent 在心跳后和每次任务结束后解析证书文件并回报状态。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentSSLCertListResponse "待解析证书引用列表"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/ssl/certificates [get]
func (s *Handler) ListAgentCertificates(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	refs, err := s.store.ListAgentSSLCertRefs(c.Request.Context(), nodeID)
	if err != nil {
		s.logger.Error("list agent ssl certificates", "node_id", nodeID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "could not list certificates")
		return
	}
	c.JSON(http.StatusOK, gin.H{"certificates": refs})
}

type agentSSLCertListResponse struct {
	Certificates []types.AgentSSLCertRef `json:"certificates"`
} // @name server.agentSSLCertListResponse

// reportAgentSSLCertificates 接收 Agent 解析证书文件的结果。
//
// @Summary Agent 上报证书状态
// @Description Agent 解析本机证书文件（fullchain.cer 等）后批量上报解析结果；
// @Description 控制中心据此刷新证书的有效期、序列号与文件信息，签发中的证书在文件
// @Description 出现后转为已生效。单次最多 500 条。只能上报凭据所属节点的证书。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentSSLCertReportRequest true "证书解析结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的证书状态列表，或超出数量限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 500 {object} apiError "无法保存证书状态"
// @Security AgentBearer
// @Router /api/agent/ssl/certificates [put]
func (s *Handler) ReportAgentCertificates(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		respond.Error(c, http.StatusUnauthorized, "invalid agent credential")
		return
	}
	var request struct {
		Results []types.AgentSSLCertStatus `json:"results"`
	}
	if c.ShouldBindJSON(&request) != nil {
		respond.Error(c, http.StatusBadRequest, "invalid certificate report")
		return
	}
	if len(request.Results) > 500 {
		respond.Error(c, http.StatusBadRequest, "too many certificate results")
		return
	}
	if err := s.store.SaveSSLCertStatuses(c.Request.Context(), nodeID, request.Results); err != nil {
		s.logger.Error("save agent ssl certificate statuses", "node_id", nodeID, "error", err)
		respond.Error(c, http.StatusInternalServerError, "could not save certificate statuses")
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentSSLCertReportRequest struct {
	Results []types.AgentSSLCertStatus `json:"results"`
} // @name server.agentSSLCertReportRequest
