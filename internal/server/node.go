package server

import (
	"context"
	"errors"
	"net/http"

	"host-hive/internal/storage"
	"host-hive/internal/system"

	"github.com/gin-gonic/gin"
)

const localNodeID = "local"

func (s *Server) Metrics(c *gin.Context) {
	ctx := c.Request.Context()
	if err := s.refreshLocalNode(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, "无法读取主机数据")
		return
	}

	node, err := s.store.GetNode(ctx, localNodeID)
	if err != nil {
		s.logger.Error("read local node from database", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	// The dashboard expects a JSON array of nodes and reads the first item.
	c.JSON(http.StatusOK, []system.Node{node})
}

// ListNodes returns all nodes stored by the control center.
func (s *Server) ListNodes(c *gin.Context) {
	ctx := c.Request.Context()
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		s.logger.Error("list nodes", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	// 数据库为空通常意味着首次启动时采集失败，尝试补采本机节点。
	if len(nodes) == 0 {
		if refreshErr := s.refreshLocalNode(ctx); refreshErr != nil {
			s.logger.Warn("local node resample failed", "error", refreshErr)
		} else if nodes, err = s.store.ListNodes(ctx); err != nil {
			s.logger.Error("list nodes after local sample", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
			return
		}
	}

	c.JSON(http.StatusOK, nodes)
}

// GetNode returns a single persisted node by ID.
func (s *Server) GetNode(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")

	node, err := s.store.GetNode(ctx, id)
	if errors.Is(err, storage.ErrNodeNotFound) && id == localNodeID {
		// 本机节点缺失时重新采集一次，避免数据库首次写入失败导致页面不可用。
		if refreshErr := s.refreshLocalNode(ctx); refreshErr == nil {
			node, err = s.store.GetNode(ctx, id)
		}
	}
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("get node", "id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	c.JSON(http.StatusOK, node)
}

// refreshLocalNode 采集本机信息并写入数据库。
func (s *Server) refreshLocalNode(ctx context.Context) error {
	node, err := system.LocalNode()
	if err != nil {
		return err
	}
	return s.store.SaveNode(ctx, node)
}
