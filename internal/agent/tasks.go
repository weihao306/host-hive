package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	nginxops "host-hive/internal/system/nginx"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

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
	return websiteops.WebsiteManager{}.Apply(ctx, websites)
}

// nginxServiceTaskOps 把 Nginx 服务固定任务类型映射到本机执行函数；测试中可替换。
var nginxServiceTaskOps = map[string]func(context.Context) error{
	"nginx.start":     nginxops.StartNginx,
	"nginx.stop":      nginxops.StopNginx,
	"nginx.restart":   nginxops.RestartNginx,
	"nginx.reload":    nginxops.ReloadNginx,
	"nginx.uninstall": nginxops.UninstallNginx,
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
	return websiteops.WebsiteManager{}.PurgeWebsiteCache(ctx, request.Domain, request.Path)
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
		return env.reportTaskResult(ctx, task.ID, types.AgentTaskStatusFailed, "unsupported task")
	}
	status, message := types.AgentTaskStatusSucceeded, ""
	if err := handler(ctx, env, task); err != nil {
		status, message = types.AgentTaskStatusFailed, err.Error()
	} else if local, err := env.collect(); err != nil {
		status, message = types.AgentTaskStatusFailed, err.Error()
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
		if err := nginxops.InstallNginxWithOutput(ctx, task.Method, env.taskLogWriter(task.ID)); err != nil {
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
