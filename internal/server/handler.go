package server

import (
	"github.com/gin-gonic/gin"
)

func NewHandler(address string) error {
	r := gin.New()
	r.Use(gin.Logger(), gin.Recovery())

	r.GET("/healthz", func(c *gin.Context) {
		ok(c, gin.H{"status": "ok"}, nil)
	})

	return r.Run(address)
}
