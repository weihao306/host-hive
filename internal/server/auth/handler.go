// Package auth owns administrator sessions, credentials, and auth middleware.
package auth

import (
	"context"
	"time"

	"github.com/gin-gonic/gin"
)

type Store interface {
	SessionUsername(context.Context, string) (string, bool)
	Authenticate(context.Context, string, string) error
	CreateSession(context.Context, string, time.Time) error
	DeleteSession(context.Context, string) error
	ChangeAuth(context.Context, string, string) error
}

type Handler struct{ store Store }

func New(store Store) *Handler { return &Handler{store: store} }

func (s *Handler) Register(r *gin.Engine) {
	r.POST("/api/auth/login", s.Login)
	protected := r.Group("/api", s.RequireAPI())
	protected.POST("/auth/logout", s.Logout)
	protected.GET("/auth", s.Status)
	protected.PUT("/auth/credentials", s.ChangeCredentials)
	protected.POST("/auth/credentials", s.ChangeCredentials)
}
