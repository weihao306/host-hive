package nodes

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
	hostinfo "host-hive/internal/system/host"
	"host-hive/pkg/types"
)

const localNodeID = types.LocalNodeID

// Metrics 立即采集本机指标并返回本机节点。
//
// @Summary 刷新并返回本机指标
// @Description 立即触发一次本机采集并持久化，然后以单元素 JSON 数组返回本机节点。
// @Description 采集失败时不更新已有快照，返回 500。需要管理员会话。
// @Tags 节点
// @Produce json
// @Success 200 {array} types.Node "单元素数组，内容为本机节点"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法读取主机数据"
// @Router /api/node/metrics [get]
func (s *Handler) Metrics(c *gin.Context) {
	ctx := c.Request.Context()
	if err := s.RefreshLocal(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, "无法读取主机数据")
		return
	}

	node, err := s.store.GetNode(ctx, localNodeID)
	if err != nil {
		s.logger.Error("read local node from database", "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取节点数据")
		return
	}

	// The dashboard expects a JSON array of nodes and reads the first item.
	c.JSON(http.StatusOK, []hostinfo.Node{node})
}

// ListNodes returns all nodes stored by the control center.
//
// @Summary 获取节点列表
// @Description 返回控制中心持久化的全部节点及各自最近一次指标快照。数据库为空且本机采集可用时，
// @Description 会自动补采一次本机节点。需要管理员会话。
// @Tags 节点
// @Produce json
// @Success 200 {array} types.Node "节点列表，本机节点 ID 固定为 local"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法读取节点数据"
// @Router /api/nodes [get]
// @Router /api/node/ [get]
func (s *Handler) ListNodes(c *gin.Context) {
	ctx := c.Request.Context()
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		s.logger.Error("list nodes", "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取节点数据")
		return
	}

	// 数据库为空通常意味着首次启动时采集失败，尝试补采本机节点。
	if len(nodes) == 0 {
		if refreshErr := s.RefreshLocal(ctx); refreshErr != nil {
			s.logger.Warn("local node resample failed", "error", refreshErr)
		} else if nodes, err = s.store.ListNodes(ctx); err != nil {
			s.logger.Error("list nodes after local sample", "error", err)
			respond.Error(c, http.StatusInternalServerError, "无法读取节点数据")
			return
		}
	}

	c.JSON(http.StatusOK, nodes)
}

// GetNode returns a single persisted node by ID.
//
// @Summary 获取节点详情
// @Description 返回指定节点及其最近一次指标快照。本机节点在数据库中缺失时会重新采集一次。
// @Description 需要管理员会话。
// @Tags 节点
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.Node
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取节点数据"
// @Router /api/nodes/{id} [get]
func (s *Handler) GetNode(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")

	node, err := s.store.GetNode(ctx, id)
	if errors.Is(err, storage.ErrNodeNotFound) && id == localNodeID {
		// 本机节点缺失时重新采集一次，避免数据库首次写入失败导致页面不可用。
		if refreshErr := s.RefreshLocal(ctx); refreshErr == nil {
			node, err = s.store.GetNode(ctx, id)
		}
	}
	if errors.Is(err, storage.ErrNodeNotFound) {
		respond.Error(c, http.StatusNotFound, "节点不存在")
		return
	}
	if err != nil {
		s.logger.Error("get node", "id", id, "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取节点数据")
		return
	}

	c.JSON(http.StatusOK, node)
}

// SetNodeStatus 停用或启用 Agent 节点。
//
// @Summary 停用/启用节点
// @Description 停用远程节点后拒绝其后续 Agent 上报，并结束该节点的全部终端会话；重新启用后恢复接收。
// @Description 本机节点不受该接口影响。需要管理员会话。
// @Tags 节点
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body nodeStatusRequest true "目标状态"
// @Success 200 {object} apiStatus "status 为 disabled 或 enabled"
// @Failure 400 {object} apiError "请求体格式错误或无法修改节点状态"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/status [put]
func (s *Handler) SetNodeStatus(c *gin.Context) {
	var request struct {
		Disabled bool `json:"disabled"`
	}
	if c.ShouldBindJSON(&request) != nil {
		respond.Error(c, http.StatusBadRequest, "invalid node status")
		return
	}
	if err := s.store.SetNodeDisabled(c.Request.Context(), c.Param("id"), request.Disabled); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			respond.Error(c, http.StatusNotFound, "节点不存在")
			return
		}
		respond.Error(c, http.StatusBadRequest, "无法修改节点状态")
		return
	}
	if request.Disabled {
		s.closeNode(c.Param("id"), "node_disabled")
	}
	c.JSON(http.StatusOK, gin.H{"status": map[bool]string{true: "disabled", false: "enabled"}[request.Disabled]})
}

// DeleteNode 删除远程节点及其指标快照并撤销节点凭证。
//
// @Summary 删除节点
// @Description 删除远程节点、其最近指标快照并撤销节点凭证，同时结束该节点的终端会话。
// @Description 本机节点不可删除，返回 400。该操作不可撤销。需要管理员会话。
// @Tags 节点
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} apiStatus "status 为 deleted"
// @Failure 400 {object} apiError "本机节点不可删除，或数据库删除失败"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id} [delete]
func (s *Handler) DeleteNode(c *gin.Context) {
	if err := s.store.DeleteNode(c.Request.Context(), c.Param("id")); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			respond.Error(c, http.StatusNotFound, "节点不存在")
			return
		}
		respond.Error(c, http.StatusBadRequest, "无法删除节点")
		return
	}
	s.closeNode(c.Param("id"), "node_deleted")

	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}

// RefreshLocal 采集本机信息并写入数据库。
func (s *Handler) RefreshLocal(ctx context.Context) error {
	collect := s.Collect
	if collect == nil {
		collect = hostinfo.LocalNode
	}
	node, err := collect()
	if err != nil {
		return err
	}
	return s.store.SaveNode(ctx, node)
}
