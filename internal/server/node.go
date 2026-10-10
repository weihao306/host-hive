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
