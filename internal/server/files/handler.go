// Package files owns local file operations, upload sessions, and Agent channels.
package files

import (
	"context"
	"log/slog"
	"sync"

	"github.com/gorilla/websocket"

	"host-hive/pkg/types"
)

const localNodeID = "local"

// Store lists only the persistence operations required by file management.
type Store interface {
	GetNode(context.Context, string) (types.Node, error)
	AgentNode(context.Context, string) (string, error)
	GetFileSetting(context.Context, string) (types.FileSettings, error)
	SaveFileSetting(context.Context, types.FileSettings) error
	ListWebsites(context.Context, string) ([]types.Website, error)
	ListSSLCertificates(context.Context, string) ([]types.SSLCertificate, error)
}

type Handler struct {
	store         Store
	logger        *slog.Logger
	allowInsecure func() bool
	uploadMu      sync.Mutex
	uploads       map[string]*fileUpload
	fileAgents    *fileAgentRegistry
}

func New(store Store, logger *slog.Logger, allowInsecure func() bool) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if allowInsecure == nil {
		allowInsecure = func() bool { return false }
	}
	return &Handler{
		store: store, logger: logger, allowInsecure: allowInsecure,
		fileAgents: &fileAgentRegistry{nodes: make(map[string]*fileAgentConnection)},
	}
}

// Close releases the feature's uploads and connected Agent sockets.
func (s *Handler) Close() {
	if s == nil {
		return
	}
	s.uploadMu.Lock()
	for id := range s.uploads {
		s.removeUpload(id)
	}
	s.uploadMu.Unlock()
	if s.fileAgents != nil {
		s.fileAgents.Lock()
		peers := s.fileAgents.nodes
		s.fileAgents.nodes = make(map[string]*fileAgentConnection)
		s.fileAgents.Unlock()
		for _, peer := range peers {
			peer.conn.Close()
		}
	}
}

var fileUpgrader = websocket.Upgrader{ReadBufferSize: 4096, WriteBufferSize: 16 * 1024}
