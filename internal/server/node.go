package server

import (
	"host-hive/internal/system"
	"net/http"

	"github.com/gin-gonic/gin"
)

func (s *Server) Metrics(c *gin.Context) {
	node, err := system.LocalNode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, "无法读取主机数据")
		return
	}
	// The dashboard expects a JSON array of nodes and reads the first item.
	c.JSON(http.StatusOK, []system.Node{node})
}

// ListNodes returns nodes currently known to the control center.
func (s *Server) ListNodes(c *gin.Context) {
	node, err := system.LocalNode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}
	c.JSON(http.StatusOK, []system.Node{node})
}

// GetNode returns a single node by ID. Only the local node is currently
// managed by the control center; other IDs are reported as missing.
func (s *Server) GetNode(c *gin.Context) {
	node, err := system.LocalNode()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}
	if c.Param("id") != node.ID {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	c.JSON(http.StatusOK, node)
}
