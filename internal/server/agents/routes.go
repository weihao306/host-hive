package agents

import "github.com/gin-gonic/gin"

// RegisterAdmin mounts routes on an administrator-authenticated /api group.
func (s *Handler) RegisterAdmin(r gin.IRoutes) {
	r.POST("/agents/enrollment", s.createAgentEnrollment)
	r.GET("/agents/enrollment", s.listAgentEnrollments)
	r.DELETE("/agents/enrollment/:id", s.revokeAgentEnrollment)
	r.DELETE("/agents/:id/credentials", s.revokeAgentCredential)
	r.GET("/agents/pending", s.listPendingNodes)
	r.POST("/agents/pending/:id/approve", s.approvePendingNode)
	r.DELETE("/agents/pending/:id", s.rejectPendingNode)
}

// RegisterAgent mounts routes on /api/agent; handlers validate Agent credentials.
func (s *Handler) RegisterAgent(r gin.IRoutes) {
	r.POST("/enroll", s.enrollAgent)
	r.PUT("/heartbeat", s.agentHeartbeat)
	r.PUT("/tasks/:taskID", s.updateAgentTask)
	r.PUT("/tasks/:taskID/log", s.appendAgentTaskLog)
	r.GET("/tasks/next", s.claimAgentTask)
}
