package monitoring

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/pkg/types"
)

// CleanupMonitoringHistory runs the fold/drop pass now and reports what changed:
// detail rows removed from the history table, hour buckets folded into aggregates,
// and aggregate rows dropped past the retention. The append path already folds
// bounded work after every sample; this endpoint lets an operator reclaim history
// after a settings change or an offline period. Write request requires same-origin
// Origin.
//
// @Summary 监控历史清理
// @Description 立刻执行历史 fold/drop pass: expired detail rows into hour buckets, aggregates past retention dropped. Returns counts {detail_removed, aggregate_buckets_folded, aggregate_removed}. Write request requires same-origin Origin. Agent 节点：tells the node to run its own fold/drop over the pull channel and reports the counts (node not responding 504).
// @Tags 监控
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} types.MonitoringCleanupResult "清理结果计数"
// @Failure 401 {object} apiError "未登录 or session expired"
// @Failure 403 {object} apiError "Origin missing or inconsistent"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "fold or drop pass failed"
// @Failure 504 {object} apiError "Agent 节点未响应（数据不可可用）"
// @Router /api/nodes/{id}/monitoring/cleanup [post]
func (s *Handler) CleanupMonitoringHistory(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.monitorNode(c, c.Param("id"))
	if !ok {
		return
	}
	if node.ConnectionType != "local" {
		reported, err := s.fetchAgentMonitoring(c, node, types.AgentMonitoringCleanup, "", "")
		if err != nil {
			c.JSON(http.StatusGatewayTimeout, gin.H{"error": err.Error()})
			return
		}
		c.JSON(http.StatusOK, types.MonitoringCleanupResult{
			NodeID:           node.ID,
			DetailRemoved:    reported.DetailRemoved,
			BucketsFolded:    reported.BucketsFolded,
			AggregateRemoved: reported.AggregateRemoved,
		})
		return
	}
	result, err := s.store.PruneMetricHistory(c.Request.Context(), node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "历史清理失败"})
		return
	}
	c.JSON(http.StatusOK, types.MonitoringCleanupResult{
		NodeID:           node.ID,
		DetailRemoved:    result.DetailRemoved,
		BucketsFolded:    result.BucketsFolded,
		AggregateRemoved: result.AggregateRemoved,
	})
}
