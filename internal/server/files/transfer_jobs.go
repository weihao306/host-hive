// 本文件保存复制与移动作业的内存登记表：作业记录与快照、过期判断和按 ID 查找；
// 索引、周期清理和生命周期由本包的 jobRegistry 提供。
package files

import (
	"context"
	"sync"
	"time"

	"host-hive/pkg/types"
)

const (
	maxFileTransferEntries  = 200000
	maxFileTransferJobs     = 64
	fileTransferConfirmCopy = "COPY"
	fileTransferConfirmMove = "MOVE"
)

type transferTarget struct {
	path, name     string
	parent         fileAccess
	real           string
	entry          types.FileEntry
	crossMount     bool
	entries, bytes int64
	destination    fileAccess
}

type fileTransferJob struct {
	mu       sync.Mutex
	state    types.FileTransfer
	targets  []transferTarget
	ctx      context.Context
	cancel   context.CancelFunc
	expires  time.Time
	settings types.FileSettings
}

func normalizeTransferPathsMust(paths []string) []string {
	normalized, _ := normalizeTransferPaths(paths)
	return normalized
}

func (j *fileTransferJob) snapshot() types.FileTransfer {
	j.mu.Lock()
	defer j.mu.Unlock()
	state := j.state
	state.Completed = append([]string{}, state.Completed...)
	state.Skipped = append([]string{}, state.Skipped...)
	state.Remaining = append([]string{}, state.Remaining...)
	return state
}

func (s *Handler) failTransfer(job *fileTransferJob, path, message string, index int) {
	job.mu.Lock()
	defer job.mu.Unlock()
	job.state.Status = "failed"
	job.state.FailedPath = path
	job.state.Error = message
	job.expires = time.Now().Add(10 * time.Minute)
	if len(job.state.Remaining) > 0 {
		job.state.Remaining = job.state.Remaining[1:]
	}
}

// newTransferRegistry 创建复制与移动作业登记表：已结束且超过保留期的作业在每次扫描时
// 移除，运行中的作业不删除；作业本身没有临时资源，移除时不动文件系统。
func newTransferRegistry() *jobRegistry[fileTransferJob] {
	return newJobRegistry[fileTransferJob](time.Minute, maxFileTransferJobs, func(job *fileTransferJob, now time.Time) bool {
		job.mu.Lock()
		defer job.mu.Unlock()
		return job.state.Status != "running" && !job.expires.IsZero() && now.After(job.expires)
	}, nil)
}

// ensureTransfers 初始化复制与移动登记表和清理循环。
func (s *Handler) ensureTransfers() error {
	return s.transfers.ensure()
}

func (s *Handler) transferByID(nodeID, id string) *fileTransferJob {
	job := s.transfers.get(id)
	if job == nil || job.state.NodeID != nodeID {
		return nil
	}
	return job
}
