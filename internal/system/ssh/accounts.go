package ssh

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"host-hive/pkg/types"
)

// passwdEntry 是 getent passwd 的一条记录。
type passwdEntry struct {
	Name  string
	UID   int
	GID   int
	Home  string
	Shell string
}

// readPasswd 解析 getent passwd 输出。
func (c *Client) readPasswd(ctx context.Context) ([]passwdEntry, error) {
	probeCtx, cancel := withTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := c.run(probeCtx, "getent", "passwd")
	if err != nil {
		return nil, err
	}
	var entries []passwdEntry
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 7 {
			continue
		}
		uid, err1 := strconv.Atoi(fields[2])
		gid, err2 := strconv.Atoi(fields[3])
		if err1 != nil || err2 != nil {
			continue
		}
		entries = append(entries, passwdEntry{
			Name:  fields[0],
			UID:   uid,
			GID:   gid,
			Home:  fields[5],
			Shell: fields[6],
		})
	}
	return entries, nil
}

// parseShadow 按账号名解析 /etc/shadow 的密码锁定状态：
// 密码哈希以 ! 或 * 开头表示密码已锁定。
func parseShadow(data string) map[string]bool {
	locked := make(map[string]bool)
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Split(line, ":")
		if len(fields) < 2 || fields[0] == "" {
			continue
		}
		locked[fields[0]] = strings.HasPrefix(fields[1], "!") || strings.HasPrefix(fields[1], "*")
	}
	return locked
}

// lockedAccounts 从 /etc/shadow 读取账号锁定状态（不可读时返回 nil）。
func (c *Client) lockedAccounts() map[string]bool {
	data, err := os.ReadFile("/etc/shadow")
	if err != nil {
		return nil
	}
	return parseShadow(string(data))
}

// authorizedKeysFiles 返回 sshd 生效的 AuthorizedKeysFile 模板展开后的路径列表。
// 探测失败或未返回 AuthorizedKeysFile 时返回错误，不以默认路径代替。
func (c *Client) authorizedKeysFiles(ctx context.Context, entry passwdEntry) ([]string, error) {
	probeCtx, cancel := withTimeout(ctx, 5*time.Second)
	out, err := c.run(probeCtx, "sshd", "-T", "-C", "user="+entry.Name+",host=localhost,addr=127.0.0.1")
	cancel()
	if err != nil {
		return nil, err
	}
	var patterns []string
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "authorizedkeysfile") {
			patterns = append(patterns, fields[1:]...)
		}
	}
	if len(patterns) == 0 {
		return nil, &SSHError{Code: http.StatusBadGateway, Message: "无法确定账号 " + entry.Name + " 的 AuthorizedKeysFile"}
	}
	files := make([]string, 0, len(patterns))
	for _, p := range patterns {
		if p == "none" {
			// AuthorizedKeysFile none 表示禁用该账号的公钥文件，不展开成默认路径。
			continue
		}
		files = append(files, expandAuthorizedKeysPath(p, entry))
	}
	return files, nil
}

func expandAuthorizedKeysPath(pattern string, entry passwdEntry) string {
	// 先处理 %%，再替换 %h/%u/%d/%r，避免重复替换。
	pattern = strings.ReplaceAll(pattern, "%%", "\x00")
	pattern = strings.ReplaceAll(pattern, "%h", entry.Home)
	pattern = strings.ReplaceAll(pattern, "%d", entry.Home)
	pattern = strings.ReplaceAll(pattern, "%u", entry.Name)
	pattern = strings.ReplaceAll(pattern, "%r", entry.Name)
	pattern = strings.ReplaceAll(pattern, "\x00", "%")
	if !strings.HasPrefix(pattern, "/") {
		pattern = entry.Home + "/" + pattern
	}
	return pattern
}

func countKeysInFile(path string) (int, bool) {
	data, _, err := readAuthorizedKeysFile(path)
	if err != nil {
		return 0, false
	}
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "#") {
			n++
		}
	}
	return n, true
}

// lastLogins 查询最近 30 天的成功登录时间（journal 不可用时返回 nil）。
func (c *Client) lastLogins(ctx context.Context) map[string]string {
	unit, _, err := c.detectUnit(ctx)
	if err != nil {
		return nil
	}
	probeCtx, cancel := withTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := c.run(probeCtx, "journalctl", "-u", unit, "--since", "-30d", "-o", "short-iso", "--no-pager")
	if err != nil {
		return nil
	}
	latest := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		ts := fields[0]
		// 消息在 "]:" 之后。
		idx := strings.Index(line, "]: ")
		if idx < 0 {
			continue
		}
		msg := line[idx+3:]
		if !strings.HasPrefix(msg, "Accepted ") {
			continue
		}
		parts := strings.Fields(msg)
		// Accepted <method> for <user> from ...
		if len(parts) < 4 || parts[2] != "for" {
			continue
		}
		user := parts[3]
		if prev, ok := latest[user]; !ok || ts > prev {
			latest[user] = ts
		}
	}
	return latest
}

// Accounts 列出本地系统账号及其公钥数量与最近成功登录。
func (c *Client) Accounts(ctx context.Context) ([]types.SSHAccount, error) {
	entries, err := c.readPasswd(ctx)
	if err != nil {
		return nil, err
	}
	locked := c.lockedAccounts()
	last := c.lastLogins(ctx)
	accounts := make([]types.SSHAccount, 0, len(entries))
	for _, e := range entries {
		acct := types.SSHAccount{
			Name:   e.Name,
			UID:    e.UID,
			GID:    e.GID,
			Home:   e.Home,
			Shell:  e.Shell,
			System: e.UID < 1000 || e.UID >= 60000,
		}
		if locked != nil {
			if v, ok := locked[e.Name]; ok {
				acct.Locked = &v
			}
		}
		files, ferr := c.authorizedKeysFiles(ctx, e)
		if ferr == nil && len(files) > 0 {
			acct.KeyFile = files[0]
			// 多个模板时（主文件与旧版 authorized_keys2），恰好一个文件实际
			// 存在或都不存在时可编辑，多个都存在才歧义。
			existing := 0
			for _, f := range files {
				if info, err := os.Lstat(f); err == nil && info.Mode().IsRegular() {
					existing++
				}
			}
			acct.KeyFileEditable = existing <= 1
			total := 0
			any := false
			for _, f := range files {
				if n, ok := countKeysInFile(f); ok {
					total += n
					any = true
				}
			}
			if any {
				acct.KeyCount = &total
			}
		}
		if last != nil {
			if ts, ok := last[e.Name]; ok {
				acct.LastLogin = &ts
			}
		}
		accounts = append(accounts, acct)
	}
	return accounts, nil
}
