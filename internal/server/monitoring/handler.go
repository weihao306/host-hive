// Package monitoring owns the console monitoring history API: collection status,
// the enable switch, trend queries, CSV export, and manual fold/drop cleanup.
package monitoring

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// SampleIntervalSeconds is the sampling interval advertised in status responses (30
// s). It mirrors sampleInterval in internal/server/handler.go for local nodes and
// agentReportInterval in internal/agent/runtime.go for Agent heartbeats; separate
// tests assert the constants never drift apart.
const SampleIntervalSeconds = 30

// Store is the narrow storage surface the monitoring feature uses. History rows
// and settings live in the main database (stage 1); Agent nodes keep their history
// on the node itself (its own process opens a separate SQLite file) and reach the
// console only through the pull channel, so the main DB holds zero history rows
// for agent nodes.
type Store interface {
	GetNode(ctx context.Context, id string) (types.Node, error)
	AgentNode(ctx context.Context, token string) (string, error)
	GetMonitorEnabled(ctx context.Context, nodeID string) (bool, error)
	SetMonitorEnabled(ctx context.Context, nodeID string, enabled bool) error
	GetMetricCoverage(ctx context.Context, nodeID string) (storage.MetricCoverage, error)
	ListMetricHistory(ctx context.Context, nodeID string, from, to storage.Timestamp) ([]storage.MetricHistory, error)
	ListMetricHourTrend(ctx context.Context, nodeID string, from, to storage.Timestamp) ([]storage.MetricAggregate, error)
	PruneMetricHistory(ctx context.Context, nodeID string) (storage.MetricPruneResult, error)
	// DatabaseFileSize reports the history database file size in bytes (0 for
	// memory or file: DSNs), shown as 「存储占用」 on the status card.
	DatabaseFileSize() uint64
}

type Handler struct {
	store       Store
	logger      *slog.Logger
	refreshNode func(context.Context) error
	wakeNode    func(nodeID string)
	monitorMu   sync.Mutex
	monitors    map[string]*agentMonitoringRequest
	// Wait bounds one pull-channel exchange; tests and deployments may shorten it.
	Wait time.Duration
}

// New wires the feature to the shared store and the local node refresh callback.
// The refresh callback is the same as SSL passes: sampling a local node once right
// away, so enabling monitoring can produce a first history row without waiting for
// the background sample cycle. wakeNode serves the Agent pull channel, wired the
// same way as SSL's agents.WakeNode in initFeatures.
func New(store Store, logger *slog.Logger, refresh func(context.Context) error, wake func(nodeID string)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{store: store, logger: logger, refreshNode: refresh, wakeNode: wake}
}

// monitorNode reads the target node; unknown ids get 404. Local nodes serve from
// the main-database history tables; Agent nodes are answered through the pull
// channel GET/PUT /api/agent/monitoring: the node reports rows from its own
// metrics database, no task records and no control-side copies (see agent_channel.go).
func (s *Handler) monitorNode(c *gin.Context, id string) (types.Node, bool) {
	node, err := s.store.GetNode(c.Request.Context(), id)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return types.Node{}, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return types.Node{}, false
	}
	return node, true
}
