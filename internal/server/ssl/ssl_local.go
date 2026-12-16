package ssl

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"host-hive/internal/storage"
	acmeops "host-hive/internal/system/acme"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// StartLocalTask 在本机节点上异步执行一条 ssl.*/acme.* 任务：登记取消句柄、
// 置为 running、执行、上报终态并回写证书/网站状态。任务日志写入与 Agent 相同的任务表。
func (s *Handler) StartLocalTask(task storage.AgentTask) {
	ctx, cancel := context.WithCancel(context.Background())
	s.sslCancelMu.Lock()
	if s.sslCancels == nil {
		s.sslCancels = map[string]context.CancelFunc{}
	}
	s.sslCancels[task.ID] = cancel
	s.sslCancelMu.Unlock()
	go func() {
		defer func() {
			s.sslCancelMu.Lock()
			delete(s.sslCancels, task.ID)
			s.sslCancelMu.Unlock()
			cancel()
		}()
		started, err := s.store.StartLocalAgentTask(context.Background(), task.NodeID, task.ID)
		if err != nil {
			s.logger.Error("mark local ssl task running", "task_id", task.ID, "error", err)
		}
		if !started && err == nil {
			// 任务在执行开始前已被取消，不再执行。
			return
		}
		logWriter := func(chunk string) {
			if err := s.store.AppendAgentTaskLog(context.Background(), task.NodeID, task.ID, chunk); err != nil {
				s.logger.Warn("append local ssl task log", "task_id", task.ID, "error", err)
			}
		}
		runner := s.TaskRunner
		if runner == nil {
			runner = s.runLocalSSLTask
		}
		err = runner(ctx, task, logWriter)
		if err != nil && ctx.Err() != nil {
			err = errors.New("已取消")
		}
		status, message := types.AgentTaskStatusSucceeded, ""
		if err != nil {
			status, message = types.AgentTaskStatusFailed, err.Error()
		}
		if err := s.store.UpdateAgentTask(context.Background(), task.NodeID, task.ID, status, message); err != nil {
			s.logger.Error("finish local ssl task", "task_id", task.ID, "error", err)
		}
		if err := s.store.CompleteSSLTask(context.Background(), task.NodeID, task.ID); err != nil {
			s.logger.Error("complete local ssl task", "task_id", task.ID, "error", err)
		}
		// 安装/升级/设置会改变本机 acme.sh 环境，立即刷新节点状态。
		if strings.HasPrefix(task.Type, "acme.") {
			if err := s.refreshNode(context.Background()); err != nil {
				s.logger.Warn("refresh local node after acme task", "task_id", task.ID, "error", err)
			}
		}
	}()
}

// cancelLocalSSLTask 中断本机正在执行的 SSL 任务；任务不在本机执行时返回 false。
func (s *Handler) cancelLocalSSLTask(taskID string) bool {
	s.sslCancelMu.Lock()
	defer s.sslCancelMu.Unlock()
	cancel, ok := s.sslCancels[taskID]
	if ok {
		cancel()
	}
	return ok
}

// runLocalSSLTask 是本机 ssl.*/acme.* 任务的默认执行器，按任务类型分发；
// 与 Agent 端的执行器保持相同的语义（Agent 端见 internal/agent/ssl.go）。
func (s *Handler) runLocalSSLTask(ctx context.Context, task storage.AgentTask, log func(string)) error {
	switch task.Type {
	case types.AgentTaskAcmeInstall:
		var payload types.AcmeInstallPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		s.injectAcmeEAB(ctx, task.NodeID, payload.CA, &payload.EABKid, &payload.EABHmac)
		return s.Acme.InstallAcme(ctx, payload, log)
	case types.AgentTaskAcmeUpgrade:
		return s.Acme.UpgradeAcme(ctx, log)
	case types.AgentTaskAcmeRenewCheck:
		return s.Acme.RenewCheckAcme(ctx, log)
	case types.AgentTaskAcmeSettings:
		var payload types.AcmeSettingsPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		s.injectAcmeEAB(ctx, task.NodeID, payload.CA, &payload.EABKid, &payload.EABHmac)
		return s.Acme.ApplyAcmeSettings(ctx, payload)
	case types.AgentTaskSSLIssue:
		var payload types.SSLIssuePayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		if err := s.expandSSLIssuePayload(ctx, task.NodeID, &payload); err != nil {
			return err
		}
		return s.executeSSLIssue(ctx, task.NodeID, payload, log, s.applyWebsites)
	case types.AgentTaskSSLRenew:
		var payload types.SSLActionPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		s.expandSSLActionPayload(ctx, task.NodeID, &payload)
		if err := s.Acme.RenewCertificate(ctx, payload, log); err != nil {
			return err
		}
		s.refreshLocalCert(ctx, task.NodeID, payload)
		return nil
	case types.AgentTaskSSLRevoke:
		var payload types.SSLActionPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		s.expandSSLActionPayload(ctx, task.NodeID, &payload)
		return s.Acme.RevokeCertificate(ctx, payload, log)
	case types.AgentTaskSSLDelete:
		var payload types.SSLActionPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		return s.Acme.RemoveCertificate(ctx, payload, log)
	case types.AgentTaskSSLDeploy:
		var payload types.SSLDeployPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return errors.New("任务载荷无效")
		}
		return applySSLWebsites(ctx, s.applyWebsites, payload)
	}
	return errors.New("unsupported task")
}

// applySSLWebsites 校验并整体应用 ssl.deploy 载荷中的网站列表。
func applySSLWebsites(ctx context.Context, apply func(context.Context, []types.Website) error, payload types.SSLDeployPayload) error {
	for _, website := range payload.Websites {
		if err := websiteops.ValidateWebsite(website); err != nil {
			return fmt.Errorf("网站 %s 配置无效：%w", website.Domain, err)
		}
	}
	return apply(ctx, payload.Websites)
}

// executeSSLIssue 执行签发任务：http-auto 先注入 challenge location 并应用，
// 签发（手动 DNS 第一阶段只输出 TXT 记录），随后解析证书文件、执行自动部署，
// 最后恢复不含 challenge 的配置。apply 注入便于测试。
func (s *Handler) executeSSLIssue(ctx context.Context, nodeID string, payload types.SSLIssuePayload, log func(string), apply func(context.Context, []types.Website) error) error {
	challengeInjected := payload.ValidationMode == types.SSLValidationHTTPAuto && !payload.ManualContinue
	if challengeInjected {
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
		if err := apply(ctx, payload.Websites); err != nil {
			return fmt.Errorf("写入 challenge 配置失败：%w", err)
		}
		defer func() {
			// 无论签发结果如何都要移除 challenge location；使用不可取消的上下文。
			for index := range payload.Websites {
				payload.Websites[index].ChallengeRoot = ""
			}
			if err := apply(context.WithoutCancel(ctx), payload.Websites); err != nil {
				log(fmt.Sprintf("移除 challenge 配置失败：%v\n", err))
			}
		}()
	}
	certDir, records, err := s.Acme.IssueCertificate(ctx, payload, log)
	if err != nil {
		return err
	}
	if records != nil {
		// DNS 手动验证第一阶段：保存待添加的 TXT 记录，证书保持签发中。
		if err := s.store.ApplySSLCertStatus(ctx, nodeID, types.AgentSSLCertStatus{ID: payload.CertificateID, ChallengeRecords: records}); err != nil {
			log(fmt.Sprintf("保存 TXT 记录失败：%v\n", err))
		}
		return nil
	}
	status, parseErr := acmeops.ParseCertificateFiles(certDir)
	if parseErr != nil {
		log(fmt.Sprintf("解析证书文件失败：%v\n", parseErr))
	} else {
		status.ID = payload.CertificateID
		if err := s.store.ApplySSLCertStatus(ctx, nodeID, status); err != nil {
			log(fmt.Sprintf("保存证书状态失败：%v\n", err))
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
		if err := apply(ctx, payload.Websites); err != nil {
			return fmt.Errorf("证书已签发，但部署到网站失败：%w", err)
		}
	}
	return nil
}

// expandSSLIssuePayload 在任务执行前注入敏感值：DNS 凭据明文与 ZeroSSL 的 EAB。
// 数据库中的任务载荷只保存凭据 ID，明文只存在于内存。
func (s *Handler) expandSSLIssuePayload(ctx context.Context, nodeID string, payload *types.SSLIssuePayload) error {
	if payload.CredentialID != "" && len(payload.DNSEnv) == 0 {
		values, err := s.store.GetDNSCredentialSecret(ctx, nodeID, payload.CredentialID)
		if err != nil {
			return fmt.Errorf("读取 DNS API 凭据失败：%w", err)
		}
		payload.DNSEnv = values
	}
	s.injectAcmeEAB(ctx, nodeID, payload.CA, &payload.EABKid, &payload.EABHmac)
	return nil
}

// expandSSLActionPayload 为续期任务注入 DNS 凭据（手动 DNS 验证的强制续期需要）。
func (s *Handler) expandSSLActionPayload(ctx context.Context, nodeID string, payload *types.SSLActionPayload) {
	if payload.CredentialID != "" && len(payload.DNSEnv) == 0 {
		if values, err := s.store.GetDNSCredentialSecret(ctx, nodeID, payload.CredentialID); err == nil {
			payload.DNSEnv = values
		}
	}
}

// injectAcmeEAB 在 CA 为 ZeroSSL 且载荷未携带 EAB 时，从节点 ACME 设置注入。
func (s *Handler) injectAcmeEAB(ctx context.Context, nodeID, ca string, kid, hmac *string) {
	if ca != types.AcmeCAZeroSSL || (*kid != "" && *hmac != "") {
		return
	}
	setting, err := s.store.GetSSLSetting(ctx, nodeID)
	if err != nil {
		return
	}
	if *kid == "" {
		*kid = setting.EABKid
	}
	if *hmac == "" {
		*hmac = setting.EABHmac
	}
}

// refreshLocalCert 在续期成功后立即解析证书文件，刷新有效期等信息。
func (s *Handler) refreshLocalCert(ctx context.Context, nodeID string, payload types.SSLActionPayload) {
	node, err := s.store.GetNode(ctx, nodeID)
	if err != nil || node.Acme.Home == "" {
		return
	}
	certDir := filepath.Join(node.Acme.Home, types.AcmeCertDirName(payload.Domain, payload.ECC))
	status, err := acmeops.ParseCertificateFiles(certDir)
	if err != nil {
		return
	}
	status.ID = payload.CertificateID
	if err := s.store.ApplySSLCertStatus(ctx, nodeID, status); err != nil {
		s.logger.Warn("refresh local certificate after renew", "cert_id", payload.CertificateID, "error", err)
	}
}

// RefreshLocalCertificates 解析本机节点的证书文件并写入数据库，
// 与 Agent 节点的证书状态上报保持相同的刷新节奏（每个采样周期）。
func (s *Handler) RefreshLocalCertificates(ctx context.Context) {
	node, err := s.store.GetNode(ctx, localNodeID)
	if err != nil || !node.Acme.Installed || node.Acme.Home == "" {
		return
	}
	refs, err := s.store.ListAgentSSLCertRefs(ctx, localNodeID)
	if err != nil || len(refs) == 0 {
		return
	}
	results := make([]types.AgentSSLCertStatus, 0, len(refs))
	for _, ref := range refs {
		certDir := ref.CertDir
		if certDir == "" {
			certDir = filepath.Join(node.Acme.Home, types.AcmeCertDirName(ref.Domain, ref.ECC))
		}
		status, err := acmeops.ParseCertificateFiles(certDir)
		if err != nil {
			results = append(results, types.AgentSSLCertStatus{ID: ref.ID})
			continue
		}
		status.ID = ref.ID
		results = append(results, status)
	}
	if err := s.store.SaveSSLCertStatuses(ctx, localNodeID, results); err != nil {
		s.logger.Warn("refresh local ssl certificates", "error", err)
	}
}

// InjectTaskSecrets 在 Agent 领取任务时把敏感值注入 ssl.*/acme.* 载荷：
// DNS 凭据明文与 ZeroSSL 的 EAB 只出现在下发给 Agent 的响应中，不写回数据库。
func (s *Handler) InjectTaskSecrets(ctx context.Context, nodeID string, task *storage.AgentTask) {
	switch task.Type {
	case types.AgentTaskSSLIssue:
		var payload types.SSLIssuePayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return
		}
		if err := s.expandSSLIssuePayload(ctx, nodeID, &payload); err != nil {
			s.logger.Warn("inject ssl issue secrets", "task_id", task.ID, "error", err)
			return
		}
		if data, err := json.Marshal(payload); err == nil {
			task.Payload = string(data)
		}
	case types.AgentTaskSSLRenew:
		var payload types.SSLActionPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return
		}
		s.expandSSLActionPayload(ctx, nodeID, &payload)
		if data, err := json.Marshal(payload); err == nil {
			task.Payload = string(data)
		}
	case types.AgentTaskAcmeInstall:
		var payload types.AcmeInstallPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return
		}
		s.injectAcmeEAB(ctx, nodeID, payload.CA, &payload.EABKid, &payload.EABHmac)
		if data, err := json.Marshal(payload); err == nil {
			task.Payload = string(data)
		}
	case types.AgentTaskAcmeSettings:
		var payload types.AcmeSettingsPayload
		if err := json.Unmarshal([]byte(task.Payload), &payload); err != nil {
			return
		}
		s.injectAcmeEAB(ctx, nodeID, payload.CA, &payload.EABKid, &payload.EABHmac)
		if data, err := json.Marshal(payload); err == nil {
			task.Payload = string(data)
		}
	}
}
