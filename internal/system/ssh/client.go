// Package ssh 读取目标节点上的 sshd 服务状态、生效配置、账号、公钥与登录日志，
// 并执行受支持的独立操作（服务启动、公钥导入/移除）。基本设置只读：配置写入
// 不在本包范围内，修改后须在目标节点重新核对。
package ssh

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"host-hive/pkg/types"
)

// Client 执行系统命令读取 SSH 状态；execFn 可在测试中替换。
type Client struct {
	execFn func(ctx context.Context, name string, args ...string) (string, error)
}

func NewClient() *Client {
	return &Client{execFn: runCommand}
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	// 子进程退出后强制关闭 stdout/stderr 管道，避免子进程退出后管道写端仍被
	// 继承者持有而导致 Wait 的 awaitGoroutines 永久等待 EOF。
	cmd.WaitDelay = 100 * time.Millisecond
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		if detail == "" {
			detail = strings.TrimSpace(stdout.String())
		}
		if detail != "" {
			return stdout.String(), fmt.Errorf("%s: %w: %s", name, err, detail)
		}
		return stdout.String(), err
	}
	return stdout.String(), nil
}

func (c *Client) run(ctx context.Context, name string, args ...string) (string, error) {
	if c.execFn != nil {
		return c.execFn(ctx, name, args...)
	}
	return runCommand(ctx, name, args...)
}

func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, d)
}

// detectUnit 探测 sshd 的 systemd unit 名（sshd.service 或 ssh.service）
// 与其 LoadState。systemctl 不可用时返回错误。
func (c *Client) detectUnit(ctx context.Context) (string, string, error) {
	for _, unit := range []string{"sshd.service", "ssh.service"} {
		probeCtx, cancel := withTimeout(ctx, 3*time.Second)
		out, err := c.run(probeCtx, "systemctl", "show", unit, "-p", "LoadState", "-p", "ActiveState", "-p", "SubState")
		cancel()
		if err != nil {
			if errors.Is(err, exec.ErrNotFound) {
				continue
			}
			return "", "", err
		}
		loadState, _, _ := parseSystemctlShow(out)
		if loadState == "not-found" {
			continue
		}
		return unit, loadState, nil
	}
	// 两个 unit 都未加载：未安装（或探测失败，调用方按不可用处理）。
	return "sshd.service", "not-found", nil
}

func parseSystemctlShow(out string) (loadState, activeState, subState string) {
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "LoadState":
			loadState = strings.TrimSpace(v)
		case "ActiveState":
			activeState = strings.TrimSpace(v)
		case "SubState":
			subState = strings.TrimSpace(v)
		}
	}
	return loadState, activeState, subState
}

// Status 读取 sshd 服务状态、自启与实际监听地址。
func (c *Client) Status(ctx context.Context) (types.SSHStatus, error) {
	status := types.SSHStatus{
		State:           types.FirewallStateUnavailable,
		ListenAddresses: []string{},
		ObservedAt:      time.Now().UTC().Format(time.RFC3339),
	}
	unit, loadState, err := c.detectUnit(ctx)
	if err != nil {
		return status, err
	}
	if loadState == "not-found" {
		status.State = "not_installed"
		return status, nil
	}
	// 自启：is-enabled 输出 enabled/disabled/static/indirect。
	probeCtx, cancel := withTimeout(ctx, 3*time.Second)
	out, err := c.run(probeCtx, "systemctl", "is-enabled", unit)
	cancel()
	if err == nil {
		switch strings.ToLower(strings.TrimSpace(out)) {
		case "enabled":
			status.Autostart = boolPtr(true)
		case "disabled", "static", "indirect":
			status.Autostart = boolPtr(false)
		}
	}
	probeCtx, cancel = withTimeout(ctx, 3*time.Second)
	out, err = c.run(probeCtx, "systemctl", "is-active", unit)
	cancel()
	// is-active 在 inactive 时返回非 0，但输出仍可用；按完整状态值精确匹配，
	// 不能用包含判断（"inactive" 包含 "active"）。
	_ = err
	switch strings.TrimSpace(out) {
	case "active":
		status.State = "running"
	case "inactive":
		status.State = "stopped"
	case "failed":
		status.State = "failed"
	default:
		status.State = "unavailable"
	}
	status.CanStart = status.State == "stopped"
	status.ListenAddresses = c.listenAddresses(ctx)
	return status, nil
}

// listenAddresses 用 ss 探测实际监听地址（不把 sshd -T 的声明当作监听地址）。
// 无法从套接字所有者核实（ss 不可用或无进程信息且端口无匹配）时返回空，
// 表示未知，不以配置端口冒充实际监听。
func (c *Client) listenAddresses(ctx context.Context) []string {
	probeCtx, cancel := withTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := c.run(probeCtx, "ss", "-tlnp")
	if err != nil {
		return []string{}
	}
	var addrs []string
	var hasProcess bool
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 || !strings.EqualFold(fields[0], "LISTEN") {
			continue
		}
		if len(fields) >= 6 {
			hasProcess = true
		}
		addrs = append(addrs, fields[3])
	}
	if hasProcess {
		// 只保留进程为 sshd 的监听项；有进程信息但没有 sshd 监听时返回空，
		// 不用配置端口或其他进程的套接字冒充实际监听。
		var filtered []string
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 6 || !strings.EqualFold(fields[0], "LISTEN") {
				continue
			}
			if strings.Contains(fields[5], "sshd") {
				filtered = append(filtered, fields[3])
			}
		}
		return filtered
	}
	// 无进程信息时按 sshd -T 的端口过滤；无匹配返回空（未知），不回退全部套接字。
	ports, perr := c.effectivePorts(ctx)
	if perr != nil || len(ports) == 0 {
		return []string{}
	}
	keep := make(map[int]bool, len(ports))
	for _, p := range ports {
		keep[p] = true
	}
	var filtered []string
	for _, a := range addrs {
		if i := strings.LastIndexByte(a, ':'); i >= 0 {
			if port, err := strconv.Atoi(a[i+1:]); err == nil && keep[port] {
				filtered = append(filtered, a)
			}
		}
	}
	return filtered
}

func boolPtr(b bool) *bool { return &b }

// effectivePorts 从 sshd -T 读取生效端口列表（用于 ss 无进程信息时的过滤）。
func (c *Client) effectivePorts(ctx context.Context) ([]int, error) {
	probeCtx, cancel := withTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := c.run(probeCtx, "sshd", "-T", "-C", "user=root,host=localhost,addr=127.0.0.1")
	if err != nil {
		return nil, err
	}
	var ports []int
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && strings.EqualFold(fields[0], "port") {
			if p, err := strconv.Atoi(fields[1]); err == nil {
				ports = append(ports, p)
			}
		}
	}
	return ports, nil
}

// Start 只启动已停止的 sshd 服务，不修改开机自启。
func (c *Client) Start(ctx context.Context) (types.SSHStatus, error) {
	unit, loadState, err := c.detectUnit(ctx)
	if err != nil {
		return types.SSHStatus{}, err
	}
	if loadState == "not-found" {
		return types.SSHStatus{}, &SSHError{Code: http.StatusServiceUnavailable, Message: "节点上的 sshd 未安装，无法启动"}
	}
	probeCtx, cancel := withTimeout(ctx, 3*time.Second)
	out, _ := c.run(probeCtx, "systemctl", "is-active", unit)
	cancel()
	if strings.TrimSpace(out) == "active" {
		return types.SSHStatus{}, &SSHError{Code: http.StatusConflict, Message: "SSH 服务已在运行"}
	}
	if _, err := c.run(ctx, "systemctl", "--no-ask-password", "start", unit); err != nil {
		return types.SSHStatus{}, &SSHError{Code: http.StatusBadGateway, Message: "sshd 启动命令失败：" + err.Error()}
	}
	probeCtx, cancel = withTimeout(ctx, 3*time.Second)
	out, _ = c.run(probeCtx, "systemctl", "is-active", unit)
	cancel()
	if strings.TrimSpace(out) != "active" {
		return types.SSHStatus{}, &SSHError{Code: http.StatusBadGateway, Message: "sshd 启动命令已完成，但服务未进入运行状态，请刷新核对"}
	}
	return c.Status(ctx)
}

// SSHError 携带 HTTP 状态码的节点侧错误，供控制中心按码写回。
type SSHError struct {
	Code    int
	Message string
}

func (e *SSHError) Error() string { return e.Message }

// StatusCode 返回错误的状态码，普通错误按 502 处理。
func StatusCode(err error) int {
	var se *SSHError
	if errors.As(err, &se) {
		return se.Code
	}
	return http.StatusBadGateway
}

// parseConfigFile 解析 sshd_config（及 Include）中的生效值：首次出现优先，
// Port 收集全部。用于 sshd -T 不可用时的回退。seen 跨主文件与 Include 共享，
// 相对 Include 按当前文件的目录解析。
func parseConfigFile(path string, depth int, seen map[string]bool) (ports []int, passwordAuth, pubkeyAuth *bool, permitRoot string, ok bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, "", false
	}
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	inMatch := false
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		key := strings.ToLower(fields[0])
		val := fields[1]
		// Match 块内的指令只对匹配的连接生效，不计入全局生效值。
		if key == "match" {
			inMatch = true
			continue
		}
		if inMatch {
			continue
		}
		switch key {
		case "port":
			if p, err := strconv.Atoi(val); err == nil {
				ports = append(ports, p)
			}
		case "include":
			if depth < 3 {
				pattern := val
				if !filepath.IsAbs(pattern) {
					pattern = filepath.Join(filepath.Dir(path), pattern)
				}
				matches, _ := filepath.Glob(pattern)
				for _, m := range matches {
					p2, pw, pk, pr, _ := parseConfigFile(m, depth+1, seen)
					ports = append(ports, p2...)
					if passwordAuth == nil {
						passwordAuth = pw
					}
					if pubkeyAuth == nil {
						pubkeyAuth = pk
					}
					if permitRoot == "" {
						permitRoot = pr
					}
				}
			}
		case "passwordauthentication":
			if !seen[key] {
				seen[key] = true
				b := strings.EqualFold(val, "yes")
				passwordAuth = &b
			}
		case "pubkeyauthentication":
			if !seen[key] {
				seen[key] = true
				b := strings.EqualFold(val, "yes")
				pubkeyAuth = &b
			}
		case "permitrootlogin":
			if !seen[key] {
				seen[key] = true
				permitRoot = val
			}
		}
	}
	return ports, passwordAuth, pubkeyAuth, permitRoot, true
}

// Settings 读取 sshd 当前生效配置：优先 sshd -T（运行进程的实际生效值），
// 不可用时回退到配置文件解析。
func (c *Client) Settings(ctx context.Context) (types.SSHSettings, error) {
	probeCtx, cancel := withTimeout(ctx, 5*time.Second)
	out, err := c.run(probeCtx, "sshd", "-T", "-C", "user=root,host=localhost,addr=127.0.0.1")
	cancel()
	if err == nil {
		settings := types.SSHSettings{Ports: []int{}, Source: "sshd -T", Context: "root@localhost"}
		for _, line := range strings.Split(out, "\n") {
			fields := strings.Fields(line)
			if len(fields) < 2 {
				continue
			}
			switch strings.ToLower(fields[0]) {
			case "port":
				if p, err := strconv.Atoi(fields[1]); err == nil {
					settings.Ports = append(settings.Ports, p)
				}
			case "passwordauthentication":
				b := strings.EqualFold(fields[1], "yes")
				settings.PasswordAuthentication = &b
			case "pubkeyauthentication":
				b := strings.EqualFold(fields[1], "yes")
				settings.PubkeyAuthentication = &b
			case "permitrootlogin":
				settings.PermitRootLogin = fields[1]
			}
		}
		if len(settings.Ports) > 0 {
			return settings, nil
		}
	}
	ports, pw, pk, pr, ok := parseConfigFile("/etc/ssh/sshd_config", 0, map[string]bool{})
	if !ok {
		return types.SSHSettings{}, fmt.Errorf("无法读取 sshd 生效配置")
	}
	if len(ports) == 0 {
		ports = []int{22}
	}
	// 配置文件解析不补默认值：缺失的认证策略保持未知（待核对），
	// 不把 OpenSSH 默认值当作已生效配置。
	return types.SSHSettings{
		Ports:                  ports,
		PasswordAuthentication: pw,
		PubkeyAuthentication:   pk,
		PermitRootLogin:        pr,
		Source:                 "配置文件",
	}, nil
}
