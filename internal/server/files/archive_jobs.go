// 本文件保存目录打包作业的登记表入口：作业状态流转、临时根目录、立即清理和按 ID 查找；
// 索引、周期扫描和生命周期由本包的 jobRegistry 提供。
package files

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

const (
	archiveStatusPacking   = "packing"
	archiveStatusReady     = "ready"
	archiveStatusCanceling = "canceling"
	archiveStatusCanceled  = "canceled"
	archiveStatusFailed    = "failed"

	// archiveTTL 是打包完成后可再次下载的有效期；过期后无论是否保留都会清理。
	archiveTTL = 10 * time.Minute

	// archiveSweepInterval 是后台清理过期压缩包的检查周期，避免保留的压缩包长期占用磁盘。
	archiveSweepInterval = time.Minute
)

var errAgentArchiveGone = errors.New("agent archive unavailable")

// fileArchive 是一次后台目录打包。临时压缩包位于隔离的临时目录，不写回源目录。
type fileArchive struct {
	mu        sync.Mutex
	id        string
	nodeID    string
	name      string
	source    string
	policy    [32]byte
	transfer  string // Agent stream holding this archive until release.
	format    string
	keep      bool
	status    string
	size      int64
	files     int
	dirs      int
	bytes     int64
	err       string
	dir       string
	file      string
	cancel    context.CancelFunc
	expiresAt time.Time
}

func (a *fileArchive) snapshot() types.FileArchive {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := types.FileArchive{
		ID: a.id, Name: a.name, Source: a.source, Format: a.format,
		Keep: a.keep, Status: a.status, Size: a.size,
		Files: a.files, Dirs: a.dirs, ReadBytes: a.bytes, Error: a.err,
	}
	if !a.expiresAt.IsZero() {
		out.ExpiresAt = a.expiresAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (a *fileArchive) setPaths(dir, file string) {
	a.mu.Lock()
	a.dir, a.file = dir, file
	a.mu.Unlock()
}

func (a *fileArchive) setProgress(progress fileops.ArchiveProgress) {
	a.mu.Lock()
	a.files, a.dirs, a.bytes = progress.Files, progress.Dirs, progress.Bytes
	a.mu.Unlock()
}

func (a *fileArchive) finishReady(size int64, expiresAt time.Time) {
	a.mu.Lock()
	a.status = archiveStatusReady
	a.size = size
	a.expiresAt = expiresAt
	a.mu.Unlock()
}

func (a *fileArchive) finishFailed(message string) {
	a.mu.Lock()
	a.status = archiveStatusFailed
	a.err = message
	a.mu.Unlock()
}

func (a *fileArchive) finishCanceled() {
	a.mu.Lock()
	a.status = archiveStatusCanceled
	a.mu.Unlock()
}

// newArchiveRegistry 创建压缩包作业登记表：已就绪且超过保留期的记录在每次扫描时删除，
// 正被 Agent 下载（transfer 非空）的记录跳过；删除时移除该记录的临时目录。
func newArchiveRegistry() *jobRegistry[fileArchive] {
	return newJobRegistry[fileArchive](archiveSweepInterval, 0, func(record *fileArchive, now time.Time) bool {
		record.mu.Lock()
		defer record.mu.Unlock()
		return record.transfer == "" && record.expired(now)
	}, func(record *fileArchive) {
		record.mu.Lock()
		dir := record.dir
		record.mu.Unlock()
		if dir != "" {
			os.RemoveAll(dir)
		}
	})
}

// ensureArchiveRoot 初始化压缩包登记表和临时根目录。
func (s *Handler) ensureArchiveRoot() error {
	if err := s.archives.ensure(); err != nil {
		return err
	}
	s.archiveRootMu.Lock()
	defer s.archiveRootMu.Unlock()
	if s.archiveRoot == "" {
		root, err := os.MkdirTemp("", fileops.ArchiveScratchPrefix)
		if err != nil {
			return err
		}
		s.archiveRoot = root
	}
	return nil
}

// sweepArchives 立即执行一次过期清理，测试和手动入口用它验证当前状态。
func (s *Handler) sweepArchives() {
	s.archives.sweep(time.Now())
}

// refreshArchiveRoot 在当前临时根目录丢失时重建；已有其他根目录时直接返回。
func (s *Handler) refreshArchiveRoot(root string) string {
	s.archiveRootMu.Lock()
	defer s.archiveRootMu.Unlock()
	if s.archiveRoot != root {
		return s.archiveRoot
	}
	rebuilt, err := os.MkdirTemp("", fileops.ArchiveScratchPrefix)
	if err != nil {
		return ""
	}
	s.archiveRoot = rebuilt
	return rebuilt
}

// archiveByID 读取仍在有效期内的压缩包记录；过期记录立即清理。
func (s *Handler) archiveByID(nodeID, id string) *fileArchive {
	record := s.findArchive(nodeID, id)
	if record == nil {
		return nil
	}
	record.mu.Lock()
	expired := record.expired(time.Now())
	active := record.transfer != ""
	record.mu.Unlock()
	if expired {
		if !active {
			s.removeArchive(record)
		}
		return nil
	}
	return record
}

// expired requires record.mu.
func (a *fileArchive) expired(now time.Time) bool {
	return a.status == archiveStatusReady && !a.expiresAt.IsZero() && !now.Before(a.expiresAt)
}

func (s *Handler) findArchive(nodeID, id string) *fileArchive {
	if id == "" {
		return nil
	}
	record := s.archives.get(id)
	if record == nil || record.nodeID != nodeID {
		return nil
	}
	return record
}

func (s *Handler) removeArchive(record *fileArchive) {
	s.archives.remove(record.id, record)
}
