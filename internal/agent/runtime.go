package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	hostinfo "host-hive/internal/system/host"
	"host-hive/pkg/types"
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

type Config struct {
	Server     string `json:"server"`
	NodeID     string `json:"node_id"`
	Credential string `json:"credential"`
	Token      string `json:"token,omitempty"`
	Name       string `json:"name,omitempty"`
// metrics_database 是可选 node-local monitoring history file override（stage 3）, empty keeps the built-in default.
MetricsDatabase string `json:"metrics_database,omitempty"`
}

// Run 首次运行时用注册令牌换取凭据并写入配置文件，之后并行运行上报、任务和文件通道：
// 心跳与连通性探测按 30 秒周期上报，任务通过长轮询即时领取；
// 任一请求失败都按指数退避重试，最长 30 秒。monitoringHistoryDatabase 可选 override of the node-local metrics database path (empty → config metrics_database → built-in default). It opens after credentials are ready; an unusable path degrades with a warning (history collection paused until restart) instead of failing startup: enrollment, heartbeats, tasks and terminal must survive it.
func Run(ctx context.Context, serverURL, enrollmentToken, name, configPath, monitoringHistoryDatabase string, logger *slog.Logger, collect func() (types.Node, error)) error {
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
		collect = hostinfo.LocalNode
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
		config = Config{Server: base, NodeID: response.NodeID, Credential: response.Credential, MetricsDatabase: config.MetricsDatabase}
		if err := writeAgentConfig(configPath, config); err != nil {
			return fmt.Errorf("save agent credentials: %w", err)
		}
		logger.Info("agent enrolled", "node_id", config.NodeID, "config", configPath)
	} else if config.Server != base {
		return fmt.Errorf("configured server %q does not match --server %q", config.Server, base)
	}
	// Node-local monitoring history (stage 3): one collected node feeds the heartbeat
	// and the node's own history store every cycle; MonitorSetting stays in the
	// control-center database, mirrored over the pull channel. Degrade on an unusable
	// path: warn once, collection paused until restart — startup survives.
	database := monitoringHistoryDatabase
	if database == "" {
		database = config.MetricsDatabase
	}
	effectivePath := defaultAgentMetricsDatabase
	if database != "" {
		effectivePath = database
	}
	var monitoring *AgentMonitoring
	opened, metricsPath, openErr := openAgentMetrics(config.NodeID, database)
	if openErr != nil {
		logger.Warn("agent monitoring history unavailable; collection paused until restart", "database", effectivePath, "error", openErr)
	} else {
		monitoring = opened
		logger.Info("agent metrics database opened", "path", metricsPath)
	}
	go runAgentTerminal(ctx, base, config.Credential, config.NodeID, logger)

	// 心跳与任务领取拆成两个循环：心跳按固定周期上报，任务用长轮询即时领取，
	// 网站编辑等操作因此不必等到下一个心跳周期才有结果。
	var loops sync.WaitGroup
	loops.Add(4)
	monitoringWake := make(chan struct{}, 1)
	wakeMonitoring := func() {
		select {
		case monitoringWake <- struct{}{}:
		default:
		}
	}
	wakeMonitoring()
	go func() {
		defer loops.Done()
		runAgentMonitoringLoop(ctx, client, base, config.Credential, monitoring, monitoringWake, logger)
	}()
	go func() {
		defer loops.Done()
		runAgentFiles(ctx, base, config.Credential, logger)
	}()
	go func() {
		defer loops.Done()
		runAgentReportLoop(ctx, client, base, config.Credential, config.NodeID, name, collect, monitoring, wakeMonitoring, logger)
	}()
	go func() {
		defer loops.Done()
		runAgentTaskLoop(ctx, client, base, config.Credential, config.NodeID, collect, monitoring, wakeMonitoring, logger)
	}()
	loops.Wait()
	if monitoring != nil {
		monitoring.Close()
	}
	return nil
}

// runAgentReportLoop 每 30 秒采集并上报一次本机状态，成功后重新探测网站代理目标的连通性；
// 采集或上报失败按指数退避重试，最长 30 秒。监控历史 append joins the same cycle on the
// same collected node (one collection, two destinations); the first iteration is
// the immediate sample at startup; a disabled switch skips the append.
func runAgentReportLoop(ctx context.Context, client *http.Client, base, credential, nodeID, name string, collect func() (types.Node, error), monitoring *AgentMonitoring, wakeMonitoring func(), logger *slog.Logger) {
	backoff := time.Second
	for {
		node, err := collect()
		if err == nil {
			node.ID = nodeID
			if strings.TrimSpace(name) != "" {
				node.Name = strings.TrimSpace(name)
			}
			// Local history first: it works while the center is unreachable; a failing
			// append only logs and never changes heartbeat retry pacing.
			sampledAt := time.Now().UTC()
			if monitoring != nil {
				if mErr := monitoring.record(ctx, node, sampledAt); mErr != nil {
					logger.Warn("agent metric history append failed", "error", mErr)
				}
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
				wakeMonitoring()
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
func runAgentTaskLoop(ctx context.Context, client *http.Client, base, credential, nodeID string, collect func() (types.Node, error), monitoring *AgentMonitoring, wakeMonitoring func(), logger *slog.Logger) {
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
		wakeMonitoring()
		// 控制中心的证书文件查看/下载请求随任务长轮询的唤醒一起送达：
		// 每轮领取返回后（含被唤醒但无任务时）拉取并回报一次，页面不必等待心跳周期。
		if fileErr := drainAgentSSLFiles(ctx, client, base, credential); fileErr != nil {
			logger.Warn("ssl file request drain failed", "error", fileErr)
		}
		if emailErr := drainAgentAlertEmails(ctx, client, base, credential, nodeID, monitoring); emailErr != nil {
			logger.Warn("alert email request drain failed", "error", emailErr)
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
