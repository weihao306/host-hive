package websites

import "github.com/gin-gonic/gin"

func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/websites", s.ListWebsites)
	r.GET("/nodes/:id/websites/:websiteID", s.GetWebsite)
	r.GET("/nodes/:id/websites/:websiteID/config", s.GetWebsiteConfig)
	r.PUT("/nodes/:id/websites/:websiteID/config", s.SaveWebsiteConfig)
	r.POST("/nodes/:id/websites/:websiteID/cache/purge", s.PurgeWebsiteCache)
	r.POST("/nodes/:id/websites", s.CreateWebsite)
	r.PUT("/nodes/:id/websites/:websiteID", s.UpdateWebsite)
	r.DELETE("/nodes/:id/websites/:websiteID", s.DeleteWebsite)
}
