package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"

	acmeops "host-hive/internal/system/acme"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// Agent 端 ssl.*/acme.* 任务执行器：与本机节点的 runLocalSSLTask 保持相同语义。
// 敏感值（DNS 凭据、EAB）由控制中心在领取任务时注入载荷，Agent 不持久化。

func init() {
	agentTaskHandlers[types.AgentTaskAcmeInstall] = runAcmeInstallAgentTask
	agentTaskHandlers[types.AgentTaskAcmeUpgrade] = runAcmeUpgradeAgentTask
	agentTaskHandlers[types.AgentTaskAcmeRenewCheck] = runAcmeRenewCheckAgentTask
	agentTaskHandlers[types.AgentTaskAcmeSettings] = runAcmeSettingsAgentTask
	agentTaskHandlers[types.AgentTaskSSLIssue] = runSSLIssueAgentTask
	agentTaskHandlers[types.AgentTaskSSLRenew] = runSSLRenewAgentTask
	agentTaskHandlers[types.AgentTaskSSLRevoke] = runSSLRevokeAgentTask
	agentTaskHandlers[types.AgentTaskSSLDelete] = runSSLDeleteAgentTask
	agentTaskHandlers[types.AgentTaskSSLDeploy] = runSSLDeployAgentTask
}

// agentAcme 默认使用真实 acme.sh 管理器；测试中可替换。
var agentAcme = acmeops.AcmeManager{}

// reportSSLCertStatuses 把证书解析结果上报控制中心；上报失败只返回错误，由调用方决定如何处理。
func (env *agentTaskEnv) reportSSLCertStatuses(ctx context.Context, results []types.AgentSSLCertStatus) error {
	return postAgentJSON(ctx, env.client, env.base+"/api/agent/ssl/certificates", env.credential,
		map[string]any{"results": results}, nil)
}

func runAcmeInstallAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.AcmeInstallPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	return agentAcme.InstallAcme(ctx, payload, env.taskLogWriter(task.ID))
}

func runAcmeUpgradeAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	return agentAcme.UpgradeAcme(ctx, env.taskLogWriter(task.ID))
}

func runAcmeRenewCheckAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	return agentAcme.RenewCheckAcme(ctx, env.taskLogWriter(task.ID))
}

func runAcmeSettingsAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.AcmeSettingsPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	return agentAcme.ApplyAcmeSettings(ctx, payload)
}

// runSSLIssueAgentTask 执行证书签发：http-auto 先在站点快照中注入 challenge location
// 并整体应用，签发后解析证书文件上报，再按 DeployWebsiteIDs 部署并应用；
// DNS 手动验证第一阶段只上报待添加的 TXT 记录。
func runSSLIssueAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.SSLIssuePayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	log := env.taskLogWriter(task.ID)
	if payload.ValidationMode == types.SSLValidationHTTPAuto && !payload.ManualContinue {
		webroot := acmeops.ResolveChallengeWebroot(payload.Webroot)
		found := false
		for index := range payload.Websites {
			if payload.Websites[index].ID == payload.WebsiteID {
				payload.Websites[index].ChallengeRoot = webroot
				found = true
			}
		}
		if !found {
			return errors.New("HTTP 自动验证的站点不在网站快照中")
		}
		if err := applyAgentWebsites(ctx, marshalAgentWebsites(payload.Websites)); err != nil {
			return fmt.Errorf("写入 challenge 配置失败：%w", err)
		}
		defer func() {
			// 无论签发结果如何都要移除 challenge location；使用不可取消的上下文。
			for index := range payload.Websites {
				payload.Websites[index].ChallengeRoot = ""
			}
			if err := applyAgentWebsites(context.WithoutCancel(ctx), marshalAgentWebsites(payload.Websites)); err != nil {
				log(fmt.Sprintf("移除 challenge 配置失败：%v\n", err))
			}
		}()
	}
	certDir, records, err := agentAcme.IssueCertificate(ctx, payload, log)
	if err != nil {
		return err
	}
	if records != nil {
		// DNS 手动验证第一阶段：上报待添加的 TXT 记录，证书保持签发中。
		return env.reportSSLCertStatuses(ctx, []types.AgentSSLCertStatus{{ID: payload.CertificateID, ChallengeRecords: records}})
	}
	status, parseErr := acmeops.ParseCertificateFiles(certDir)
	if parseErr != nil {
		log(fmt.Sprintf("解析证书文件失败：%v\n", parseErr))
	} else {
		status.ID = payload.CertificateID
		if reportErr := env.reportSSLCertStatuses(ctx, []types.AgentSSLCertStatus{status}); reportErr != nil {
			log(fmt.Sprintf("上报证书状态失败：%v\n", reportErr))
		}
	}
	if len(payload.DeployWebsiteIDs) > 0 {
		ssl := types.WebsiteSSL{Enabled: true, CertID: payload.CertificateID,
			CertPath: filepath.Join(certDir, "fullchain.cer"),
			KeyPath:  filepath.Join(certDir, types.AcmeKeyFileName(payload.Domain))}
		for index := range payload.Websites {
			if slices.Contains(payload.DeployWebsiteIDs, payload.Websites[index].ID) {
				payload.Websites[index].SSL = ssl
				payload.Websites[index].ChallengeRoot = ""
			}
		}
		if err := applyAgentWebsites(ctx, marshalAgentWebsites(payload.Websites)); err != nil {
			return fmt.Errorf("证书已签发，但部署到网站失败：%w", err)
		}
	}
	return nil
}

// runSSLRenewAgentTask 续期证书并重新解析文件上报有效期等信息。
func runSSLRenewAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.SSLActionPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	log := env.taskLogWriter(task.ID)
	if err := agentAcme.RenewCertificate(ctx, payload, log); err != nil {
		return err
	}
	certDir, err := agentAcme.ResolveCertDir(acmeops.DetectAcmeHome(), payload.Domain, sslActionKeyType(payload))
	if err != nil {
		return nil
	}
	status, parseErr := acmeops.ParseCertificateFiles(certDir)
	if parseErr != nil {
		return nil
	}
	status.ID = payload.CertificateID
	if reportErr := env.reportSSLCertStatuses(ctx, []types.AgentSSLCertStatus{status}); reportErr != nil {
		log(fmt.Sprintf("上报证书状态失败：%v\n", reportErr))
	}
	return nil
}

func runSSLRevokeAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.SSLActionPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	return agentAcme.RevokeCertificate(ctx, payload, env.taskLogWriter(task.ID))
}

func runSSLDeleteAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.SSLActionPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	return agentAcme.RemoveCertificate(ctx, payload, env.taskLogWriter(task.ID))
}

// runSSLDeployAgentTask 校验并整体应用 ssl.deploy 载荷中的网站列表（含证书部署或取消部署）。
func runSSLDeployAgentTask(ctx context.Context, env *agentTaskEnv, task agentTask) error {
	var payload types.SSLDeployPayload
	if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
		return errors.New("unsupported task")
	}
	for _, website := range payload.Websites {
		if err := websiteops.ValidateWebsite(website); err != nil {
			return fmt.Errorf("网站 %s 配置无效：%w", website.Domain, err)
		}
	}
	return applyAgentWebsites(ctx, marshalAgentWebsites(payload.Websites))
}

func sslActionKeyType(payload types.SSLActionPayload) string {
	if payload.ECC {
		return types.SSLKeyTypeECC
	}
	return types.SSLKeyTypeRSA
}

// isSSLCertTask 判断任务类型是否会改变节点上的证书文件或 acme.sh 环境。
func isSSLCertTask(taskType string) bool {
	return strings.HasPrefix(taskType, "ssl.") || strings.HasPrefix(taskType, "acme.")
}

// marshalAgentWebsites 把网站快照编码为 applyAgentWebsites 接受的载荷形式。
func marshalAgentWebsites(websites []types.Website) string {
	data, err := json.Marshal(websites)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// reportAgentSSLCertificates 读取控制中心下发的待解析证书引用，在本机解析证书文件后上报结果。
// 与本机节点的采样刷新保持相同节奏：每轮心跳后和每次任务执行结束后各解析一次；
// 节点上没有证书记录时不发起上报。
func reportAgentSSLCertificates(ctx context.Context, client *http.Client, base, credential string) error {
	var response struct {
		Certificates []types.AgentSSLCertRef `json:"certificates"`
	}
	if err := getAgentJSON(ctx, client, base+"/api/agent/ssl/certificates", credential, &response); err != nil {
		return fmt.Errorf("fetch ssl certificate refs: %w", err)
	}
	if len(response.Certificates) == 0 {
		return nil
	}
	home := acmeops.DetectAcmeHome()
	results := make([]types.AgentSSLCertStatus, 0, len(response.Certificates))
	for _, ref := range response.Certificates {
		certDir := ref.CertDir
		if certDir == "" && home != "" {
			certDir = filepath.Join(home, types.AcmeCertDirName(ref.Domain, ref.ECC))
		}
		if certDir == "" {
			results = append(results, types.AgentSSLCertStatus{ID: ref.ID})
			continue
		}
		status, err := acmeops.ParseCertificateFiles(certDir)
		if err != nil {
			results = append(results, types.AgentSSLCertStatus{ID: ref.ID})
			continue
		}
		status.ID = ref.ID
		results = append(results, status)
	}
	if err := postAgentJSON(ctx, client, base+"/api/agent/ssl/certificates", credential,
		map[string]any{"results": results}, nil); err != nil {
		return fmt.Errorf("report ssl certificate statuses: %w", err)
	}
	return nil
}

// maxAgentSSLFileSize 是允许回报的单个证书文件大小上限，与控制中心的限制一致。
const maxAgentSSLFileSize = 1 << 20

// drainAgentSSLFiles 拉取控制中心进行中的证书文件读取请求，读取本机文件后回报内容，
// 供管理员在页面查看/下载证书文件（含私钥）。请求只存在于控制中心内存并会超时作废，
// 因此失败只返回错误由调用方记录；每轮任务长轮询返回后触发一次。
func drainAgentSSLFiles(ctx context.Context, client *http.Client, base, credential string) error {
	var response struct {
		Requests []types.AgentSSLFileRequest `json:"requests"`
	}
	if err := getAgentJSON(ctx, client, base+"/api/agent/ssl/files", credential, &response); err != nil {
		return fmt.Errorf("fetch ssl file requests: %w", err)
	}
	if len(response.Requests) == 0 {
		return nil
	}
	home := acmeops.DetectAcmeHome()
	results := make([]types.AgentSSLFileResult, 0, len(response.Requests))
	for _, request := range response.Requests {
		results = append(results, readAgentSSLFile(request, home))
	}
	if err := postAgentJSON(ctx, client, base+"/api/agent/ssl/files", credential,
		map[string]any{"results": results}, nil); err != nil {
		return fmt.Errorf("report ssl file results: %w", err)
	}
	return nil
}

// readAgentSSLFile 读取单个证书文件：优先使用控制中心下发的路径（来自本节点此前上报的
// 文件列表），其次证书目录 + 文件名，最后按 acme home 与目录规则推导。
func readAgentSSLFile(request types.AgentSSLFileRequest, home string) types.AgentSSLFileResult {
	result := types.AgentSSLFileResult{ID: request.ID}
	if request.File == "" || strings.ContainsAny(request.File, `/\`) || strings.Contains(request.File, "..") {
		result.Error = "文件名无效"
		return result
	}
	path := request.Path
	if path == "" && request.CertDir != "" {
		path = filepath.Join(request.CertDir, request.File)
	}
	if path == "" && home != "" {
		path = filepath.Join(home, types.AcmeCertDirName(request.Domain, request.ECC), request.File)
	}
	if path == "" {
		result.Error = "证书目录未知"
		return result
	}
	info, err := os.Stat(path)
	if err != nil {
		result.Error = "文件不存在或不可读"
		return result
	}
	if info.Size() > maxAgentSSLFileSize {
		result.Error = "文件超出大小限制"
		return result
	}
	data, err := os.ReadFile(path)
	if err != nil {
		result.Error = "文件不存在或不可读"
		return result
	}
	result.Found = true
	result.Content = string(data)
	return result
}
