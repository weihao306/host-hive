package nodes

import "github.com/gin-gonic/gin"

func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/node/metrics", s.Metrics)
	r.GET("/node/", s.ListNodes)
	r.GET("/nodes", s.ListNodes)
	r.GET("/nodes/:id", s.GetNode)
	r.PUT("/nodes/:id/status", s.SetNodeStatus)
	r.DELETE("/nodes/:id", s.DeleteNode)
}
