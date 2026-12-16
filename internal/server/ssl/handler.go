// Package ssl owns certificate management, ACME tasks, and certificate file requests.
package ssl

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"host-hive/internal/server/pending"
	"host-hive/internal/storage"
	acmeops "host-hive/internal/system/acme"
	"host-hive/pkg/types"
)

const localNodeID = types.LocalNodeID

type Store interface {
	AgentNode(ctx context.Context, token string) (string, error)
	AppendAgentTaskLog(ctx context.Context, nodeID, taskID, chunk string) error
	ApplySSLCertStatus(ctx context.Context, nodeID string, status types.AgentSSLCertStatus) error
	CancelQueuedAgentTask(ctx context.Context, nodeID, taskID string) (bool, error)
	ClearWebsitesSSL(ctx context.Context, nodeID string, websiteIDs []string) error
	CompleteSSLTask(ctx context.Context, nodeID, taskID string) error
	CountSSLCertificates(ctx context.Context, nodeID string, count *int64) error
	CreateAgentTask(ctx context.Context, params storage.AgentTaskParams) (storage.AgentTask, error)
	CreateLocalAgentTask(ctx context.Context, params storage.AgentTaskParams) (storage.AgentTask, error)
	CreateSSLCertificate(ctx context.Context, cert types.SSLCertificate) error
	CreateSSLDNSCredential(ctx context.Context, nodeID, providerID, name string, values map[string]string) (types.SSLDNSCredential, error)
	DeleteSSLCertificate(ctx context.Context, nodeID, certID string) error
	DeleteSSLDNSCredential(ctx context.Context, nodeID, id string) error
	GetAgentTask(ctx context.Context, nodeID, taskID string) (storage.AgentTask, error)
	GetDNSCredentialSecret(ctx context.Context, nodeID, id string) (map[string]string, error)
	GetNode(ctx context.Context, id string) (types.Node, error)
	GetSSLCertificate(ctx context.Context, nodeID, certID string) (types.SSLCertificate, error)
	GetSSLSetting(ctx context.Context, nodeID string) (types.SSLSetting, error)
	ListAgentSSLCertRefs(ctx context.Context, nodeID string) ([]types.AgentSSLCertRef, error)
	ListSSLCertificates(ctx context.Context, nodeID string) ([]types.SSLCertificate, error)
	ListSSLDNSCredentials(ctx context.Context, nodeID string) ([]types.SSLDNSCredential, error)
	ListWebsites(ctx context.Context, nodeID string) ([]types.Website, error)
	SaveSSLCertStatuses(ctx context.Context, nodeID string, statuses []types.AgentSSLCertStatus) error
	SaveSSLSetting(ctx context.Context, setting types.SSLSetting) error
	SetSSLCertDeployments(ctx context.Context, nodeID, certID string, deployments []types.SSLDeployment) error
	StartLocalAgentTask(ctx context.Context, nodeID, taskID string) (bool, error)
	UpdateAgentTask(ctx context.Context, nodeID, taskID, status, message string) error
	UpdateSSLCertificate(ctx context.Context, cert types.SSLCertificate) error
	UpdateSSLDNSCredential(ctx context.Context, nodeID, id, name string, values map[string]string) (types.SSLDNSCredential, error)
}

type Handler struct {
	store         Store
	logger        *slog.Logger
	Acme          acmeops.AcmeManager
	TaskRunner    func(context.Context, storage.AgentTask, func(string)) error
	FileWait      time.Duration
	sslCancelMu   sync.Mutex
	sslCancels    map[string]context.CancelFunc
	sslFileMu     sync.Mutex
	sslFiles      *pending.Store[types.AgentSSLFileRequest, types.AgentSSLFileResult]
	applyWebsites func(context.Context, []types.Website) error
	refreshNode   func(context.Context) error
	wakeNode      func(nodeID string)
}

func New(store Store, logger *slog.Logger, apply func(context.Context, []types.Website) error, refresh func(context.Context) error, wake func(string)) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return &Handler{store: store, logger: logger, applyWebsites: apply, refreshNode: refresh, wakeNode: wake}
}
