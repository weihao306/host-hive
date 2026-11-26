package monitoring

import "github.com/gin-gonic/gin"

// Register mounts routes on a console group protected by session authentication.
func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/monitoring/status", s.GetMonitoringStatus)
	r.PUT("/nodes/:id/monitoring", s.UpdateMonitoringSettings)
	r.GET("/nodes/:id/monitoring/trends", s.GetMonitoringTrends)
	r.GET("/nodes/:id/monitoring/export", s.ExportMonitoringCSV)
	r.POST("/nodes/:id/monitoring/cleanup", s.CleanupMonitoringHistory)
}
