package nginx

import "github.com/gin-gonic/gin"

func (s *Handler) Register(r gin.IRoutes) {
	r.POST("/nodes/:id/nginx/install", s.InstallNginx)
	r.GET("/nodes/:id/nginx/install", s.GetAgentNginxInstall)
	r.POST("/nodes/:id/nginx/start", s.StartNginx)
	r.POST("/nodes/:id/nginx/stop", s.StopNginx)
	r.POST("/nodes/:id/nginx/restart", s.RestartNginx)
	r.POST("/nodes/:id/nginx/reload", s.ReloadNginx)
	r.POST("/nodes/:id/nginx/uninstall", s.UninstallNginx)
}
