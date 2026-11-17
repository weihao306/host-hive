package tasks

import "github.com/gin-gonic/gin"

func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/tasks", s.ListTasks)
	r.GET("/nodes/:id/tasks/:taskID", s.GetTask)
	r.POST("/nodes/:id/tasks/:taskID/fail-stale", s.FailStale)
}
