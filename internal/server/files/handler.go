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

const localNodeID = types.LocalNodeID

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

	// 打包与复制移动是目标节点内存里的后台作业，各用一份登记表；压缩包的临时根目录
	// 只属于打包，单独保存。登记表与清理循环在首次使用时创建。
	archives      *jobRegistry[fileArchive]
	archiveRootMu sync.Mutex
	archiveRoot   string
	transfers     *jobRegistry[fileTransferJob]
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
		archives:   newArchiveRegistry(), transfers: newTransferRegistry(),
	}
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
	records := s.archives.close()
	s.archiveRootMu.Lock()
	root := s.archiveRoot
	s.archiveRoot = ""
	s.archiveRootMu.Unlock()
	for _, record := range records {
		record.mu.Lock()
		cancel := record.cancel
		record.mu.Unlock()
		if cancel != nil {
			cancel()
		}
	}
	s.archives.wait()
	jobs := s.transfers.close()
	for _, job := range jobs {
		job.cancel()
	}
	s.transfers.wait()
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
