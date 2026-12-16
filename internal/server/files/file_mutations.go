package files

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"golang.org/x/sys/unix"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	fileops "host-hive/internal/system/files"
	"host-hive/pkg/types"
)

const maxFileNameComponentBytes = 255

var (
	errFileTargetDenied  = errors.New("symbolic link target outside whitelist")
	errFileTargetMissing = errors.New("symbolic link target does not exist")
	errFileNotDirectory  = errors.New("path component is not a directory")
)

// validateFileName validates one name, or a relative multi-level directory name.
// Linux limits each component to 255 bytes; ordinary file operations never accept '/'.
func validateFileName(name string, nested bool) ([]string, error) {
	if name == "" || len(name) > 4096 || strings.ContainsRune(name, 0) || filepath.IsAbs(name) {
		return nil, errors.New("名称不能为空、为绝对路径或包含 NUL 字节")
	}
	if !nested && strings.ContainsRune(name, '/') {
		return nil, errors.New("普通名称不能包含 /")
	}
	parts := strings.Split(name, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, errors.New("名称中的路径段不能为空、. 或 ..")
		}
		if len(part) > maxFileNameComponentBytes {
			return nil, errors.New("名称的每个路径段不能超过 255 字节")
		}
	}
	return parts, nil
}

func parseFileMutationMode(kind, raw string) (os.FileMode, error) {
	if raw == "" {
		switch kind {
		case "dir":
			return 0o755, nil
		case "symlink":
			return 0o777, nil
		default:
			return 0o644, nil
		}
	}
	return parseOctalFileMode(raw)
}

// parseOctalFileMode validates a 0000–0777 octal mode where an empty value is
// rejected; callers that default missing modes handle that before calling.
func parseOctalFileMode(raw string) (os.FileMode, error) {
	if len(raw) < 3 || len(raw) > 4 {
		return 0, errors.New("权限必须为 0000–0777 的三或四位八进制数")
	}
	for _, char := range raw {
		if char < '0' || char > '7' {
			return 0, errors.New("权限必须为 0000–0777 的三或四位八进制数")
		}
	}
	value, err := strconv.ParseUint(raw, 8, 12)
	if err != nil || value > 0o777 {
		return 0, errors.New("权限必须为 0000–0777 的三或四位八进制数")
	}
	return os.FileMode(value), nil
}

func numericAccountID(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	id, err := strconv.Atoi(value)
	return id, err == nil && id >= 0
}

// parseFileOwner resolves an optional user:group pair on the executing host.
func parseFileOwner(raw string) (uid, gid int, err error) {
	uid, gid = -1, -1
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return uid, gid, nil
	}
	owner, group, ok := strings.Cut(raw, ":")
	if !ok || owner == "" || group == "" || strings.Contains(group, ":") {
		return -1, -1, errors.New("所有者必须使用 user:group 格式")
	}
	if id, numeric := numericAccountID(owner); numeric {
		uid = id
	} else {
		account, lookupErr := user.Lookup(owner)
		if lookupErr != nil {
			return -1, -1, fmt.Errorf("节点上不存在用户 %s", owner)
		}
		uid, err = strconv.Atoi(account.Uid)
		if err != nil {
			return -1, -1, errors.New("用户 ID 无效")
		}
	}
	if id, numeric := numericAccountID(group); numeric {
		gid = id
	} else {
		account, lookupErr := user.LookupGroup(group)
		if lookupErr != nil {
			return -1, -1, fmt.Errorf("节点上不存在用户组 %s", group)
		}
		gid, err = strconv.Atoi(account.Gid)
		if err != nil {
			return -1, -1, errors.New("用户组 ID 无效")
		}
	}
	return uid, gid, nil
}

func writableMutationPath(settings types.FileSettings, visible, real string) bool {
	if !settings.Enabled {
		return false
	}
	visibleRule, visibleOK := whitelistRule(settings.Whitelist, visible)
	realRule, realOK := whitelistRule(settings.Whitelist, real)
	return visibleOK && realOK && !visibleRule.ReadOnly && !realRule.ReadOnly
}

// mutationParent validates the current settings and opens no resources. Callers
// open the resolved parent only after every input field has been validated.
func (s *Handler) mutationParent(c *gin.Context, nodeID, raw string) (fileAccess, types.FileSettings, bool) {
	settings, err := s.fileSettingsFor(c, nodeID)
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取文件设置")
		return fileAccess{}, settings, false
	}
	parent, err := resolveFileAccess(settings, strings.TrimSpace(raw))
	if err != nil {
		writeFileAccessError(c, err)
		return fileAccess{}, settings, false
	}
	if !writableMutationPath(settings, parent.Path, parent.RealPath) {
		respond.Error(c, http.StatusForbidden, "父目录为只读或不在可写白名单内")
		return fileAccess{}, settings, false
	}
	info, err := os.Stat(parent.RealPath)
	if err != nil {
		writeFileAccessFSError(c, err)
		return fileAccess{}, settings, false
	}
	if !info.IsDir() {
		respond.Error(c, http.StatusBadRequest, "父路径不是目录")
		return fileAccess{}, settings, false
	}
	if info.Mode().Perm()&0o222 == 0 {
		respond.Error(c, http.StatusForbidden, "父目录不可写")
		return fileAccess{}, settings, false
	}
	return parent, settings, true
}

func mutationEntry(parent fileAccess, relativeName string) (types.FileEntry, error) {
	info, err := fileops.ReadFileEntry(filepath.Join(parent.RealPath, relativeName))
	if err != nil {
		return types.FileEntry{}, err
	}
	entry := fileEntryFromInfo(info, false)
	entry.Path = filepath.Join(parent.Path, relativeName)
	return entry, nil
}

func writeFileMutationError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, os.ErrExist):
		respond.Error(c, http.StatusConflict, "同目录下已存在同名条目")
	case errors.Is(err, errFileNotDirectory):
		respond.Error(c, http.StatusBadRequest, "路径中的父级必须是普通目录，不能是符号链接")
	case errors.Is(err, unix.EROFS):
		respond.Error(c, http.StatusForbidden, "父目录所在文件系统为只读")
	default:
		writeFileAccessFSError(c, err)
	}
}

// CreateFile creates a directory, empty regular file, or symbolic link.
// @Summary 新建文件系统条目
// @Description 在本机或 Agent 节点的可写白名单目录中同步新建文件夹、空文件或软链接。文件夹默认 0755、文件默认 0644；owner 可选 user:group。仅文件夹且 parents 为 true 时允许多级名称。普通名称不能包含 /，每段最长 255 字节。软链接支持相对目标，已存在目标必须位于白名单内；悬挂目标须显式 allow_dangling 且解析已有父级后仍在白名单内。要求同源 Origin，不覆盖同名项。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileCreateInput true "新建条目参数"
// @Success 201 {object} types.FileMutation "创建后的条目元数据"
// @Failure 400 {object} apiError "请求、名称、权限、所有者或链接目标无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin、白名单、只读路径或文件系统权限拒绝"
// @Failure 404 {object} apiError "节点或父目录不存在"
// @Failure 409 {object} apiError "同名条目已存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files [post]
func (s *Handler) CreateFile(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var input types.FileCreateInput
	if !respond.ReadJSON(c, &input) {
		return
	}
	if input.Type != "dir" && input.Type != "file" && input.Type != "symlink" {
		respond.Error(c, http.StatusBadRequest, "类型必须为 dir、file 或 symlink")
		return
	}
	nested := input.Type == "dir" && input.Parents
	parts, err := validateFileName(input.Name, nested)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	mode, err := parseFileMutationMode(input.Type, input.Mode)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	uid, gid, err := parseFileOwner(input.Owner)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	parent, settings, ok := s.mutationParent(c, node.ID, input.Path)
	if !ok {
		return
	}
	relativeName := strings.Join(parts, "/")
	if !writableMutationPath(settings, filepath.Join(parent.Path, relativeName), filepath.Join(parent.RealPath, relativeName)) {
		respond.Error(c, http.StatusForbidden, "目标路径为只读或不在可写白名单内")
		return
	}
	switch input.Type {
	case "dir":
		err = createDirectoryMutation(parent, settings, parts, mode, uid, gid)
	case "file":
		err = createRegularFileMutation(parent, relativeName, mode, uid, gid)
	case "symlink":
		var target string
		target, err = validateSymlinkTarget(settings, parent, input)
		if err == nil {
			path := filepath.Join(parent.RealPath, relativeName)
			err = os.Symlink(target, path)
			if err == nil && uid >= 0 {
				if chownErr := os.Lchown(path, uid, gid); chownErr != nil {
					_ = os.Remove(path)
					err = chownErr
				}
			}
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, errFileTargetDenied), errors.Is(err, errFilePathDenied):
			respond.Error(c, http.StatusForbidden, "链接目标或目标路径不在允许范围内")
		case errors.Is(err, errFileTargetMissing):
			respond.Error(c, http.StatusBadRequest, "链接目标不存在；如需创建悬挂链接请显式允许")
		case input.Type == "symlink" && !errors.Is(err, os.ErrExist) && !errors.Is(err, os.ErrPermission) && !errors.Is(err, unix.EROFS):
			respond.Error(c, http.StatusBadRequest, "链接目标无效："+err.Error())
		default:
			writeFileMutationError(c, err)
		}
		return
	}
	entry, err := mutationEntry(parent, relativeName)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	c.JSON(http.StatusCreated, types.FileMutation{
		Entry: entry, AffectedWebsites: []types.FileReference{}, AffectedCertificates: []types.FileReference{},
	})
}

// renameNoReplace uses renameat2 so a destination created after preflight cannot
// be overwritten by a concurrent request. Host Hive's file backend is Linux-only.
func renameNoReplace(parent, oldName, newName string) error {
	fd, err := unix.Open(parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	return unix.Renameat2(fd, oldName, fd, newName, unix.RENAME_NOREPLACE)
}

// RenameFile renames one entry without following a symlink at the source.
// @Summary 行内重命名文件系统条目
// @Description 本机或 Agent 节点在同一父目录内重命名目录、文件或软链接，禁止跨目录和覆盖。源路径及新名称必须处于可写白名单；新名称不含 /、NUL，最长 255 字节。成功响应列出仍引用旧路径的网站与证书，重命名不会自动更新网站配置或证书路径。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileRenameInput true "原绝对路径和新名称"
// @Success 200 {object} types.FileMutation "重命名后的条目与受影响引用"
// @Failure 400 {object} apiError "请求或新名称无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "Origin、白名单、只读路径或文件系统权限拒绝"
// @Failure 404 {object} apiError "节点、父目录或源条目不存在"
// @Failure 409 {object} apiError "新名称已存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 文件操作超时"
// @Router /api/nodes/{id}/files [put]
func (s *Handler) RenameFile(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	var input types.FileRenameInput
	if !respond.ReadJSON(c, &input) {
		return
	}
	parts, err := validateFileName(input.Name, false)
	if err != nil {
		respond.Error(c, http.StatusBadRequest, err.Error())
		return
	}
	rawPath := strings.TrimSpace(input.Path)
	if rawPath == "" || strings.ContainsRune(rawPath, 0) || !filepath.IsAbs(rawPath) || filepath.Clean(rawPath) == "/" {
		respond.Error(c, http.StatusBadRequest, "源路径必须是条目绝对路径，不能是根目录")
		return
	}
	oldPath := filepath.Clean(rawPath)
	if filepath.Base(oldPath) == parts[0] {
		respond.Error(c, http.StatusBadRequest, "新名称与原名称相同")
		return
	}
	parent, settings, ok := s.mutationParent(c, node.ID, filepath.Dir(oldPath))
	if !ok {
		return
	}
	oldName := filepath.Base(oldPath)
	newName := parts[0]
	oldReal := filepath.Join(parent.RealPath, oldName)
	newReal := filepath.Join(parent.RealPath, newName)
	newVisible := filepath.Join(parent.Path, newName)
	if !writableMutationPath(settings, oldPath, oldReal) || !writableMutationPath(settings, newVisible, newReal) {
		respond.Error(c, http.StatusForbidden, "源路径或目标路径为只读或不在可写白名单内")
		return
	}
	if _, err := os.Lstat(oldReal); err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	if err := renameNoReplace(parent.RealPath, oldName, newName); err != nil {
		writeFileMutationError(c, err)
		return
	}
	entry, err := mutationEntry(parent, newName)
	if err != nil {
		writeFileAccessFSError(c, err)
		return
	}
	websites, certificates := s.affectedFileReferences(c.Request.Context(), node.ID, oldPath)
	c.JSON(http.StatusOK, types.FileMutation{
		Entry: entry, AffectedWebsites: websites, AffectedCertificates: certificates,
	})
}
