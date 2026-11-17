// Package agents owns Agent enrollment, reports, task polling and wakeups.
package agents

import (
	"context"
	"log/slog"
	"time"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

type Store interface {
	AgentNode(ctx context.Context, token string) (string, error)
	AppendAgentTaskLog(ctx context.Context, nodeID, taskID, chunk string) error
	ApprovePendingNode(ctx context.Context, id string) error
	ClaimAgentTask(ctx context.Context, nodeID string) (*storage.AgentTask, error)
	CompleteSSLTask(ctx context.Context, nodeID, taskID string) error
	CompleteWebsiteApply(ctx context.Context, nodeID, taskID string) error
	CreateApprovalEnrollment(ctx context.Context, token, mode string, expires time.Time) error
	CreateEnrollment(ctx context.Context, token, mode string, expires time.Time) error
	EnrollAgent(ctx context.Context, token string, node types.Node) (string, string, error)
	ListEnrollments(ctx context.Context) ([]storage.EnrollmentInfo, error)
	ListPendingNodes(ctx context.Context) ([]storage.PendingNodeInfo, error)
	RejectPendingNode(ctx context.Context, id string) error
	RevokeAgent(ctx context.Context, nodeID string) error
	RevokeEnrollment(ctx context.Context, id string) error
	SaveAgentNode(ctx context.Context, node types.Node) error
	UpdateAgentTask(ctx context.Context, nodeID, taskID, status, message string) error
}

type Handler struct {
	store         Store
	logger        *slog.Logger
	taskWake      *agentTaskWake
	closeNode     func(string, string)
	injectSecrets func(context.Context, string, *storage.AgentTask)
}

func New(store Store, logger *slog.Logger, closeNode func(string, string), injectSecrets func(context.Context, string, *storage.AgentTask)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{store: store, logger: logger, taskWake: newAgentTaskWake(), closeNode: closeNode, injectSecrets: injectSecrets}
}
