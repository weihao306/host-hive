// Package terminal owns local PTYs, Agent sockets and terminal session metadata.
package terminal

import (
	"context"
	"log/slog"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/auth"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

const localNodeID = types.LocalNodeID

type Store interface {
	AgentNode(ctx context.Context, token string) (string, error)
	CreateTerminalSession(ctx context.Context, session storage.TerminalSession) error
	FinishTerminalSession(ctx context.Context, id, reason string, input, output uint64, dimensions ...uint16) error
	GetNode(ctx context.Context, id string) (types.Node, error)
	ListTerminalSessions(ctx context.Context, nodeID string, limit int) ([]storage.TerminalSession, error)
	SessionUsername(ctx context.Context, id string) (string, bool)
}

type Handler struct {
	store         Store
	logger        *slog.Logger
	auth          *auth.Handler
	terminal      *terminalRegistry
	allowInsecure func() bool
}

func New(store Store, logger *slog.Logger, sessions *auth.Handler, allowInsecure func() bool) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if allowInsecure == nil {
		allowInsecure = func() bool { return false }
	}
	return &Handler{store: store, logger: logger, auth: sessions, terminal: newTerminalRegistry(), allowInsecure: allowInsecure}
}

func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/terminal/sessions", s.ListTerminalSessions)
	r.GET("/nodes/:id/terminal/users", s.ListUsers)
}
