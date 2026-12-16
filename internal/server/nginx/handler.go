// Package nginx owns the nginx HTTP feature.
package nginx

import (
	"context"
	"log/slog"
	"sync"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

const localNodeID = types.LocalNodeID

type Store interface {
	GetNode(context.Context, string) (types.Node, error)
	CreateNginxInstallTask(context.Context, string) (storage.AgentTask, error)
	LatestAgentTask(context.Context, string) (storage.AgentTask, error)
	CreateNginxStartTask(context.Context, string) (storage.AgentTask, error)
	CreateNginxServiceTask(context.Context, string, string) (storage.AgentTask, error)
}
type Handler struct {
	store        Store
	logger       *slog.Logger
	Install      func(context.Context, string) error
	Service      func(context.Context, string) error
	nginxInstall sync.Mutex
	nginxService sync.Mutex
	refreshNode  func(context.Context) error
	notifyTask   func(storage.AgentTask)
}

func New(store Store, logger *slog.Logger, refresh func(context.Context) error, notify func(storage.AgentTask)) *Handler {
	return &Handler{store: store, logger: logger, refreshNode: refresh, notifyTask: notify}
}
