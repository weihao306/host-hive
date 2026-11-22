package files

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"

	"host-hive/internal/server/httpguard"
	"host-hive/pkg/types"
)

// parseFilePermissionsMode validates the optional mode of a permissions
// request. Unlike creation defaults, an empty value means no change.
func parseFilePermissionsMode(raw string) (os.FileMode, bool, error) {
	if raw == "" {
		return 0, false, nil
	}
	mode, err := parseOctalFileMode(raw)
	if err != nil {
		return 0, false, err
	}
	return mode, true, nil
}

// resolveFileAccountID resolves a user name or numeric UID, or a group name or
// numeric GID, on the executing host. Numeric values apply without an account
// entry; unknown names follow the existing file mutation error wording.
func resolveFileAccountID(raw string, group bool) (int, error) {
	if id, ok := numericAccountID(raw); ok {
		return id, nil
	}
	if group {
		account, err := user.LookupGroup(raw)
		if err != nil {
			return -1, fmt.Errorf("节点上不存在用户组 %s", raw)
		}
		id, err := strconv.Atoi(account.Gid)
		if err != nil {
			return -1, errors.New("用户组 ID 无效")
		}
		return id, nil
	}
	account, err := user.Lookup(raw)
	if err != nil {
		return -1, fmt.Errorf("节点上不存在用户 %s", raw)
	}
	id, err := strconv.Atoi(account.Uid)
	if err != nil {
		return -1, errors.New("用户 ID 无效")
	}
	return id, nil
}

// permissionsWalkDenial carries the first out-of-policy directory found while
// validating a recursive permissions request; nothing is applied yet.
type permissionsWalkDenial struct {
	visible string
}

func (d permissionsWalkDenial) Error() string { return d.visible }

// applyEntryPermissions applies the requested mode and ownership changes to
// one entry. It reports whether any change landed before an error so callers
// can state how many entries are already modified.
func applyEntryPermissions(root *os.Root, name string, mode os.FileMode, hasMode bool, uid, gid int, account bool) (bool, error) {
	changed := false
	if hasMode {
		if err := root.Chmod(name, mode); err != nil {
			return changed, err
		}
		changed = true
	}
	if account {
		if err := root.Chown(name, uid, gid); err != nil {
			return changed, err
		}
		changed = true
	}
	return changed, nil
}

// UpdateFilePermissions changes the octal mode and the owner or group of one
// regular file or directory on the local or an Agent node. Empty fields are
// left unchanged. A directory may apply the same values to every subdirectory
// level without touching its files and without following symbolic links; the
// whole tree is validated before the first change, but applied changes are
// never rolled back after a later failure.
// @Summary 修改文件权限与属主
// @Description 在本机或 Agent 节点上修改普通文件或目录的八进制权限（0000–0777 三或四位）和属主/组（用户名或数字 ID）；空字段表示不修改，至少提供一项。目录可设 recursive 将同一组修改应用到各级子目录：不修改其中的文件，也不跟随软链接，校验失败时不做任何修改。应用过程中失败即停止，已应用的修改不会回滚。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FilePermissionsInput true "权限与属主参数"
// @Success 200 {object} types.FilePermissionsResult "应用后的条目元数据"
// @Failure 400 {object} apiError "请求、路径、权限、属主或递归参数无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin、白名单、只读路径或文件系统权限拒绝"
// @Failure 404 {object} apiError "节点或目标路径不存在；旧版 Agent 未注册该路由时也返回 404"
// @Failure 500 {object} apiError "应用过程中发生文件系统错误；已应用项不会回滚"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files/permissions [put]
func (s *Handler) UpdateFilePermissions(c *gin.Context) {
	if !httpguard.SameOrigin(c) {
		c.JSON(http.StatusForbidden, gin.H{"error": "request origin rejected"})
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var input types.FilePermissionsInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	rawPath := strings.TrimSpace(input.Path)
	if rawPath == "" || strings.ContainsRune(rawPath, 0) || !filepath.IsAbs(rawPath) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "路径必须是合法的绝对路径"})
		return
	}
	targetVisible := filepath.Clean(rawPath)
	if targetVisible == "/" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "不能修改根目录的权限"})
		return
	}
	if input.Mode == "" && strings.TrimSpace(input.Owner) == "" && strings.TrimSpace(input.Group) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "没有需要修改的项"})
		return
	}
	mode, hasMode, err := parseFilePermissionsMode(input.Mode)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	uid, gid := -1, -1
	accountProvided := false
	if owner := strings.TrimSpace(input.Owner); owner != "" {
		uid, err = resolveFileAccountID(owner, false)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		accountProvided = true
	}
	if group := strings.TrimSpace(input.Group); group != "" {
		gid, err = resolveFileAccountID(group, true)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		accountProvided = true
	}
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取文件设置"})
		return
	}
	// chmod and chown do not require write access to the parent directory,
	// so the parent is resolved without the writable mutation checks.
	parent, err := resolveFileAccess(settings, filepath.Dir(targetVisible))
	if err != nil {
		writeFileAccessError(c, err)
		return
	}
	name := filepath.Base(targetVisible)
	targetReal := filepath.Join(parent.RealPath, name)
	if !writableMutationPath(settings, targetVisible, targetReal) {
		c.JSON(http.StatusForbidden, gin.H{"error": "目标路径为只读或不在可写白名单内"})
		return
	}
	root, err := os.OpenRoot(parent.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	defer root.Close()
	info, err := root.Lstat(name)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if info.Mode()&os.ModeSymlink != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "软链接不支持修改权限与属主"})
		return
	}
	if !info.IsDir() && !info.Mode().IsRegular() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅支持普通文件和目录"})
		return
	}
	if input.Recursive && !info.IsDir() {
		c.JSON(http.StatusBadRequest, gin.H{"error": "仅目录支持递归应用到子目录"})
		return
	}
	var subDirs []string
	if input.Recursive {
		// WalkDir uses Lstat semantics: linked directories are skipped, never
		// entered, so the request cannot modify anything outside the tree.
		walkErr := filepath.WalkDir(targetReal, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == targetReal || !entry.IsDir() {
				return nil
			}
			relative, relErr := filepath.Rel(targetReal, path)
			if relErr != nil {
				return relErr
			}
			visible := filepath.Join(targetVisible, relative)
			if !writableMutationPath(settings, visible, filepath.Join(targetReal, relative)) {
				return permissionsWalkDenial{visible: visible}
			}
			subDirs = append(subDirs, relative)
			return nil
		})
		var denial permissionsWalkDenial
		if errors.As(walkErr, &denial) {
			c.JSON(http.StatusForbidden, gin.H{"error": "递归子目录 " + denial.visible + " 为只读或不在可写白名单内"})
			return
		}
		if walkErr != nil {
			writeFileAccessFSError(c, walkErr)
			return
		}
	}
	applied := 0
	fail := func(visible string, err error) {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, unix.EROFS), errors.Is(err, unix.EPERM), errors.Is(err, os.ErrPermission):
			status = http.StatusForbidden
		case errors.Is(err, os.ErrNotExist):
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{
			"error": fmt.Sprintf("无法修改 %s 的权限或属主：%v；已应用的 %d 项不会回滚", visible, err, applied),
			"failed_path": visible,
			"applied":     applied,
		})
	}
	changed, err := applyEntryPermissions(root, name, mode, hasMode, uid, gid, accountProvided)
	if err != nil {
		if changed {
			applied = 1
		}
		fail(targetVisible, err)
		return
	}
	applied++
	if input.Recursive {
		targetRoot, err := os.OpenRoot(targetReal)
		if err != nil {
			fail(targetVisible, err)
			return
		}
		defer targetRoot.Close()
		for _, relative := range subDirs {
			changed, err := applyEntryPermissions(targetRoot, relative, mode, hasMode, uid, gid, accountProvided)
			if err != nil {
				if changed {
					applied++
				}
				fail(filepath.Join(targetVisible, relative), err)
				return
			}
			applied++
		}
	}
	entry, err := mutationEntry(parent, name)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	result := types.FilePermissionsResult{Entry: entry}
	if input.Recursive {
		result.AppliedDirs = 1 + len(subDirs)
	}
	c.JSON(http.StatusOK, result)
}
