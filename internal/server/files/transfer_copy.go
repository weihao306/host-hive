// 本文件执行复制与移动：逐项处理作业队列、生成不冲突的名称、递归复制条目和跨挂载点处理。
package files

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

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
