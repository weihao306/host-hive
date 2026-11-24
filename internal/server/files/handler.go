// Package files owns local file operations, upload sessions, and Agent channels.
package files

import (
	"context"
	"log/slog"
	"os"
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

	archiveMu        sync.Mutex
	archives         map[string]*fileArchive
	archiveRoot      string
	archiveSweepStop chan struct{}
	archiveWG        sync.WaitGroup
	archiveClosed    bool

	transferMu        sync.Mutex
	transfers         map[string]*fileTransferJob
	transferSweepStop chan struct{}
	transferWG        sync.WaitGroup
	transferClosed    bool
}

func New(store Store, logger *slog.Logger, allowInsecure func() bool) *Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if allowInsecure == nil {
		allowInsecure = func() bool { return false }
	}
	h := &Handler{
		store: store, logger: logger, allowInsecure: allowInsecure,
		fileAgents: &fileAgentRegistry{nodes: make(map[string]*fileAgentConnection)},
	}
	// 打包临时目录与清理循环在首次打包时按需创建。
	return h
}

// Close releases uploads, archives and connected Agent sockets.
func (s *Handler) Close() {
	if s == nil {
		return
	}
	s.uploadMu.Lock()
	for id := range s.uploads {
		s.removeUpload(id)
	}
	s.uploadMu.Unlock()
	s.archiveMu.Lock()
	s.archiveClosed = true
	records := make([]*fileArchive, 0, len(s.archives))
	for _, record := range s.archives {
		records = append(records, record)
	}
	s.archives = nil
	if s.archiveSweepStop != nil {
		close(s.archiveSweepStop)
		s.archiveSweepStop = nil
	}
	root := s.archiveRoot
	s.archiveRoot = ""
	s.archiveMu.Unlock()
	for _, record := range records {
		record.mu.Lock()
		cancel := record.cancel
		record.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	s.archiveWG.Wait()
	s.transferMu.Lock()
	s.transferClosed = true
	for _, job := range s.transfers {
		job.cancel()
	}
	if s.transferSweepStop != nil {
		close(s.transferSweepStop)
		s.transferSweepStop = nil
	}
	s.transfers = nil
	s.transferMu.Unlock()
	s.transferWG.Wait()
	for _, record := range records {
		record.mu.Lock()
		dir := record.dir
		record.mu.Unlock()
		if dir != "" {
			os.RemoveAll(dir)
		}
	}
	if root != "" {
		os.RemoveAll(root)
	}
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
