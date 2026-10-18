package server

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
)

type Server struct{}

// Embed the entire web tree, including assets in nested directories.
//
//go:embed web
var webFiles embed.FS

func NewHandler(address string) error {
	s := &Server{}

	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	if err := registerStaticRoutes(r); err != nil {
		return err
	}
	registerAPIRoutes(r, s)

	return r.Run(address)
}

func registerStaticRoutes(r *gin.Engine) error {
	staticFS, err := fs.Sub(webFiles, "web/static")
	if err != nil {
		return err
	}
	overviewHTML, err := webFiles.ReadFile("web/overview.html")
	if err != nil {
		return err
	}
	nodesHTML, err := webFiles.ReadFile("web/nodes.html")
	if err != nil {
		return err
	}
	nodeDetailHTML, err := webFiles.ReadFile("web/node-detail.html")
	if err != nil {
		return err
	}

	r.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", overviewHTML)
	})
	r.GET("/nodes", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", nodesHTML)
	})
	r.GET("/nodes/:id", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", nodeDetailHTML)
	})
	r.StaticFS("/static", http.FS(staticFS))

	return nil
}

func registerAPIRoutes(r *gin.Engine, s *Server) {
	r.GET("/healthz", func(c *gin.Context) {
		// The dashboard reads health.status directly, not from an API envelope.
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	api := r.Group("/api")
	node := api.Group("/node")
	node.GET("/metrics", s.Metrics)
	node.GET("/", s.ListNodes)
	api.GET("/nodes", s.ListNodes)
	api.GET("/nodes/:id", s.GetNode)
}
