// Package nodes owns the nodes HTTP feature.
package nodes

import (
	"context"
	"log/slog"

	"host-hive/pkg/types"
)

type Store interface {
	GetNode(context.Context, string) (types.Node, error)
	ListNodes(context.Context) ([]types.Node, error)
	SaveNode(context.Context, types.Node) error
	SetNodeDisabled(context.Context, string, bool) error
	DeleteNode(context.Context, string) error
}
type Handler struct {
	store     Store
	logger    *slog.Logger
	Collect   func() (types.Node, error)
	closeNode func(string, string)
}

func New(store Store, logger *slog.Logger, closeNode func(string, string)) *Handler {
	return &Handler{store: store, logger: logger, closeNode: closeNode}
}
