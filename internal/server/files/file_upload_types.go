package files

// 上传会话的数据结构和 API 负载。
import (
	"hash"
	"os"
	"path/filepath"
	"strings"
	"time"

	"host-hive/pkg/types"
)

const uploadLifetime = 30 * time.Minute

type fileUpload struct {
	nodeID, path, name, temp, policy string
	root                             *os.Root
	file                             *os.File
	size, offset                     int64
	modified                         time.Time
	mode                             os.FileMode
	uid, gid                         int
	digest                           hash.Hash
	timer                            *time.Timer
	expiresAt                        time.Time
	result                           *FileUploadResult
}

type FileUploadInput struct {
	Path       string `json:"path"`
	Name       string `json:"name"`
	Size       int64  `json:"size"`
	Policy     string `json:"policy"`
	ModifiedMS int64  `json:"modified_ms"`
	Mode       string `json:"mode"`
	OwnerWWW   bool   `json:"owner_www"`
} // @name server.FileUploadInput

type FileUploadResult struct {
	ID        string `json:"id"`
	Offset    int64  `json:"offset"`
	ChunkSize int    `json:"chunk_size"`
	Path      string `json:"path,omitempty"`
	Status    string `json:"status,omitempty"`
	SHA256    string `json:"sha256,omitempty"`
} // @name server.FileUploadResult

type FileDirectoryInput struct {
	Path string `json:"path"`
} // @name server.FileDirectoryInput

func (s *Handler) removeUpload(id string) {
	u := s.uploads[id]
	if u == nil {
		return
	}
	u.timer.Stop()
	if u.file != nil {
		u.file.Close()
	}
	if u.root != nil {
		u.root.Remove(u.temp)
		u.root.Close()
	}
	delete(s.uploads, id)
}

func (s *Handler) expireUpload(id string) {
	s.uploadMu.Lock()
	defer s.uploadMu.Unlock()
	u := s.uploads[id]
	if u == nil {
		return
	}
	// A callback may already be waiting for the lock when a request extends the deadline.
	if remaining := time.Until(u.expiresAt); remaining > 0 {
		u.timer.Reset(remaining)
		return
	}
	s.removeUpload(id)
}

func uploadIdentifier() string {
	id, err := newFileID()
	if err != nil {
		panic(err)
	}
	return id
}

func validUploadName(name string) bool {
	if name == "" || filepath.IsAbs(name) || strings.ContainsAny(name, "\\\x00") || len(name) > 4096 {
		return false
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func writableUploadPath(settings types.FileSettings, path string) bool {
	rule, ok := whitelistRule(settings.Whitelist, path)
	return settings.Enabled && ok && !rule.ReadOnly
}
