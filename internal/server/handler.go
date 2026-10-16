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

	staticFS, err := fs.Sub(webFiles, "web/static")
	if err != nil {
		return err
	}
	indexHTML, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		return err
	}
	overviewHTML, err := webFiles.ReadFile("web/overview.html")
	if err != nil {
		return err
	}

	r.GET("/", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", indexHTML)
	})
	r.GET("/overview", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", overviewHTML)
	})
	r.StaticFS("/static", http.FS(staticFS))

	r.GET("/healthz", func(c *gin.Context) {
		// The dashboard reads health.status directly, not from an API envelope.
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	api := r.Group("/api")
	node := api.Group("/node")
	node.GET("/metrics", s.Metrics)
	node.GET("/", s.ListNodes)
	api.GET("/nodes", s.ListNodes)

	return r.Run(address)
}
