package command

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"
	"github.com/titanous/json5"
)

const (
	// agentReportInterval 是心跳与网站连通性探测的周期。
	agentReportInterval = 30 * time.Second
	// agentTaskWait 是任务长轮询请求的服务端等待时长，任务入队后由控制中心立即唤醒。
	agentTaskWait = 25 * time.Second
	// agentTaskFallbackPoll 在服务端不支持长轮询（立即返回空结果）时补齐轮询间隔，
	// 避免与旧版控制中心形成紧密循环。
	agentTaskFallbackPoll = 5 * time.Second
)

type agentConfig struct {
	Server     string `json:"server"`
	NodeID     string `json:"node_id"`
	Credential string `json:"credential"`
	Token      string `json:"token,omitempty"`
	Name       string `json:"name,omitempty"`
}

func agentCommand() *cobra.Command {
	var serverURL, enrollmentToken, name, configPath string
	cmd := &cobra.Command{
		Use: "agent", Short: "Run Host Hive as a managed host agent",
		RunE: func(cmd *cobra.Command, _ []string) error {
			logger := slog.New(slog.NewTextHandler(cmd.ErrOrStderr(), nil))
			ctx, cancel := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer cancel()
			if configPath != "" {
				data, err := os.ReadFile(configPath)
				if err == nil {
					var settings agentConfig
					if err := json5.Unmarshal(data, &settings); err != nil {
						return fmt.Errorf("decode agent config: %w", err)
					}
					if !cmd.Flags().Changed("server") {
						serverURL = settings.Server
					}
					if !cmd.Flags().Changed("token") {
						enrollmentToken = settings.Token
					}
					if !cmd.Flags().Changed("name") {
						name = settings.Name
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					return fmt.Errorf("read agent config: %w", err)
				}
			}
			return runAgent(ctx, serverURL, enrollmentToken, name, configPath, logger, system.LocalNode)
		},
	}
	cmd.Flags().StringVar(&serverURL, "server", "", "Host Hive server base URL")
	cmd.Flags().StringVar(&enrollmentToken, "token", "", "one-time enrollment token (first run only)")
	cmd.Flags().StringVar(&name, "name", "", "display name for this node (defaults to hostname)")
	cmd.Flags().StringVar(&configPath, "config", "/etc/host-hive/agent.json", "agent credential configuration file")
	return cmd
}

// runAgent 首次运行时用注册令牌换取凭据并写入配置文件，之后并行运行上报、任务和文件通道：
// 心跳与连通性探测按 30 秒周期上报，任务通过长轮询即时领取；
// 任一请求失败都按指数退避重试，最长 30 秒。
func runAgent(ctx context.Context, serverURL, enrollmentToken, name, configPath string, logger *slog.Logger, collect func() (types.Node, error)) error {
	if logger == nil {
		logger = slog.Default()
	}
	base, err := validateAgentServerURL(serverURL)
	if err != nil {
		return err
	}
	if strings.HasPrefix(base, "http://") {
		logger.Warn("agent connection is not encrypted; use HTTPS to protect enrollment tokens and agent credentials", "server", base)
	}
	if collect == nil {
		collect = system.LocalNode
	}
	client := &http.Client{Timeout: 15 * time.Second}
	config, err := readAgentConfig(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if errors.Is(err, os.ErrNotExist) || config.NodeID == "" || config.Credential == "" {
		if strings.TrimSpace(enrollmentToken) == "" {
			enrollmentToken = config.Token
		}
		if strings.TrimSpace(enrollmentToken) == "" {
			return fmt.Errorf("agent is not enrolled; provide --token for initial registration")
		}
		node, err := collect()
		if err != nil {
			return fmt.Errorf("collect local host: %w", err)
		}
		if strings.TrimSpace(name) != "" {
			node.Name = strings.TrimSpace(name)
		}
		var response struct {
			NodeID     string `json:"node_id"`
			Credential string `json:"credential"`
		}
		if err := postAgentJSON(ctx, client, base+"/api/agent/enroll", "", map[string]any{"token": enrollmentToken, "node": node}, &response); err != nil {
			return fmt.Errorf("enroll agent: %w", err)
		}
		if response.NodeID == "" || response.Credential == "" {
			return fmt.Errorf("server returned incomplete agent credentials")
		}
		config = agentConfig{Server: base, NodeID: response.NodeID, Credential: response.Credential}
		if err := writeAgentConfig(configPath, config); err != nil {
			return fmt.Errorf("save agent credentials: %w", err)
		}
		logger.Info("agent enrolled", "node_id", config.NodeID, "config", configPath)
	} else if config.Server != base {
		return fmt.Errorf("configured server %q does not match --server %q", config.Server, base)
	}
	go runAgentTerminal(ctx, base, config.Credential, config.NodeID, logger)

	// 心跳与任务领取拆成两个循环：心跳按固定周期上报，任务用长轮询即时领取，
	// 网站编辑等操作因此不必等到下一个心跳周期才有结果。
	var loops sync.WaitGroup
	loops.Add(3)
	go func() {
		defer loops.Done()
		runAgentFiles(ctx, base, config.Credential, logger)
	}()
	go func() {
		defer loops.Done()
		runAgentReportLoop(ctx, client, base, config.Credential, config.NodeID, name, collect, logger)
	}()
	go func() {
		defer loops.Done()
		runAgentTaskLoop(ctx, client, base, config.Credential, config.NodeID, collect, logger)
	}()
	loops.Wait()
	return nil
}

// runAgentReportLoop 每 30 秒采集并上报一次本机状态，成功后重新探测网站代理目标的连通性；
// 采集或上报失败按指数退避重试，最长 30 秒。
func runAgentReportLoop(ctx context.Context, client *http.Client, base, credential, nodeID, name string, collect func() (types.Node, error), logger *slog.Logger) {
	backoff := time.Second
	for {
		node, err := collect()
		if err == nil {
			node.ID = nodeID
			if strings.TrimSpace(name) != "" {
				node.Name = strings.TrimSpace(name)
			}
			err = postAgentJSON(ctx, client, base+"/api/agent/heartbeat", credential, node, nil)
			if err == nil {
				// 探测失败只记录日志，不影响心跳的重试节奏。
				if probeErr := probeAgentWebsites(ctx, client, base, credential); probeErr != nil {
					logger.Warn("website reachability probe failed", "error", probeErr)
				}
				if certErr := reportAgentSSLCertificates(ctx, client, base, credential); certErr != nil {
					logger.Warn("ssl certificate report failed", "error", certErr)
				}
			}
		}
		if err == nil {
			backoff = time.Second
			if !agentSleep(ctx, agentReportInterval) {
				return
			}
			continue
		}
		if ctx.Err() != nil {
			return
		}
		logger.Warn("agent report failed; retrying", "error", err, "retry_in", backoff)
		if !agentSleep(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

// runAgentTaskLoop 长轮询领取任务并串行执行：控制中心在任务入队后立即唤醒请求，
// 队列中还有任务时连续处理，直到没有待执行任务才重新挂起等待。
// 非任务唤醒（证书文件读取请求）也会让领取立即返回空结果（wake 标记），
// 每轮返回后先拉取并回报文件读取请求，再决定是否需要回退轮询间隔。
func runAgentTaskLoop(ctx context.Context, client *http.Client, base, credential, nodeID string, collect func() (types.Node, error), logger *slog.Logger) {
	// 长轮询请求在服务端最多挂起 agentTaskWait，客户端超时必须长于它。
	taskClient := &http.Client{Timeout: agentTaskWait + 15*time.Second}
	backoff := time.Second
	for ctx.Err() == nil {
		task, woken, waited, err := claimAgentTask(ctx, taskClient, base, credential, agentTaskWait)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			logger.Warn("claim agent task failed; retrying", "error", err, "retry_in", backoff)
			if !agentSleep(ctx, backoff) {
				return
			}
			backoff = min(backoff*2, 30*time.Second)
			continue
		}
		backoff = time.Second
		// 控制中心的证书文件查看/下载请求随任务长轮询的唤醒一起送达：
		// 每轮领取返回后（含被唤醒但无任务时）拉取并回报一次，页面不必等待心跳周期。
		if fileErr := drainAgentSSLFiles(ctx, client, base, credential); fileErr != nil {
			logger.Warn("ssl file request drain failed", "error", fileErr)
		}
		if task == nil {
			// woken 表示服务端支持长轮询且因证书文件请求主动唤醒，
			// drain 已在上面完成，立即重新领取即可，不需要回退轮询间隔。
			// 仅当服务端疑似不支持长轮询（返回过快且非唤醒）时才退避轮询。
			if !woken && waited < agentTaskWait/2 {
				agentSleep(ctx, agentTaskFallbackPoll)
			}
			continue
		}
		if err := runAgentTask(ctx, client, base, credential, nodeID, *task, collect); err != nil {
			logger.Warn("agent task failed", "task_id", task.ID, "error", err)
		}
		// 任务可能改变了 Nginx 状态或网站代理目标，立即重新探测连通性，
		// 页面不必等到下一轮心跳才刷新结果。
		if err := probeAgentWebsites(ctx, client, base, credential); err != nil {
			logger.Warn("website reachability probe failed", "error", err)
		}
		// ssl.*/acme.* 任务可能签发、续期或删除了证书文件，立即重新解析并上报。
		if isSSLCertTask(task.Type) {
			if err := reportAgentSSLCertificates(ctx, client, base, credential); err != nil {
				logger.Warn("ssl certificate report failed", "error", err)
			}
		}
	}
}

// claimAgentTask 领取下一个待执行任务，同时返回本次请求实际等待的时长与唤醒标记，
// 供调用方判断服务端是否支持长轮询；没有任务时返回 nil。
// woken 为 true 表示服务端因非任务事件（证书文件读取请求）唤醒后返回空结果，
// 调用方应立即拉取文件请求并重新领取，不需要回退轮询间隔。
func claimAgentTask(ctx context.Context, client *http.Client, base, credential string, wait time.Duration) (task *agentTask, woken bool, waited time.Duration, err error) {
	endpoint := base + "/api/agent/tasks/next"
	if wait > 0 {
		endpoint += "?wait=" + strconv.Itoa(int(wait/time.Second))
	}
	started := time.Now()
	var response struct {
		Task *agentTask `json:"task"`
		Wake bool       `json:"wake"`
	}
	if err := getAgentJSON(ctx, client, endpoint, credential, &response); err != nil {
		return nil, false, time.Since(started), err
	}
	return response.Task, response.Wake, time.Since(started), nil
}

// agentSleep 等待 d 或 ctx 取消；返回 false 表示已取消，调用方应退出循环。
func agentSleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

type agentTerminalUser struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type terminalWireMessage struct {
	Type      string              `json:"type"`
	SessionID string              `json:"session_id,omitempty"`
	UserID    string              `json:"user_id,omitempty"`
	Data      string              `json:"data,omitempty"`
	Columns   uint16              `json:"columns,omitempty"`
	Rows      uint16              `json:"rows,omitempty"`
	Users     []agentTerminalUser `json:"users,omitempty"`
	Reason    string              `json:"reason,omitempty"`
}

func runAgentTerminal(ctx context.Context, base, credential, nodeID string, logger *slog.Logger) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(time.Second):
	}
	wsURL := strings.Replace(base, "https://", "wss://", 1)
	wsURL = strings.Replace(wsURL, "http://", "ws://", 1) + "/api/agent/terminal"
	backoff := time.Second
	for ctx.Err() == nil {
		headers := http.Header{"Authorization": []string{"Bearer " + credential}}
		conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, headers)
		if err != nil {
			logger.Warn("agent terminal connection failed", "error", err, "retry_in", backoff)
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
		users := agentTerminalUsers()
		_ = conn.WriteJSON(terminalWireMessage{Type: "hello", Users: users})
		runAgentTerminalConnection(ctx, conn, logger)
		_ = conn.Close()
	}
}

func agentTerminalUsers() []agentTerminalUser {
	if os.Geteuid() != 0 {
		return nil
	}
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		return nil
	}
	users := make([]agentTerminalUser, 0)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Split(line, ":")
		if len(fields) != 7 || fields[0] == "" || strings.ContainsAny(fields[0], ";\x00\r\n") {
			continue
		}
		uid, err := strconv.Atoi(fields[2])
		if err != nil || (uid != 0 && uid < 1000) {
			continue
		}
		shell := fields[6]
		if shell == "" || strings.HasSuffix(shell, "/nologin") || strings.HasSuffix(shell, "/false") {
			continue
		}
		if _, err := user.Lookup(fields[0]); err != nil {
			continue
		}
		users = append(users, agentTerminalUser{ID: fields[0], Name: fields[0]})
	}
	return users
}

func agentTerminalUserAllowed(username string) bool {
	for _, candidate := range agentTerminalUsers() {
		if candidate.ID == username {
			return true
		}
	}
	return false
}

func runAgentTerminalConnection(ctx context.Context, conn *websocket.Conn, logger *slog.Logger) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer conn.Close()
	type running struct {
		session string
		file    *os.File
		command *exec.Cmd
	}
	active := make(map[string]*running)
	var mu sync.Mutex
	var writer sync.Mutex
	send := func(m terminalWireMessage) error {
		writer.Lock()
		defer writer.Unlock()
		_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
		return conn.WriteJSON(m)
	}
	stop := func(r *running) {
		// The shell is a session/process-group leader created by pty.Start.
		_ = syscall.Kill(-r.command.Process.Pid, syscall.SIGKILL)
		_ = r.file.Close()
	}
	defer func() {
		mu.Lock()
		defer mu.Unlock()
		for _, r := range active {
			stop(r)
		}
	}()
	go func() { <-ctx.Done(); _ = conn.Close() }()
	conn.SetReadLimit(64 * 1024)
	for {
		_ = conn.SetReadDeadline(time.Now().Add(60 * time.Second))
		var m terminalWireMessage
		if err := conn.ReadJSON(&m); err != nil {
			return
		}
		switch m.Type {
		case "ping":
			if send(terminalWireMessage{Type: "pong"}) != nil {
				return
			}
		case "open":
			mu.Lock()
			if len(active) >= 10 || active[m.SessionID] != nil || os.Geteuid() != 0 || m.SessionID == "" {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			account, err := user.Lookup(m.UserID)
			if err != nil || !agentTerminalUserAllowed(m.UserID) {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			uid, uidErr := strconv.ParseUint(account.Uid, 10, 32)
			gid, gidErr := strconv.ParseUint(account.Gid, 10, 32)
			if uidErr != nil || gidErr != nil {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			command := exec.Command("/bin/sh", "-l")
			command.Env = []string{"HOME=" + account.HomeDir, "USER=" + account.Username, "LOGNAME=" + account.Username, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "TERM=xterm-256color"}
			groups, groupErr := account.GroupIds()
			if groupErr != nil {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "user unavailable or session busy"})
				continue
			}
			extraGroups := make([]uint32, 0, len(groups))
			for _, group := range groups {
				value, parseErr := strconv.ParseUint(group, 10, 32)
				if parseErr == nil {
					extraGroups = append(extraGroups, uint32(value))
				}
			}
			command.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid), Groups: extraGroups}}
			file, err := pty.Start(command)
			if err != nil {
				mu.Unlock()
				_ = send(terminalWireMessage{Type: "error", SessionID: m.SessionID, Reason: "PTY could not start"})
				continue
			}
			current := &running{session: m.SessionID, file: file, command: command}
			active[m.SessionID] = current
			mu.Unlock()
			if m.Columns > 0 && m.Rows > 0 {
				_ = pty.Setsize(file, &pty.Winsize{Cols: m.Columns, Rows: m.Rows})
			}
			go func(session string, output *os.File) {
				defer func() {
					mu.Lock()
					if active[session] == current {
						stop(current)
						delete(active, session)
					}
					mu.Unlock()
					_ = command.Wait()
					_ = send(terminalWireMessage{Type: "exit", SessionID: session, Reason: "pty_exit"})
				}()
				// JSON escaping can expand a byte to six characters.
				buf := make([]byte, 8*1024)
				for {
					n, err := output.Read(buf)
					if n > 0 {
						if send(terminalWireMessage{Type: "output", SessionID: session, Data: base64.StdEncoding.EncodeToString(buf[:n])}) != nil {
							_ = conn.Close()
							return
						}
					}
					if err != nil {
						return
					}
				}
			}(m.SessionID, file)
		case "input":
			mu.Lock()
			if r := active[m.SessionID]; r != nil {
				_, _ = r.file.Write([]byte(m.Data))
			}
			mu.Unlock()
		case "resize":
			mu.Lock()
			if r := active[m.SessionID]; r != nil {
				_ = pty.Setsize(r.file, &pty.Winsize{Cols: m.Columns, Rows: m.Rows})
			}
			mu.Unlock()
		case "close":
			mu.Lock()
			if r := active[m.SessionID]; r != nil {
				stop(r)
				delete(active, m.SessionID)
			}
			mu.Unlock()
		}
	}
}

func getAgentJSON(ctx context.Context, client *http.Client, endpoint, credential string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result)
}

type agentTask struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Method  string `json:"method"`
	Payload string `json:"payload"`
}

// applyAgentWebsites 默认在 Agent 主机上校验并整体应用网站配置；测试中可替换。
// ConfigDir 留空表示由 WebsiteManager 从 nginx -V 与主配置 include 指令自动检测有效目录。
var applyAgentWebsites = func(ctx context.Context, payload string) error {
	if os.Geteuid() != 0 {
		return errors.New("applying website configuration requires the agent to run as root")
	}
	var websites []types.Website
	if err := json.Unmarshal([]byte(payload), &websites); err != nil {
		return fmt.Errorf("decode website task payload: %w", err)
	}
	return system.WebsiteManager{}.Apply(ctx, websites)
}

// nginxServiceTaskOps 把 Nginx 服务固定任务类型映射到本机执行函数；测试中可替换。
var nginxServiceTaskOps = map[string]func(context.Context) error{
	"nginx.start":     system.StartNginx,
	"nginx.stop":      system.StopNginx,
	"nginx.restart":   system.RestartNginx,
	"nginx.reload":    system.ReloadNginx,
	"nginx.uninstall": system.UninstallNginx,
}

// purgeAgentWebsiteCache 默认在 Agent 主机上删除站点缓存目录的内容，返回删除的文件数；
// 测试中可替换。缓存目录由 Nginx 的 worker 用户持有，与应用配置一样要求 Agent 以 root 运行。
var purgeAgentWebsiteCache = func(ctx context.Context, payload string) (int, error) {
	if os.Geteuid() != 0 {
		return 0, errors.New("purging website cache requires the agent to run as root")
	}
	var request types.WebsiteCachePurge
	if err := json.Unmarshal([]byte(payload), &request); err != nil {
		return 0, fmt.Errorf("decode cache purge task payload: %w", err)
	}
	if strings.TrimSpace(request.Domain) == "" {
		return 0, errors.New("cache purge task payload has no domain")
	}
	return system.WebsiteManager{}.PurgeWebsiteCache(ctx, request.Domain, request.Path)
}

// agentTaskEnv 携带执行任务和回报结果所需的依赖；所有任务处理函数共用。
type agentTaskEnv struct {
	client     *http.Client
	base       string
	credential string
	nodeID     string
	collect    func() (types.Node, error)
}

// agentTaskHandler 执行一种固定任务类型并返回执行错误；
// 终态上报和成功后的心跳刷新由 runAgentTask 统一完成。
type agentTaskHandler func(ctx context.Context, env *agentTaskEnv, task agentTask) error

// agentTaskHandlers 是任务类型到执行函数的注册表；新增固定任务类型时在这里注册。
// 任务类型永远是控制中心预定义的固定操作，不接受用户命令。
var agentTaskHandlers = map[string]agentTaskHandler{
	"nginx.install":                  runNginxInstallAgentTask,
	"nginx.start":                    runNginxServiceAgentTask,
	"nginx.stop":                     runNginxServiceAgentTask,
	"nginx.restart":                  runNginxServiceAgentTask,
	"nginx.reload":                   runNginxServiceAgentTask,
	"nginx.uninstall":                runNginxServiceAgentTask,
	types.AgentTaskWebsiteApply:      runWebsiteApplyAgentTask,
	types.AgentTaskWebsiteCachePurge: runWebsiteCachePurgeAgentTask,
}

// runAgentTask 按注册表分发执行任务：未注册的类型直接上报失败；
// 任务成功时立即用重新采集的节点状态上报心跳，避免控制面等到下一个心跳周期才刷新 Nginx 运行状态；
// 最后统一上报 succeeded/failed 终态。
func runAgentTask(ctx context.Context, client *http.Client, base, credential, nodeID string, task agentTask, collect func() (types.Node, error)) error {
	env := &agentTaskEnv{client: client, base: base, credential: credential, nodeID: nodeID, collect: collect}
	handler, ok := agentTaskHandlers[task.Type]
	if task.ID == "" || !ok {
		return env.reportTaskResult(ctx, task.ID, "failed", "unsupported task")
	}
	status, message := "succeeded", ""
	if err := handler(ctx, env, task); err != nil {
		status, message = "failed", err.Error()
	} else if local, err := env.collect(); err != nil {
		status, message = "failed", err.Error()
	} else {
		local.ID = env.nodeID
		if reportErr := postAgentJSON(ctx, env.client, env.base+"/api/agent/heartbeat", env.credential, local, nil); reportErr != nil {
			fmt.Fprintf(os.Stderr, "report refreshed node state after task %s failed: %v\n", task.ID, reportErr)
		}
	}
	return env.reportTaskResult(ctx, task.ID, status, message)
}

// reportTaskResult 上报任务终态（succeeded/failed）和错误信息。
func (env *agentTaskEnv) reportTaskResult(ctx context.Context, taskID, status, message string) error {
	return postAgentJSON(ctx, env.client, env.base+"/api/agent/tasks/"+url.PathEscape(taskID), env.credential, map[string]string{"status": status, "error": message}, nil)
}

// taskLogWriter 返回把任务输出分块转发给控制中心的回调；转发失败只记录本地日志，不中断任务。
func (env *agentTaskEnv) taskLogWriter(taskID string) func(string) {
	return func(chunk string) {
		logCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := postTaskLog(logCtx, env.client, env.base, env.credential, taskID, chunk); err != nil {
			fmt.Fprintf(os.Stderr, "report task log failed for task %s: %v\n", taskID, err)
		}
	}
}

// runNginxInstallAgentTask 通过包管理器安装 Nginx，安装输出分块转发到任务日志；
// 已安装时跳过安装，结束后复核可执行文件确实存在（卸载成功后不再检测到 nginx 属于预期结果，
// 只有安装任务需要复核）。
func runNginxInstallAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	if task.Method != types.NginxInstallMethodPackageManager {
		return errors.New("unsupported task")
	}
	local, err := env.collect()
	if err != nil {
		return err
	}
	if !local.Nginx.Installed {
		if err := system.InstallNginxWithOutput(ctx, task.Method, env.taskLogWriter(task.ID)); err != nil {
			return err
		}
	}
	if local, err = env.collect(); err != nil {
		return err
	}
	if !local.Nginx.Installed {
		return errors.New("nginx executable was not detected after installation")
	}
	return nil
}

// runNginxServiceAgentTask 执行 Nginx 启动/停止/重启/重载/卸载固定任务；Method 只允许为空。
func runNginxServiceAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	op, ok := nginxServiceTaskOps[task.Type]
	if !ok || task.Method != "" {
		return errors.New("unsupported task")
	}
	local, err := env.collect()
	if err != nil {
		return err
	}
	if !local.Nginx.Installed {
		return errors.New("nginx is not installed")
	}
	return op(ctx)
}

// runWebsiteApplyAgentTask 在 Agent 主机上校验并整体应用控制中心下发的网站配置。
// Method 只记录操作来源（如 create:example.com）供任务日志展示，
// 执行内容始终以重新校验过的 Payload 为准，因此不限制 Method 取值。
func runWebsiteApplyAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	local, err := env.collect()
	if err != nil {
		return err
	}
	if !local.Nginx.Installed {
		return errors.New("nginx is not installed")
	}
	return applyAgentWebsites(ctx, task.Payload)
}

// runWebsiteCachePurgeAgentTask 删除站点缓存目录的内容；Method 只记录操作来源
// （purge:example.com）供任务日志展示，执行内容以 Payload 为准。
// 清除缓存不改变站点配置，因此不触发 nginx -t 与 reload。
func runWebsiteCachePurgeAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	local, err := env.collect()
	if err != nil {
		return err
	}
	if !local.Nginx.Installed {
		return errors.New("nginx is not installed")
	}
	removed, err := purgeAgentWebsiteCache(ctx, task.Payload)
	if err != nil {
		return err
	}
	env.taskLogWriter(task.ID)(fmt.Sprintf("已删除 %d 个缓存文件\n", removed))
	return nil
}

// probeAgentWebsites 读取控制中心下发的网站代理目标，在 Agent 本机探测连通性后上报结果。
// 探测只建立传输层连接（TCP 或 UNIX Socket），不发送应用层请求；节点没有网站时不发起上报。
func probeAgentWebsites(ctx context.Context, client *http.Client, base, credential string) error {
	var response struct {
		Websites []types.Website `json:"websites"`
	}
	if err := getAgentJSON(ctx, client, base+"/api/agent/websites", credential, &response); err != nil {
		return fmt.Errorf("fetch website targets: %w", err)
	}
	if len(response.Websites) == 0 {
		return nil
	}
	results := system.ProbeWebsites(ctx, response.Websites)
	if err := postAgentJSON(ctx, client, base+"/api/agent/websites/reachability", credential, map[string]any{"results": results}, nil); err != nil {
		return fmt.Errorf("report website reachability: %w", err)
	}
	return nil
}

func postTaskLog(ctx context.Context, client *http.Client, base, credential, taskID, chunk string) error {
	body, err := json.Marshal(map[string]string{"chunk": chunk})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, base+"/api/agent/tasks/"+url.PathEscape(taskID)+"/log", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+credential)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	return nil
}

func validateAgentServerURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("--server must be an absolute HTTP(S) URL without credentials, query, or fragment")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// postAgentJSON 在携带凭据时改用 PUT，因为心跳和任务上报接口都是 PUT。
func postAgentJSON(ctx context.Context, client *http.Client, endpoint, credential string, payload any, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if credential != "" {
		req.Header.Set("Authorization", "Bearer "+credential)
		req.Method = http.MethodPut
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server returned %s: %s", resp.Status, strings.TrimSpace(string(data)))
	}
	if result != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(result); err != nil {
			return fmt.Errorf("decode server response: %w", err)
		}
	}
	return nil
}

func readAgentConfig(path string) (agentConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return agentConfig{}, err
	}
	var config agentConfig
	if err := json5.Unmarshal(data, &config); err != nil {
		return agentConfig{}, fmt.Errorf("decode agent config: %w", err)
	}
	if config.Server == "" || ((config.NodeID == "") != (config.Credential == "")) {
		return agentConfig{}, fmt.Errorf("agent config is incomplete")
	}
	return config, nil
}

// writeAgentConfig 以 0600 权限原子写入凭据文件，避免明文凭据被其他用户读取。
func writeAgentConfig(path string, config agentConfig) error {
	data, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(dir, ".agent-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err := temp.Chmod(0o600); err != nil {
		temp.Close()
		return err
	}
	if _, err := temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Sync(); err != nil {
		temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}
