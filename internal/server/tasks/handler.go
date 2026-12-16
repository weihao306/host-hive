// Package tasks owns the tasks HTTP feature.
package tasks

import (
	"context"
	"log/slog"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

const localNodeID = types.LocalNodeID

type Store interface {
	FailStaleAgentTask(context.Context, string, string, time.Duration) error
	ListAgentTasksPage(context.Context, string, storage.AgentTaskListFilter) (storage.AgentTaskPage, error)
	GetAgentTask(context.Context, string, string) (storage.AgentTask, error)
}
type Handler struct {
	store  Store
	logger *slog.Logger
}

func New(store Store, logger *slog.Logger) *Handler {
	return &Handler{store: store, logger: logger}
}
