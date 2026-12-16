// 本文件在发起作业前检查来源条目：递归条目数与字节数、挂载点、目标冲突、敏感路径，以及 Agent 节点需要补充的预检信息。
package files

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"

	"host-hive/internal/server/respond"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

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
		respond.Error(c, 400, "action 只能是 copy 或 move")
		return nil, types.FileTransferPreview{}, false
	}
	conflict := strings.TrimSpace(input.Conflict)
	if conflict == "" {
		conflict = "keep_both"
	}
	if conflict != "keep_both" && conflict != "skip" && conflict != "overwrite" {
		respond.Error(c, 400, "同名处理方式无效")
		return nil, types.FileTransferPreview{}, false
	}
	paths, err := normalizeTransferPaths(input.Paths)
	if err != nil {
		respond.Error(c, 400, err.Error())
		return nil, types.FileTransferPreview{}, false
	}
	settings, err := s.fileSettingsFor(c, nodeID)
	if err != nil {
		respond.Error(c, 500, "无法读取文件设置")
		return nil, types.FileTransferPreview{}, false
	}
	dest, err := resolveFileAccess(settings, strings.TrimSpace(input.Destination))
	if err != nil {
		writeFileAccessError(c, err)
		return nil, types.FileTransferPreview{}, false
	}
	if !writableMutationPath(settings, dest.Path, dest.RealPath) {
		respond.Error(c, 403, "目标目录为只读或不在可写白名单内")
		return nil, types.FileTransferPreview{}, false
	}
	destInfo, err := os.Stat(dest.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return nil, types.FileTransferPreview{}, false
	}
	if !destInfo.IsDir() {
		respond.Error(c, 400, "目标路径不是目录")
		return nil, types.FileTransferPreview{}, false
	}
	if destInfo.Mode().Perm()&0o222 == 0 {
		respond.Error(c, 403, "目标目录不可写")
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
			respond.Error(c, 403, "移动来源为只读或不在可写白名单内")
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
			respond.Error(c, 400, "目标目录不能是来源自身或其子目录")
			return nil, types.FileTransferPreview{}, false
		}
		if info.Type == "dir" && (action == "move" && fileDeleteContainsReadOnlyRule(settings, path, real) || fileDeleteContainsReadOnlyRule(settings, filepath.Join(dest.Path, name), filepath.Join(dest.RealPath, name))) {
			respond.Error(c, 403, "目录包含只读白名单路径")
			return nil, types.FileTransferPreview{}, false
		}
		entryCount, size, err := inspectTransferTree(real, remainingEntries)
		if err != nil {
			respond.Error(c, 400, err.Error())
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
			respond.Error(c, 500, "无法检查挂载点")
			return nil, types.FileTransferPreview{}, false
		}
		cross := devSource != devDest
		if conflict == "overwrite" && exists && (info.Type != "file" || !targetInfo.Mode().IsRegular()) {
			respond.Error(c, 400, "覆盖仅支持普通文件，同名目录不合并")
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
