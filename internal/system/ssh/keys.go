package ssh

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"host-hive/pkg/types"
)

// authorizedKeysMu 串行化同一进程内的公钥读改写，并发请求不会互相覆盖。
var authorizedKeysMu sync.Mutex

// singleKeyFile 返回账号唯一可编辑的 AuthorizedKeysFile 路径：
// 多个模板、none 或非普通文件暂不支持（返回错误）。多个模板时（如默认的
// .ssh/authorized_keys 与旧版 .ssh/authorized_keys2），恰好一个文件实际存在
// 时取它、都不存在时取第一个；多个都存在才视为歧义。
func (c *Client) singleKeyFile(ctx context.Context, entry passwdEntry) (string, error) {
	files, err := c.authorizedKeysFiles(ctx, entry)
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", &SSHError{Code: http.StatusConflict, Message: "AuthorizedKeysFile 已禁用（none），暂不支持公钥编辑"}
	}
	if len(files) != 1 {
		var existing []string
		for _, f := range files {
			if info, err := os.Lstat(f); err == nil && info.Mode().IsRegular() {
				existing = append(existing, f)
			}
		}
		switch len(existing) {
		case 0:
			files = files[:1]
		case 1:
			files = existing
		default:
			return "", &SSHError{Code: http.StatusConflict, Message: fmt.Sprintf("账号 %s 有多个 AuthorizedKeysFile，暂不支持公钥编辑", entry.Name)}
		}
	}
	info, err := os.Lstat(files[0])
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return files[0], nil
		}
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", &SSHError{Code: http.StatusConflict, Message: "AuthorizedKeysFile 是符号链接，暂不支持公钥编辑"}
	}
	if !info.Mode().IsRegular() {
		return "", &SSHError{Code: http.StatusConflict, Message: "AuthorizedKeysFile 不是普通文件，暂不支持公钥编辑"}
	}
	return files[0], nil
}

// openAuthorizedKeysDir 从根目录逐级用 O_NOFOLLOW 打开路径的父目录链，
// 任一中间组件是符号链接、非目录或缺失都返回错误；返回父目录 fd 与文件名。
func openAuthorizedKeysDir(path string) (int, string, error) {
	path = filepath.Clean(path)
	if !filepath.IsAbs(path) {
		return -1, "", &SSHError{Code: http.StatusBadRequest, Message: "AuthorizedKeysFile 路径不是绝对路径：" + path}
	}
	if path == "/" {
		return -1, "", &SSHError{Code: http.StatusBadRequest, Message: "AuthorizedKeysFile 路径无效"}
	}
	fd, err := syscall.Open("/", syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, "", err
	}
	parts := strings.Split(strings.TrimPrefix(path, "/"), "/")
	for i, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if i == len(parts)-1 {
			return fd, part, nil
		}
		next, err := syscall.Openat(fd, part, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
		syscall.Close(fd)
		if err != nil {
			return -1, "", err
		}
		var st syscall.Stat_t
		if err := syscall.Fstat(next, &st); err != nil {
			syscall.Close(next)
			return -1, "", err
		}
		if st.Mode&syscall.S_IFMT != syscall.S_IFDIR {
			syscall.Close(next)
			return -1, "", &SSHError{Code: http.StatusConflict, Message: "AuthorizedKeysFile 的父路径不是目录：" + path}
		}
		fd = next
	}
	syscall.Close(fd)
	return -1, "", &SSHError{Code: http.StatusBadRequest, Message: "AuthorizedKeysFile 路径无效"}
}

// openAuthorizedKeysFileAt 在已验证的父目录 fd 内以 O_NOFOLLOW 打开文件，
// 不跟随符号链接，并要求目标是普通文件。
func openAuthorizedKeysFileAt(dirFd int, name string) (int, os.FileInfo, error) {
	fd, err := syscall.Openat(dirFd, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return -1, nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	info, err := f.Stat()
	if err != nil {
		syscall.Close(fd)
		return -1, nil, err
	}
	if !info.Mode().IsRegular() {
		syscall.Close(fd)
		return -1, nil, &SSHError{Code: http.StatusConflict, Message: "AuthorizedKeysFile 不是普通文件"}
	}
	return fd, info, nil
}

// readAuthorizedKeysFile 在已验证的父目录链内读取公钥文件，返回内容与文件版本信息。
func readAuthorizedKeysFile(path string) ([]byte, *os.FileInfo, error) {
	dirFd, name, err := openAuthorizedKeysDir(path)
	if err != nil {
		return nil, nil, err
	}
	defer syscall.Close(dirFd)
	fd, info, err := openAuthorizedKeysFileAt(dirFd, name)
	if err != nil {
		return nil, nil, err
	}
	f := os.NewFile(uintptr(fd), name)
	data, readErr := io.ReadAll(f)
	closeErr := f.Close()
	if readErr != nil {
		return nil, nil, readErr
	}
	if closeErr != nil {
		return nil, nil, closeErr
	}
	return data, &info, nil
}

func sameFileVersion(a, b os.FileInfo) bool {
	if a.Size() != b.Size() || !a.ModTime().Equal(b.ModTime()) {
		return false
	}
	sa, ok1 := a.Sys().(*syscall.Stat_t)
	sb, ok2 := b.Sys().(*syscall.Stat_t)
	if ok1 && ok2 {
		return sa.Dev == sb.Dev && sa.Ino == sb.Ino
	}
	return true
}

// writeAuthorizedKeysFile 在已验证的父目录内以 O_NOFOLLOW 写同目录临时文件，
// 在发布前用 expected 复核文件版本（设备/索引节点/大小/修改时间），版本变化时
// 放弃写入；最后以 Renameat 原子发布，不经过路径重新解析。
func writeAuthorizedKeysFile(path string, content []byte, entry passwdEntry, expected *os.FileInfo) error {
	dirFd, name, err := openAuthorizedKeysDir(path)
	if err != nil {
		return err
	}
	defer syscall.Close(dirFd)
	var randBuf [8]byte
	if _, err := rand.Read(randBuf[:]); err != nil {
		return err
	}
	tmpName := ".authorized_keys-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" + hex.EncodeToString(randBuf[:])
	tmpFd, err := syscall.Openat(dirFd, tmpName, syscall.O_WRONLY|syscall.O_CREAT|syscall.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	published := false
	defer func() {
		if !published {
			syscall.Unlinkat(dirFd, tmpName)
		}
	}()
	for len(content) > 0 {
		n, werr := syscall.Write(tmpFd, content)
		if werr != nil {
			syscall.Close(tmpFd)
			return werr
		}
		content = content[n:]
	}
	mode := os.FileMode(0o600)
	if expected != nil {
		mode = (*expected).Mode().Perm()
	}
	if err := syscall.Fchmod(tmpFd, uint32(mode.Perm())); err != nil {
		syscall.Close(tmpFd)
		return err
	}
	if err := syscall.Fchown(tmpFd, entry.UID, entry.GID); err != nil {
		syscall.Close(tmpFd)
		return err
	}
	if err := syscall.Close(tmpFd); err != nil {
		return err
	}
	if expected != nil {
		currentFd, currentInfo, err := openAuthorizedKeysFileAt(dirFd, name)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return &SSHError{Code: http.StatusConflict, Message: "公钥文件已被删除，请重试"}
			}
			return err
		}
		syscall.Close(currentFd)
		if !sameFileVersion(currentInfo, *expected) {
			return &SSHError{Code: http.StatusConflict, Message: "公钥文件已被其他进程修改，请重试"}
		}
	} else {
		if fd, err := syscall.Openat(dirFd, name, syscall.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0); err == nil {
			syscall.Close(fd)
			return &SSHError{Code: http.StatusConflict, Message: "公钥文件已由其他进程创建，请重试"}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := syscall.Renameat(dirFd, tmpName, dirFd, name); err != nil {
		return err
	}
	published = true
	return nil
}

func resolveAccount(ctx context.Context, client *Client, username string) (passwdEntry, error) {
	entries, err := client.readPasswd(ctx)
	if err != nil {
		return passwdEntry{}, err
	}
	for _, e := range entries {
		if e.Name == username {
			return e, nil
		}
	}
	return passwdEntry{}, &SSHError{Code: http.StatusNotFound, Message: "账号不存在：" + username}
}

// AccountKeys 列出账号的公钥及文件路径。
func (c *Client) AccountKeys(ctx context.Context, username string) ([]types.SSHKey, string, error) {
	entry, err := resolveAccount(ctx, c, username)
	if err != nil {
		return nil, "", err
	}
	path, err := c.singleKeyFile(ctx, entry)
	if err != nil {
		return nil, "", err
	}
	data, _, err := readAuthorizedKeysFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []types.SSHKey{}, path, nil
		}
		return nil, "", err
	}
	keys := []types.SSHKey{}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			continue
		}
		keys = append(keys, types.SSHKey{
			Fingerprint: ssh.FingerprintSHA256(pub),
			Type:        keyTypeName(pub),
			Comment:     comment,
			Key:         line,
		})
	}
	return keys, path, nil
}

func keyTypeName(pub ssh.PublicKey) string {
	switch pub.Type() {
	case ssh.KeyAlgoRSA:
		return "RSA"
	case ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521:
		return "ECDSA"
	case ssh.KeyAlgoED25519:
		return "Ed25519"
	case ssh.KeyAlgoDSA:
		return "DSA"
	case "sk-ssh-ed25519@openssh.com":
		return "Ed25519 (安全密钥)"
	case "sk-ecdsa-sha2-nistp256@openssh.com":
		return "ECDSA (安全密钥)"
	default:
		return pub.Type()
	}
}

// ImportKey 向账号的 AuthorizedKeysFile 追加一条公钥（原子写入，保留属主与权限）。
// 输入必须恰好一行，重复指纹直接拒绝。
func (c *Client) ImportKey(ctx context.Context, username, key string) (types.SSHKey, error) {
	trimmed := strings.TrimSpace(key)
	if strings.ContainsAny(trimmed, "\n\r") {
		return types.SSHKey{}, &SSHError{Code: http.StatusBadRequest, Message: "公钥只能包含一行"}
	}
	pub, comment, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return types.SSHKey{}, &SSHError{Code: http.StatusBadRequest, Message: fmt.Sprintf("公钥格式无效：%v", err)}
	}
	entry, err := resolveAccount(ctx, c, username)
	if err != nil {
		return types.SSHKey{}, err
	}
	path, err := c.singleKeyFile(ctx, entry)
	if err != nil {
		return types.SSHKey{}, err
	}
	fingerprint := ssh.FingerprintSHA256(pub)
	authorizedKeysMu.Lock()
	defer authorizedKeysMu.Unlock()
	existing, info, err := readAuthorizedKeysFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return types.SSHKey{}, err
	}
	if info != nil {
		for _, line := range strings.Split(string(existing), "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if old, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line)); err == nil && ssh.FingerprintSHA256(old) == fingerprint {
				return types.SSHKey{}, &SSHError{Code: http.StatusConflict, Message: "该公钥已存在"}
			}
		}
	}
	if err := ensureSSHDir(filepath.Dir(path), entry); err != nil {
		return types.SSHKey{}, err
	}
	content := string(existing)
	if content != "" && !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	content += trimmed + "\n"
	if err := writeAuthorizedKeysFile(path, []byte(content), entry, info); err != nil {
		return types.SSHKey{}, err
	}
	return types.SSHKey{
		Fingerprint: fingerprint,
		Type:        keyTypeName(pub),
		Comment:     comment,
		Key:         trimmed,
	}, nil
}

// RemoveKey 按可解析公钥的序号（从 0 起，忽略空行与注释）移除一条公钥，
// 不能移除最后一把公钥。
func (c *Client) RemoveKey(ctx context.Context, username string, index int) error {
	if index < 0 {
		return &SSHError{Code: http.StatusBadRequest, Message: "公钥序号无效"}
	}
	entry, err := resolveAccount(ctx, c, username)
	if err != nil {
		return err
	}
	path, err := c.singleKeyFile(ctx, entry)
	if err != nil {
		return err
	}
	authorizedKeysMu.Lock()
	defer authorizedKeysMu.Unlock()
	data, info, err := readAuthorizedKeysFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" && strings.HasSuffix(string(data), "\n") {
		lines = lines[:len(lines)-1]
	}
	parseable := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed)); err == nil {
			parseable++
		}
	}
	if parseable <= 1 {
		return &SSHError{Code: http.StatusConflict, Message: "不能移除账号的最后一把公钥，请先添加并验证新公钥"}
	}
	if index >= parseable {
		return &SSHError{Code: http.StatusNotFound, Message: "未找到该公钥"}
	}
	var kept []string
	removed := false
	parseIdx := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			if _, _, _, _, err := ssh.ParseAuthorizedKey([]byte(trimmed)); err == nil {
				if parseIdx == index {
					removed = true
					parseIdx++
					continue
				}
				parseIdx++
			}
		}
		kept = append(kept, line)
	}
	if !removed {
		return &SSHError{Code: http.StatusNotFound, Message: "未找到该公钥"}
	}
	content := strings.Join(kept, "\n")
	if content != "" {
		content += "\n"
	}
	return writeAuthorizedKeysFile(path, []byte(content), entry, info)
}

func ensureSSHDir(dir string, entry passwdEntry) error {
	dir = filepath.Clean(dir)
	if !filepath.IsAbs(dir) || dir == "/" {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(dir, "/"), "/")
	current := "/"
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				return &SSHError{Code: http.StatusConflict, Message: "父目录是符号链接，暂不支持公钥编辑"}
			}
			if !info.IsDir() {
				return &SSHError{Code: http.StatusConflict, Message: "父目录不是目录，暂不支持公钥编辑"}
			}
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err := os.Mkdir(current, 0o700); err != nil {
			if errors.Is(err, os.ErrExist) {
				info, err2 := os.Lstat(current)
				if err2 != nil {
					return err2
				}
				if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
					return &SSHError{Code: http.StatusConflict, Message: "父目录是符号链接或不是目录，暂不支持公钥编辑"}
				}
				continue
			}
			return err
		}
		if err := os.Chown(current, entry.UID, entry.GID); err != nil {
			return err
		}
	}
	return nil
}
