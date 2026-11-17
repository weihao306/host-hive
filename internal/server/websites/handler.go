// Package websites owns website HTTP operations and reachability reporting.
package websites

import (
	"context"
	"log/slog"

	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

type Store interface {
	GetNode(context.Context, string) (types.Node, error)
	AgentNode(context.Context, string) (string, error)
	ListWebsites(context.Context, string) ([]types.Website, error)
	GetWebsite(context.Context, string, string) (types.Website, error)
	CreateWebsite(context.Context, types.Website) error
	UpdateWebsite(context.Context, types.Website) error
	DeleteWebsite(context.Context, string, string) error
	QueueWebsiteCreate(context.Context, string, types.Website) (types.Website, storage.AgentTask, error)
	QueueWebsiteUpdate(context.Context, string, types.Website, string) (types.Website, storage.AgentTask, error)
	QueueWebsiteDelete(context.Context, string, string) (storage.AgentTask, error)
	QueueWebsiteCachePurge(context.Context, string, string, string) (storage.AgentTask, error)
	RecordLocalAgentTask(context.Context, string, string, string, error) error
	SaveWebsiteReachability(context.Context, string, []types.WebsiteReachabilityReport) error
}

type Handler struct {
	store      Store
	logger     *slog.Logger
	Manager    websiteops.WebsiteManager
	Probe      func(context.Context, []types.Website) []types.WebsiteReachabilityReport
	notifyTask func(storage.AgentTask)
}

func New(store Store, logger *slog.Logger, manager websiteops.WebsiteManager, notify func(storage.AgentTask)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{store: store, logger: logger, Manager: manager, notifyTask: notify}
}

func (s *Handler) notify(task storage.AgentTask) {
	if s.notifyTask != nil {
		s.notifyTask(task)
	}
}
