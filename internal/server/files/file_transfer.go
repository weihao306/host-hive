package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"

	"host-hive/internal/server/httpguard"
	fileops "host-hive/internal/system/files"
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

func normalizeTransferPaths(paths []string) ([]string, error) {
	return normalizeFileDeletePaths(paths)
}

func transferSpecialError(path string) error {
	return fmt.Errorf("不支持特殊文件：%s", path)
}

func inspectTransferTree(path string, maxRemaining int64) (entries, bytes int64, err error) {
	if maxRemaining < 1 {
		return 0, 0, errors.New("递归条目超过单批 20 万上限")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return
	}
	count := func(info os.FileInfo) error {
		if info.Mode()&os.ModeSymlink != 0 || info.Mode().IsRegular() || info.IsDir() {
			return nil
		}
		return transferSpecialError(path)
	}
	if err = count(info); err != nil {
		return
	}
	entries = 1
	if info.Mode().IsRegular() {
		bytes = info.Size()
	}
	if !info.IsDir() {
		return
	}
	err = filepath.WalkDir(path, func(current string, item os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if current == path {
			return nil
		}
		entries++
		if entries > maxRemaining {
			return errors.New("目录递归条目达到 20 万上限")
		}
		info, statErr := item.Info()
		if item.Type()&os.ModeSymlink != 0 {
			info, statErr = os.Lstat(current)
		}
		if statErr != nil {
			return statErr
		}
		if err := count(info); err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			bytes += info.Size()
		}
		return nil
	})
	return
}

func transferDevice(path string) (uint64, error) {
	var stat unix.Stat_t
	if err := unix.Stat(path, &stat); err != nil {
		return 0, err
	}
	return uint64(stat.Dev), nil
}

func (s *Handler) prepareFileTransfer(c *gin.Context, nodeID string, input types.FileTransferInput) ([]transferTarget, types.FileTransferPreview, bool) {
	action := strings.ToLower(strings.TrimSpace(input.Action))
	if action != "copy" && action != "move" {
		c.JSON(400, gin.H{"error": "action 只能是 copy 或 move"})
		return nil, types.FileTransferPreview{}, false
	}
	conflict := strings.TrimSpace(input.Conflict)
	if conflict == "" {
		conflict = "keep_both"
	}
	if conflict != "keep_both" && conflict != "skip" && conflict != "overwrite" {
		c.JSON(400, gin.H{"error": "同名处理方式无效"})
		return nil, types.FileTransferPreview{}, false
	}
	paths, err := normalizeTransferPaths(input.Paths)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return nil, types.FileTransferPreview{}, false
	}
	settings, err := s.fileSettingsFor(c, nodeID)
	if err != nil {
		c.JSON(500, gin.H{"error": "无法读取文件设置"})
		return nil, types.FileTransferPreview{}, false
	}
	dest, err := resolveFileAccess(settings, strings.TrimSpace(input.Destination))
	if err != nil {
		writeFileAccessError(c, err)
		return nil, types.FileTransferPreview{}, false
	}
	if !writableMutationPath(settings, dest.Path, dest.RealPath) {
		c.JSON(403, gin.H{"error": "目标目录为只读或不在可写白名单内"})
		return nil, types.FileTransferPreview{}, false
	}
	destInfo, err := os.Stat(dest.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return nil, types.FileTransferPreview{}, false
	}
	if !destInfo.IsDir() {
		c.JSON(400, gin.H{"error": "目标路径不是目录"})
		return nil, types.FileTransferPreview{}, false
	}
	if destInfo.Mode().Perm()&0o222 == 0 {
		c.JSON(403, gin.H{"error": "目标目录不可写"})
		return nil, types.FileTransferPreview{}, false
	}
	preview := types.FileTransferPreview{Items: make([]types.FileTransferItem, 0, len(paths)), AffectedWebsites: make([]types.FileReference, 0), AffectedCertificates: make([]types.FileReference, 0)}
	targets := make([]transferTarget, 0, len(paths))
	remainingEntries := int64(maxFileTransferEntries)
	for _, path := range paths {
		parentPath := filepath.Dir(path)
		var parent fileAccess
		if action == "move" {
			var ok bool
			parent, _, ok = s.mutationParent(c, nodeID, parentPath)
			if !ok {
				return nil, types.FileTransferPreview{}, false
			}
		} else {
			parent, err = resolveFileAccess(settings, parentPath)
			if err != nil {
				writeFileAccessError(c, err)
				return nil, types.FileTransferPreview{}, false
			}
		}
		name := filepath.Base(path)
		real := filepath.Join(parent.RealPath, name)
		if action == "move" && !writableMutationPath(settings, path, real) {
			c.JSON(403, gin.H{"error": "移动来源为只读或不在可写白名单内"})
			return nil, types.FileTransferPreview{}, false
		}
		info, err := fileops.ReadFileEntry(real)
		if err != nil {
			writeFileAccessFSError(c, err)
			return nil, types.FileTransferPreview{}, false
		}
		entry := fileEntryFromInfo(info, false)
		entry.Path = path
		if fileops.PathWithin(dest.Path, path) || fileops.PathWithin(dest.RealPath, real) {
			c.JSON(400, gin.H{"error": "目标目录不能是来源自身或其子目录"})
			return nil, types.FileTransferPreview{}, false
		}
		if info.Type == "dir" && (action == "move" && fileDeleteContainsReadOnlyRule(settings, path, real) || fileDeleteContainsReadOnlyRule(settings, filepath.Join(dest.Path, name), filepath.Join(dest.RealPath, name))) {
			c.JSON(403, gin.H{"error": "目录包含只读白名单路径"})
			return nil, types.FileTransferPreview{}, false
		}
		entryCount, size, err := inspectTransferTree(real, remainingEntries)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return nil, types.FileTransferPreview{}, false
		}
		remainingEntries -= entryCount
		targetInfo, targetErr := os.Lstat(filepath.Join(dest.RealPath, name))
		exists := targetErr == nil
		if targetErr != nil && !errors.Is(targetErr, os.ErrNotExist) {
			writeFileAccessFSError(c, targetErr)
			return nil, types.FileTransferPreview{}, false
		}
		devSource, sourceErr := transferDevice(filepath.Dir(real))
		devDest, destErr := transferDevice(dest.RealPath)
		if sourceErr != nil || destErr != nil {
			c.JSON(500, gin.H{"error": "无法检查挂载点"})
			return nil, types.FileTransferPreview{}, false
		}
		cross := devSource != devDest
		if conflict == "overwrite" && exists && (info.Type != "file" || !targetInfo.Mode().IsRegular()) {
			c.JSON(400, gin.H{"error": "覆盖仅支持普通文件，同名目录不合并"})
			return nil, types.FileTransferPreview{}, false
		}
		reasons := fileDeleteSystemReasons(path, real)
		if action == "copy" {
			reasons = fileDeleteSystemReasons(dest.Path, dest.RealPath)
		} else {
			reasons = fileDeleteSystemReasons(path, real, dest.Path, dest.RealPath)
		}
		preview.RequiresConfirmation = preview.RequiresConfirmation || len(reasons) > 0
		preview.CrossMount = preview.CrossMount || action == "move" && cross
		preview.Items = append(preview.Items, types.FileTransferItem{FileEntry: entry, Sensitive: len(reasons) > 0, SensitiveReasons: reasons, CrossMount: cross, TargetExists: exists, EntryCount: entryCount, TotalSize: size})
		targets = append(targets, transferTarget{path: path, name: name, parent: parent, real: real, entry: entry, crossMount: cross, entries: entryCount, bytes: size, destination: dest})
	}
	if action == "move" {
		preview.AffectedWebsites, preview.AffectedCertificates = s.fileDeleteReferences(c.Request.Context(), nodeID, paths)
	}
	return targets, preview, true
}

func remoteFileTransferNeedsConfirmation(input types.FileTransferInput) bool {
	paths, err := normalizeTransferPaths(input.Paths)
	if err != nil {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(input.Action), "copy") {
		paths = nil
	}
	paths = append(paths, filepath.Clean(strings.TrimSpace(input.Destination)))
	for _, path := range paths {
		if len(fileDeleteSystemReasons(path)) > 0 {
			return true
		}
	}
	return false
}

func (s *Handler) enrichRemoteFileTransferResponse(ctx context.Context, nodeID, route string, data []byte, response *types.FileChannelResponse) {
	var input types.FileTransferInput
	var status types.FileTransfer
	if strings.HasSuffix(route, "/preflight") {
		if json.Unmarshal(data, &input) != nil || !strings.EqualFold(strings.TrimSpace(input.Action), "move") {
			return
		}
		paths, err := normalizeTransferPaths(input.Paths)
		if err != nil {
			return
		}
		websites, certificates := s.fileDeleteReferences(ctx, nodeID, paths)
		var preview types.FileTransferPreview
		if json.Unmarshal(response.Data, &preview) != nil {
			return
		}
		preview.AffectedWebsites = mergeFileReferences(preview.AffectedWebsites, websites)
		preview.AffectedCertificates = mergeFileReferences(preview.AffectedCertificates, certificates)
		if encoded, e := json.Marshal(preview); e == nil {
			response.Data = encoded
		}
		return
	}
	if json.Unmarshal(response.Data, &status) != nil || status.Action != "move" {
		return
	}
	paths := append(append([]string(nil), status.Completed...), status.Remaining...)
	websites, certificates := s.fileDeleteReferences(ctx, nodeID, paths)
	status.AffectedWebsites = mergeFileReferences(status.AffectedWebsites, websites)
	status.AffectedCertificates = mergeFileReferences(status.AffectedCertificates, certificates)
	if encoded, e := json.Marshal(status); e == nil {
		response.Data = encoded
	}
}

func bindFileTransfer(c *gin.Context) (types.FileTransferInput, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var input types.FileTransferInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(400, gin.H{"error": "请求格式无效或超过 64 KiB 上限"})
		return input, false
	}
	input.Action = strings.ToLower(strings.TrimSpace(input.Action))
	input.Conflict = strings.TrimSpace(input.Conflict)
	input.Destination = strings.TrimSpace(input.Destination)
	return input, true
}

// PreviewFileTransfer validates source paths, the destination and mount boundaries without changing files.
// @Summary 预检文件复制或移动
// @Description 校验最多 64 个来源和目标目录，扫描目录最多 20 万项并返回同名目标、递归大小、跨挂载点与敏感目录提示。移动返回网站和证书旧路径引用；不修改文件。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileTransferInput true "复制/移动预检参数"
// @Success 200 {object} types.FileTransferPreview "预检结果"
// @Failure 400 {object} apiError "参数或路径无效"
// @Failure 403 {object} apiError "Origin、白名单或只读路径拒绝"
// @Failure 404 {object} apiError "节点或来源不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 操作超时"
// @Router /api/nodes/{id}/files/transfers/preflight [post]
func (s *Handler) PreviewFileTransfer(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(403, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := bindFileTransfer(c)
	if !ok {
		return
	}
	_, preview, ok := s.prepareFileTransfer(c, node.ID, input)
	if !ok {
		return
	}
	c.JSON(200, preview)
}

// TransferFiles starts a node-local background copy or move job and returns real counters for polling.
// @Summary 开始文件复制或移动
// @Description 在本机或 Agent 节点按请求顺序执行最多 64 项复制/移动，失败即停止且不回滚。复制保留隐藏项、空目录和符号链接自身；覆盖仅支持普通文件。跨挂载点移动采用复制后删除，Agent 轮询结果不明时不得自动重试。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileTransferInput true "复制/移动参数"
// @Success 202 {object} types.FileTransfer "已开始的转移作业"
// @Failure 400 {object} apiError "参数无效或敏感路径未确认"
// @Failure 403 {object} apiError "Origin、白名单或只读路径拒绝"
// @Failure 404 {object} apiError "节点或来源不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 操作超时"
// @Router /api/nodes/{id}/files/transfers [post]
func (s *Handler) TransferFiles(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(403, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := bindFileTransfer(c)
	if !ok {
		return
	}
	targets, preview, ok := s.prepareFileTransfer(c, node.ID, input)
	if !ok {
		return
	}
	if preview.RequiresConfirmation && input.Confirm != map[string]string{"copy": fileTransferConfirmCopy, "move": fileTransferConfirmMove}[input.Action] {
		c.JSON(400, gin.H{"error": "包含敏感路径，请输入对应的大写 COPY 或 MOVE 完成二次确认"})
		return
	}
	if preview.CrossMount && input.Action == "move" && !input.CrossMount {
		c.JSON(400, gin.H{"error": "跨挂载点移动需确认复制后删除，请重新预检"})
		return
	}
	if err := s.ensureTransfers(); err != nil {
		c.JSON(503, gin.H{"error": "文件服务已关闭"})
		return
	}
	id, err := newArchiveID()
	if err != nil {
		c.JSON(500, gin.H{"error": "无法创建转移作业"})
		return
	}
	entriesTotal := int64(0)
	for _, target := range targets {
		if input.Action == "move" && !target.crossMount {
			entriesTotal++
		} else {
			entriesTotal += target.entries
		}
	}
	websites, certificates := preview.AffectedWebsites, preview.AffectedCertificates
	ctx, cancel := context.WithCancel(context.Background())
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		cancel()
		c.JSON(500, gin.H{"error": "无法读取文件设置"})
		return
	}
	job := &fileTransferJob{state: types.FileTransfer{ID: id, NodeID: node.ID, Action: input.Action, Destination: filepath.Clean(input.Destination), Conflict: input.Conflict, Status: "running", Total: len(targets), Completed: []string{}, Skipped: []string{}, Remaining: append([]string(nil), normalizeTransferPathsMust(input.Paths)...), EntriesTotal: entriesTotal, AffectedWebsites: websites, AffectedCertificates: certificates}, targets: targets, ctx: ctx, cancel: cancel, settings: settings}
	if job.state.Conflict == "" {
		job.state.Conflict = "keep_both"
	}
	s.transferMu.Lock()
	if s.transferClosed {
		s.transferMu.Unlock()
		cancel()
		c.JSON(503, gin.H{"error": "文件服务已关闭"})
		return
	}
	if len(s.transfers) >= maxFileTransferJobs {
		s.transferMu.Unlock()
		cancel()
		c.JSON(http.StatusTooManyRequests, gin.H{"error": "复制与移动作业数量已达上限，请稍后再试"})
		return
	}
	s.transfers[id] = job
	s.transferWG.Add(1)
	s.transferMu.Unlock()
	go func() { defer s.transferWG.Done(); defer cancel(); s.runFileTransfer(job, input) }()
	c.JSON(http.StatusAccepted, job.snapshot())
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

func (s *Handler) runFileTransfer(job *fileTransferJob, input types.FileTransferInput) {
	for index, target := range job.targets {
		if job.ctx.Err() != nil {
			s.failTransfer(job, target.path, "操作中断", index)
			return
		}
		settings := job.settings
		if s.store != nil && job.state.NodeID == localNodeID {
			latest, err := s.store.GetFileSetting(job.ctx, job.state.NodeID)
			if err != nil {
				s.failTransfer(job, target.path, "无法重新读取文件设置", index)
				return
			}
			if latest.UpdatedAt != "" {
				settings = latest
			}
		}
		parent, err := resolveFileAccess(settings, filepath.Dir(target.path))
		if err != nil || parent.RealPath != target.parent.RealPath || input.Action == "move" && (!writableMutationPath(settings, parent.Path, parent.RealPath) || !writableMutationPath(settings, target.path, target.real) || fileDeleteContainsReadOnlyRule(settings, target.path, target.real)) {
			s.failTransfer(job, target.path, "来源路径或权限已改变", index)
			return
		}
		destAccess, err := resolveFileAccess(settings, input.Destination)
		if err != nil || !writableMutationPath(job.settings, destAccess.Path, destAccess.RealPath) {
			s.failTransfer(job, target.path, "目标目录已不可访问", index)
			return
		}
		if destAccess.RealPath != target.destination.RealPath || fileops.PathWithin(destAccess.RealPath, target.real) {
			s.failTransfer(job, target.path, "目标路径已改变，请重新预检", index)
			return
		}
		name, skipped, err := transferConflictName(destAccess.RealPath, target.name, input.Conflict, target.real)
		if err != nil {
			s.failTransfer(job, target.path, err.Error(), index)
			return
		}
		if skipped {
			job.mu.Lock()
			job.state.Skipped = append(job.state.Skipped, target.path)
			if input.Action == "move" && !target.crossMount {
				job.state.EntriesTotal--
			} else {
				job.state.EntriesTotal -= target.entries
			}
			job.state.Remaining = job.state.Remaining[1:]
			job.mu.Unlock()
			continue
		}
		destination := filepath.Join(destAccess.RealPath, name)
		visibleDestination := filepath.Join(destAccess.Path, name)
		if !writableMutationPath(settings, visibleDestination, destination) || fileDeleteContainsReadOnlyRule(settings, visibleDestination, destination) || destination == target.real {
			s.failTransfer(job, target.path, "目标条目只读或与来源相同", index)
			return
		}
		if input.Action == "move" && !target.crossMount {
			err = transferRename(target.parent.RealPath, target.name, destAccess.RealPath, name, input.Conflict)
			if err == nil {
				job.mu.Lock()
				job.state.EntriesDone++
				job.state.Completed = append(job.state.Completed, target.path)
				job.state.Remaining = job.state.Remaining[1:]
				job.mu.Unlock()
				continue
			}
			s.failTransfer(job, target.path, fileDeleteFailureMessage(err), index)
			return
		}
		progress := func(entries, bytes int64) {
			job.mu.Lock()
			job.state.EntriesDone += entries
			job.state.Bytes += bytes
			job.mu.Unlock()
		}
		err = copyTransferEntry(job.ctx, target.real, destination, input.Conflict == "overwrite", progress)
		if err != nil {
			s.failTransfer(job, target.path, fileDeleteFailureMessage(err), index)
			return
		}
		if input.Action == "move" {
			parentRoot, openErr := os.OpenRoot(target.parent.RealPath)
			if openErr == nil {
				openErr = parentRoot.RemoveAll(target.name)
				_ = parentRoot.Close()
			}
			if openErr != nil {
				job.mu.Lock()
				job.state.Warning = "已复制成功，但源条目未完整删除：" + openErr.Error()
				job.mu.Unlock()
				s.failTransfer(job, target.path, fileDeleteFailureMessage(openErr), index)
				return
			}
		}
		job.mu.Lock()
		job.state.Completed = append(job.state.Completed, target.path)
		job.state.Remaining = job.state.Remaining[1:]
		job.mu.Unlock()
	}
	job.mu.Lock()
	job.state.Status = "done"
	job.expires = time.Now().Add(10 * time.Minute)
	job.mu.Unlock()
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

func transferConflictName(destination, name, policy, source string) (string, bool, error) {
	info, err := os.Lstat(filepath.Join(destination, name))
	if errors.Is(err, os.ErrNotExist) {
		return name, false, nil
	}
	if err != nil {
		return "", false, err
	}
	switch policy {
	case "skip":
		return name, true, nil
	case "overwrite":
		sourceInfo, sourceErr := os.Lstat(source)
		if sourceErr != nil {
			return "", false, sourceErr
		}
		if !sourceInfo.Mode().IsRegular() || !info.Mode().IsRegular() {
			return "", false, errors.New("覆盖仅支持普通文件，同名目录不合并")
		}
		return name, false, nil
	default:
		ext := filepath.Ext(name)
		stem := strings.TrimSuffix(name, ext)
		for n := 2; n < 100000; n++ {
			candidate := fmt.Sprintf("%s (%d)%s", stem, n, ext)
			if _, e := os.Lstat(filepath.Join(destination, candidate)); errors.Is(e, os.ErrNotExist) {
				return candidate, false, nil
			} else if e != nil {
				return "", false, e
			}
		}
		return "", false, errors.New("无法生成不冲突的目标名称")
	}
}

func transferRename(sourceParent, sourceName, destParent, destName, policy string) error {
	oldFD, err := unix.Open(sourceParent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(oldFD)
	newFD, err := unix.Open(destParent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(newFD)
	flags := uint(0)
	if policy != "overwrite" {
		flags = unix.RENAME_NOREPLACE
	}
	if err := unix.Renameat2(oldFD, sourceName, newFD, destName, flags); err != nil {
		return err
	}
	return nil
}

func copyTransferEntry(ctx context.Context, source, destination string, overwrite bool, progress func(int64, int64)) error {
	info, err := os.Lstat(source)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(source)
		if err != nil {
			return err
		}
		if err = os.Symlink(target, destination); err != nil {
			return err
		}
		progress(1, 0)
		return nil
	}
	if info.IsDir() {
		if err = os.Mkdir(destination, 0o700); err != nil {
			return err
		}
		entries, err := os.ReadDir(source)
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err := copyTransferEntry(ctx, filepath.Join(source, entry.Name()), filepath.Join(destination, entry.Name()), false, progress); err != nil {
				return err
			}
		}
		if err := os.Chmod(destination, info.Mode().Perm()); err != nil {
			return err
		}
		progress(1, 0)
		return nil
	}
	if !info.Mode().IsRegular() {
		return transferSpecialError(source)
	}
	fd, err := unix.Open(source, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	src := os.NewFile(uintptr(fd), source)
	defer src.Close()
	opened, err := src.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return errors.New("来源文件已改变")
	}
	tmp, err := os.CreateTemp(filepath.Dir(destination), ".host-hive-transfer-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(info.Mode().Perm()); err != nil {
		tmp.Close()
		return err
	}
	buf := make([]byte, 128*1024)
	for {
		if ctx.Err() != nil {
			tmp.Close()
			return ctx.Err()
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			w, writeErr := tmp.Write(buf[:n])
			progress(0, int64(w))
			if writeErr != nil {
				tmp.Close()
				return writeErr
			}
			if w != n {
				tmp.Close()
				return errors.New("写入目标文件不完整")
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			tmp.Close()
			return readErr
		}
	}
	if err = tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	flags := uint(unix.RENAME_NOREPLACE)
	if overwrite {
		flags = 0
	}
	if err = unix.Renameat2(unix.AT_FDCWD, tmpName, unix.AT_FDCWD, destination, flags); err != nil {
		return err
	}
	progress(1, 0)
	return nil
}

// GetFileTransfer returns the current node-local transfer status.
// @Summary 读取文件复制或移动状态
// @Description 返回后台复制/移动作业的真实已处理项、字节数与部分失败结果；完成后保留 10 分钟。Agent 操作结果不明时不可自动重试。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param transferID path string true "转移作业 ID"
// @Success 200 {object} types.FileTransfer "转移状态"
// @Failure 404 {object} apiError "节点或作业不存在或已过期"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 操作超时"
// @Router /api/nodes/{id}/files/transfers/{transferID} [get]
func (s *Handler) GetFileTransfer(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	job := s.transferByID(node.ID, c.Param("transferID"))
	if job == nil {
		c.JSON(404, gin.H{"error": "转移作业不存在或已过期"})
		return
	}
	c.JSON(200, job.snapshot())
}

func (s *Handler) transferByID(nodeID, id string) *fileTransferJob {
	s.transferMu.Lock()
	defer s.transferMu.Unlock()
	job := s.transfers[id]
	if job == nil || job.state.NodeID != nodeID {
		return nil
	}
	return job
}

func (s *Handler) ensureTransfers() error {
	s.transferMu.Lock()
	defer s.transferMu.Unlock()
	if s.transferClosed {
		return os.ErrClosed
	}
	if s.transfers == nil {
		s.transfers = make(map[string]*fileTransferJob)
	}
	if s.transferSweepStop == nil {
		s.transferSweepStop = make(chan struct{})
		s.transferWG.Add(1)
		go s.sweepTransfers(s.transferSweepStop)
	}
	return nil
}

func (s *Handler) sweepTransfers(stop <-chan struct{}) {
	defer s.transferWG.Done()
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-ticker.C:
			s.transferMu.Lock()
			for id, job := range s.transfers {
				job.mu.Lock()
				expired := job.state.Status != "running" && !job.expires.IsZero() && now.After(job.expires)
				job.mu.Unlock()
				if expired {
					delete(s.transfers, id)
				}
			}
			s.transferMu.Unlock()
		}
	}
}
