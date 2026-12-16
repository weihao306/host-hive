package files

// 文件创建与符号链接目标校验。
import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"host-hive/pkg/types"
)

// resolveMissingSymlinkPath resolves the deepest existing ancestor and appends
// missing components. This catches an existing ancestor link that escapes even
// when the requested final target is allowed to dangle.
func resolveMissingSymlinkPath(path string) (string, error) {
	current := filepath.Clean(path)
	var missing []string
	for {
		_, err := os.Lstat(current)
		if err == nil {
			resolved, err := filepath.EvalSymlinks(current)
			if err != nil {
				return "", err
			}
			for index := len(missing) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, missing[index])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return filepath.Clean(path), nil
		}
		missing = append(missing, filepath.Base(current))
		current = parent
	}
}

func validateSymlinkTarget(settings types.FileSettings, parent fileAccess, input types.FileCreateInput) (string, error) {
	raw := input.Target
	if raw == "" || strings.ContainsRune(raw, 0) {
		return "", errors.New("链接目标不能为空或包含 NUL 字节")
	}
	stored := raw
	if input.Relative && filepath.IsAbs(raw) {
		// Converting through a directory alias could point somewhere else in the
		// resolved parent. Keep absolute targets in that case instead of guessing.
		if parent.Path != parent.RealPath {
			return "", errors.New("通过符号链接目录创建时请直接使用相对目标或关闭相对路径转换")
		}
		relative, err := filepath.Rel(parent.Path, filepath.Clean(raw))
		if err != nil {
			return "", errors.New("无法转换相对链接目标")
		}
		stored = relative
	}
	visibleTarget := stored
	realTarget := stored
	if !filepath.IsAbs(stored) {
		visibleTarget = filepath.Join(parent.Path, stored)
		realTarget = filepath.Join(parent.RealPath, stored)
	}
	visibleTarget = filepath.Clean(visibleTarget)
	realTarget = filepath.Clean(realTarget)
	if _, ok := whitelistRule(settings.Whitelist, visibleTarget); !ok {
		return "", errFileTargetDenied
	}
	if _, ok := whitelistRule(settings.Whitelist, realTarget); !ok {
		return "", errFileTargetDenied
	}
	resolved, err := filepath.EvalSymlinks(realTarget)
	if errors.Is(err, os.ErrNotExist) {
		if !input.AllowDangling {
			return "", errFileTargetMissing
		}
		resolved, err = resolveMissingSymlinkPath(realTarget)
	}
	if err != nil {
		return "", err
	}
	if _, ok := whitelistRule(settings.Whitelist, resolved); !ok {
		return "", errFileTargetDenied
	}
	return stored, nil
}

func createDirectoryMutation(parent fileAccess, settings types.FileSettings, parts []string, mode os.FileMode, uid, gid int) error {
	current, err := os.OpenRoot(parent.RealPath)
	if err != nil {
		return err
	}
	defer func() { _ = current.Close() }()
	visible, real := parent.Path, parent.RealPath
	for index, part := range parts {
		visible = filepath.Join(visible, part)
		real = filepath.Join(real, part)
		if !writableMutationPath(settings, visible, real) {
			return errFilePathDenied
		}
		last := index == len(parts)-1
		info, statErr := current.Lstat(part)
		if !last {
			if errors.Is(statErr, os.ErrNotExist) {
				if err := current.Mkdir(part, mode); err != nil {
					return err
				}
				info, statErr = current.Lstat(part)
			}
			if statErr != nil {
				return statErr
			}
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return errFileNotDirectory
			}
			next, err := current.OpenRoot(part)
			if err != nil {
				return err
			}
			_ = current.Close()
			current = next
			continue
		}
		if statErr == nil {
			return os.ErrExist
		}
		if !errors.Is(statErr, os.ErrNotExist) {
			return statErr
		}
		if err := current.Mkdir(part, mode); err != nil {
			return err
		}
		if err := current.Chmod(part, mode); err != nil {
			_ = current.Remove(part)
			return err
		}
		if uid >= 0 {
			if err := current.Lchown(part, uid, gid); err != nil {
				_ = current.Remove(part)
				return err
			}
		}
	}
	return nil
}

func createRegularFileMutation(parent fileAccess, name string, mode os.FileMode, uid, gid int) error {
	root, err := os.OpenRoot(parent.RealPath)
	if err != nil {
		return err
	}
	defer root.Close()
	file, err := root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	cleanup := func() {
		_ = file.Close()
		_ = root.Remove(name)
	}
	if err := file.Chmod(mode); err != nil {
		cleanup()
		return err
	}
	if uid >= 0 {
		if err := file.Chown(uid, gid); err != nil {
			cleanup()
			return err
		}
	}
	if err := file.Close(); err != nil {
		_ = root.Remove(name)
		return err
	}
	return nil
}
