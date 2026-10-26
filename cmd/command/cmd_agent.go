package command

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/spf13/cobra"
	"github.com/titanous/json5"
)

const agentReportInterval = 30 * time.Second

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

// runAgent 首次运行时用注册令牌换取凭据并写入配置文件，之后循环上报心跳、领取任务；
// 上报失败按指数退避重试，最长 30 秒。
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

	backoff := time.Second
	for {
		node, collectErr := collect()
		if collectErr == nil {
			node.ID = config.NodeID
			if strings.TrimSpace(name) != "" {
				node.Name = strings.TrimSpace(name)
			}
			collectErr = postAgentJSON(ctx, client, base+"/api/agent/heartbeat", config.Credential, node, nil)
			if collectErr == nil {
				var taskResponse struct {
					Task *struct {
						ID     string `json:"id"`
						Type   string `json:"type"`
						Method string `json:"method"`
					} `json:"task"`
				}
				collectErr = getAgentJSON(ctx, client, base+"/api/agent/tasks/next", config.Credential, &taskResponse)
				if collectErr == nil && taskResponse.Task != nil {
					if err := runAgentTask(ctx, client, base, config.Credential, config.NodeID, *taskResponse.Task, collect); err != nil {
						logger.Warn("agent task failed", "task_id", taskResponse.Task.ID, "error", err)
					}
				}
			}
		}
		if collectErr == nil {
			backoff = time.Second
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(agentReportInterval):
			}
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		logger.Warn("agent report failed; retrying", "error", collectErr, "retry_in", backoff)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		if backoff < 30*time.Second {
			backoff *= 2
			if backoff > 30*time.Second {
				backoff = 30 * time.Second
			}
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
	ID     string
	Type   string
	Method string
}

// runAgentTask 处理 nginx.install / nginx.start 任务，执行前先把状态改为 running，结束后上报终态；
// 任务成功时立即用重新采集的节点状态上报心跳，避免控制面等到下一个心跳周期才刷新 Nginx 运行状态。
func runAgentTask(ctx context.Context, client *http.Client, base, credential, nodeID string, task struct {
	ID     string `json:"id"`
	Type   string `json:"type"`
	Method string `json:"method"`
}, collect func() (types.Node, error)) error {
	status, message := "failed", "unsupported task"
	if task.ID == "" || (task.Type != "nginx.install" || task.Method != types.NginxInstallMethodPackageManager) && (task.Type != "nginx.start" || task.Method != "") {
		return postAgentJSON(ctx, client, base+"/api/agent/tasks/"+url.PathEscape(task.ID), credential, map[string]string{"status": status, "error": message}, nil)
	}
	local, err := collect()
	if err == nil && task.Type == "nginx.install" && !local.Nginx.Installed {
		err = system.InstallNginxWithOutput(ctx, task.Method, func(chunk string) {
			logCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if logErr := postTaskLog(logCtx, client, base, credential, task.ID, chunk); logErr != nil {
				fmt.Fprintf(os.Stderr, "report Nginx install log failed for task %s: %v\n", task.ID, logErr)
			}
		})
	}
	if err == nil && task.Type == "nginx.start" {
		if !local.Nginx.Installed {
			err = errors.New("nginx is not installed")
		} else {
			err = system.StartNginx(ctx)
		}
	}
	if err == nil {
		local, err = collect()
	}
	if err == nil && !local.Nginx.Installed {
		err = errors.New("nginx executable was not detected after installation")
	}
	if err != nil {
		message = err.Error()
	} else {
		status, message = "succeeded", ""
		local.ID = nodeID
		if reportErr := postAgentJSON(ctx, client, base+"/api/agent/heartbeat", credential, local, nil); reportErr != nil {
			fmt.Fprintf(os.Stderr, "report refreshed node state after task %s failed: %v\n", task.ID, reportErr)
		}
	}
	return postAgentJSON(ctx, client, base+"/api/agent/tasks/"+url.PathEscape(task.ID), credential, map[string]string{"status": status, "error": message}, nil)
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
