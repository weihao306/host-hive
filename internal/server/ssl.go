package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

// sslDomainPattern 校验证书域名：至少两个标签的合法主机名，允许前缀泛域名 *.example.com。
var sslDomainPattern = regexp.MustCompile(`^(\*\.)?[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)

var sslEmailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// maxSSLCertificates 限制单节点的证书记录数量，与网站数量保持同一量级。
const maxSSLCertificates = 200

// maxSSLAltDomains 限制单张证书的附加域名数量，与申请页文案一致。
const maxSSLAltDomains = 100

// GetSSLOverview 返回节点 SSL 证书页的全部数据。
//
// @Summary 获取节点 SSL 证书总览
// @Description 返回节点的 acme.sh 环境状态、全部证书记录和状态统计。证书的有效期与
// @Description 文件信息由节点解析证书文件后上报（每 30 秒），expires_in_days 由服务端计算。
// @Description task_id 是证书最近一个 ssl.* 任务，供页面轮询与取消。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.SSLOverview
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取证书数据"
// @Router /api/nodes/{id}/ssl [get]
func (s *Server) GetSSLOverview(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	certs, err := s.store.ListSSLCertificates(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书数据"})
		return
	}
	c.JSON(http.StatusOK, types.SSLOverview{
		Acme:         node.Acme,
		Certificates: certs,
		Stats:        sslStats(certs),
	})
}

// sslStats 计算证书状态统计：有效/即将到期/已到期按到期时间派生（30 天阈值）。
func sslStats(certs []types.SSLCertificate) types.SSLStats {
	stats := types.SSLStats{Total: len(certs)}
	for _, cert := range certs {
		switch cert.Status {
		case types.SSLCertIssuing:
			stats.Issuing++
		case types.SSLCertFailed:
			stats.Failed++
		case types.SSLCertActive:
			if cert.NotAfter == nil {
				stats.Valid++
				continue
			}
			days := int(time.Until(*cert.NotAfter).Hours() / 24)
			switch {
			case days < 0:
				stats.Expired++
			case days <= 30:
				stats.Expiring++
			default:
				stats.Valid++
			}
		}
	}
	return stats
}

// GetSSLCertificate 返回单张证书的详情。
//
// @Summary 获取证书详情
// @Description 返回一张证书的完整信息：状态、有效期、序列号、指纹、签发参数、
// @Description 部署的网站列表、DNS 手动验证的 TXT 记录和最近任务 ID。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID，形如 cert_ 前缀"
// @Success 200 {object} types.SSLCertificate
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Router /api/nodes/{id}/ssl/certificates/{certID} [get]
func (s *Server) GetSSLCertificate(c *gin.Context) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书"})
		return
	}
	c.JSON(http.StatusOK, cert)
}

// IssueSSLCertificate 申请一张新证书。
//
// @Summary 申请 SSL 证书
// @Description 校验签发参数后创建证书记录（状态 issuing）并排队 ssl.issue 任务：
// @Description 本机节点由控制中心异步执行，Agent 节点由 Agent 领取执行，均返回 202 与 task_id。
// @Description http-auto 需要 website_id 指定写入 challenge location 的站点；webroot 需要绝对路径；
// @Description dns 自动验证需要 credential_id 或 credential_values 提供服务商 API 凭据；
// @Description 泛域名只能使用 DNS 验证。凭据明文不写入任务载荷，由控制中心在领取/执行时注入。
// @Description 节点未安装 acme.sh、同域名证书已存在或参数非法时返回相应错误。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body types.SSLIssueInput true "签发参数"
// @Success 202 {object} sslIssueResponse "任务已受理，task_id 为 ssl.issue 任务"
// @Failure 400 {object} apiError "参数校验失败，error 说明原因"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或引用的网站、凭据不存在"
// @Failure 409 {object} apiError "该节点已存在同名证书记录，或 acme.sh 未安装"
// @Failure 422 {object} apiError "HTTP 验证要求 Nginx 正在运行"
// @Router /api/nodes/{id}/ssl/certificates [post]
func (s *Server) IssueSSLCertificate(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "请先安装 acme.sh"})
		return
	}
	var input types.SSLIssueInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	setting, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	// acme.sh 需要 ACME 账户邮箱；未配置时先在「ACME 设置」中填写。
	if strings.TrimSpace(setting.Email) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先在「ACME 设置」中填写账户邮箱"})
		return
	}
	websites, err := s.store.ListWebsites(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站数据"})
		return
	}
	cert, payload, status, message := s.buildSSLIssue(c.Request.Context(), node, input, setting, websites)
	if cert.ID == "" {
		c.JSON(status, gin.H{"error": message})
		return
	}
	// 签发时直接输入的 DNS 凭据转换为加密保存的凭据记录：任务载荷只保存凭据 ID，
	// 明文在领取/执行时注入，数据库任务记录不保存明文。
	if len(payload.DNSEnv) > 0 {
		credential, err := s.store.CreateSSLDNSCredential(c.Request.Context(), nodeID, payload.DNSProvider,
			"签发 "+cert.Domain, payload.DNSEnv)
		if err != nil {
			s.logger.Error("create ephemeral dns credential", "node_id", nodeID, "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 DNS 凭据"})
			return
		}
		payload.CredentialID = credential.ID
		payload.DNSEnv = nil
		cert.DNSCredentialID = credential.ID
	}
	var count int64
	if err := s.store.CountSSLCertificates(c.Request.Context(), nodeID, &count); err == nil && count >= maxSSLCertificates {
		c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("证书数量超出限制（最多 %d 张）", maxSSLCertificates)})
		return
	}
	if err := s.store.CreateSSLCertificate(c.Request.Context(), cert); err != nil {
		if errors.Is(err, storage.ErrSSLCertExists) {
			c.JSON(http.StatusConflict, gin.H{"error": "该节点已存在同名证书记录"})
			return
		}
		s.logger.Error("create ssl certificate", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存证书记录"})
		return
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLIssue,
		types.SSLTaskMethod(types.SSLOpIssue, cert.Domain), payload)
	if err != nil {
		// 任务排队失败时回收证书记录，避免留下永远不会执行的 issuing 记录。
		_ = s.store.DeleteSSLCertificate(context.Background(), nodeID, cert.ID)
		c.JSON(status, gin.H{"error": message})
		return
	}
	cert.TaskID = task.ID
	c.JSON(http.StatusAccepted, gin.H{"certificate": cert, "task_id": task.ID})
}

type sslIssueResponse struct {
	Certificate types.SSLCertificate `json:"certificate"`
	TaskID      string               `json:"task_id"`
}

// buildSSLIssue 校验签发参数并构造证书记录与任务载荷；失败时返回 HTTP 状态码与原因。
func (s *Server) buildSSLIssue(ctx context.Context, node types.Node, input types.SSLIssueInput, setting types.SSLSetting, websites []types.Website) (types.SSLCertificate, types.SSLIssuePayload, int, string) {
	domain := strings.ToLower(strings.TrimSpace(input.Domain))
	if !sslDomainPattern.MatchString(domain) || len(domain) > 253 {
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "域名无效"
	}
	altDomains := make([]string, 0, len(input.AltDomains))
	seen := map[string]bool{domain: true}
	wildcard := strings.HasPrefix(domain, "*.")
	for _, alt := range input.AltDomains {
		alt = strings.ToLower(strings.TrimSpace(alt))
		if alt == "" || seen[alt] {
			continue
		}
		if !sslDomainPattern.MatchString(alt) {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, fmt.Sprintf("附加域名 %q 无效", alt)
		}
		seen[alt] = true
		altDomains = append(altDomains, alt)
		if strings.HasPrefix(alt, "*.") {
			wildcard = true
		}
	}
	if len(altDomains) > maxSSLAltDomains {
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, fmt.Sprintf("附加域名数量超出限制（最多 %d 个）", maxSSLAltDomains)
	}
	keyType := input.KeyType
	if keyType == "" {
		keyType = setting.DefaultKeyType
	}
	if keyType != types.SSLKeyTypeECC && keyType != types.SSLKeyTypeRSA {
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "密钥类型只支持 ecc 或 rsa"
	}
	ca := input.CA
	if ca == "" {
		ca = setting.DefaultCA
	}
	if ca != types.AcmeCALetsEncrypt && ca != types.AcmeCAZeroSSL {
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "证书机构只支持 letsencrypt 或 zerossl"
	}
	if ca == types.AcmeCAZeroSSL && setting.EABHmac == "" {
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "ZeroSSL 需要先在「ACME 设置」中配置 EAB"
	}
	mode := input.ValidationMode
	if mode == "" {
		mode = setting.DefaultValidation
	}
	if wildcard && mode != types.SSLValidationDNS {
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "泛域名只能使用 DNS 验证"
	}
	payload := types.SSLIssuePayload{
		Domain: domain, AltDomains: altDomains, KeyType: keyType, CA: ca,
		Email: setting.Email, ValidationMode: mode,
	}
	cert := types.SSLCertificate{
		ID: newSSLCertID(), NodeID: node.ID, Domain: domain, AltDomains: altDomains,
		Status: types.SSLCertIssuing, KeyType: keyType, CA: ca,
		ValidationMode: mode, AutoRenew: true, RenewDays: 30,
		Deployments: []types.SSLDeployment{},
		CreatedAt:   time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if input.AutoRenew != nil {
		cert.AutoRenew = *input.AutoRenew
	}
	if setting.AutoRenew && input.AutoRenew == nil {
		cert.AutoRenew = setting.AutoRenew
	}
	if input.RenewDays > 0 {
		cert.RenewDays = input.RenewDays
	} else if setting.RenewDays > 0 {
		cert.RenewDays = setting.RenewDays
	}
	switch mode {
	case types.SSLValidationHTTPAuto:
		site := findWebsiteByID(websites, input.WebsiteID)
		if site == nil {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusNotFound, "HTTP 自动验证需要选择本节点上已存在的网站"}
		if !strings.EqualFold(site.Domain, domain) {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "所选网站的域名与证书主域名不一致"}
		if system.HasCustomConfig(*site) {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "使用自定义配置文件的站点不能作为 HTTP 自动验证站点"}
		if !node.Nginx.Running {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusUnprocessableEntity, "HTTP 验证要求 Nginx 正在运行"}
		payload.WebsiteID = site.ID
		payload.Webroot = system.ResolveChallengeWebroot("")
	case types.SSLValidationWebroot:
		webroot := strings.TrimSpace(input.Webroot)
		if !filepath.IsAbs(webroot) || strings.Contains(webroot, "..") {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "Webroot 必须是绝对路径"}
		if !node.Nginx.Running {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusUnprocessableEntity, "HTTP 验证要求 Nginx 正在运行"}
		payload.Webroot = webroot
		cert.Webroot = webroot
	case types.SSLValidationStandalone:
		payload.StandalonePort = 80
		cert.StandalonePort = 80
	case types.SSLValidationDNS:
		provider := input.DNSProvider
		if provider == "" {
			provider = setting.DNSProviderID
		}
		if types.FindDNSProvider(provider) == nil {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "DNS 服务商不在支持列表中"}
		dnsMode := input.DNSMode
		if dnsMode == "" {
			dnsMode = types.SSLDNSModeAuto
		}
		if dnsMode != types.SSLDNSModeAuto && dnsMode != types.SSLDNSModeManual {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "TXT 记录写入方式只支持 auto 或 manual"}
		payload.DNSProvider = provider
		payload.DNSMode = dnsMode
		cert.DNSProvider, cert.DNSMode = provider, dnsMode
		alias := strings.ToLower(strings.TrimSpace(input.ChallengeAlias))
		if alias != "" {
			if !sslDomainPattern.MatchString(alias) {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "挑战别名域名无效"}
			payload.ChallengeAlias = alias
			cert.ChallengeAlias = alias
		}
		if dnsMode == types.SSLDNSModeAuto {
			if len(input.CredentialValues) > 0 {
				if err := validateCredentialValues(provider, input.CredentialValues); err != nil {
					return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, err.Error()}
				payload.DNSEnv = input.CredentialValues
			} else {
				credentialID := input.CredentialID
				if credentialID == "" {
					credentialID = setting.DNSCredentialID
				}
				if credentialID == "" {
					return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "DNS 自动验证需要 API 凭据"}
				if _, err := s.store.GetDNSCredentialSecret(ctx, node.ID, credentialID); err != nil {
					return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusNotFound, "DNS API 凭据不存在"}
				payload.CredentialID = credentialID
				cert.DNSCredentialID = credentialID
			}
		}
	default:
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "不支持的验证方式"}
	// 自动部署的网站：必须存在、域名被证书覆盖且未使用自定义配置。
	if len(input.DeployWebsiteIDs) > 0 {
		ids := make([]string, 0, len(input.DeployWebsiteIDs))
		for _, id := range input.DeployWebsiteIDs {
			site := findWebsiteByID(websites, id)
			if site == nil {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusNotFound, fmt.Sprintf("网站 %s 不存在", id)}
			if !types.SSLCertificateMatchesDomain(domain, altDomains, site.Domain) {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, fmt.Sprintf("网站 %s 的域名不在证书覆盖范围内", site.Domain)}
			if system.HasCustomConfig(*site) {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, fmt.Sprintf("网站 %s 使用自定义配置文件，不能自动部署", site.Domain)}
			ids = append(ids, id)
		}
		payload.DeployWebsiteIDs = ids
		cert.DeployWebsiteIDs = ids
	}
	payload.CertificateID = cert.ID
	// 任务载荷携带排队时的完整网站快照：challenge 注入与签发后部署都基于它。
	payload.Websites = websites
	return cert, payload, 0, ""
}

// RenewSSLCertificate 立即续期一张证书。
//
// @Summary 立即续期证书
// @Description 排队 ssl.renew 任务（acme.sh --renew --force），续期成功后 acme.sh 按登记的
// @Description 部署路径更新证书文件并执行 nginx reload。DNS 手动验证的证书需要 TXT 记录仍然有效。
// @Description 已吊销的证书不能续期。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书已吊销，或存在未完成的证书任务"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/renew [post]
func (s *Server) RenewSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLRenew, types.SSLOpRenew, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status == types.SSLCertRevoked {
			return nil, http.StatusConflict, "证书已吊销，不能续期"}
		if cert.Status == types.SSLCertIssuing {
			return nil, http.StatusConflict, "证书正在签发中"}
		payload := types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain,
			ECC: cert.KeyType != types.SSLKeyTypeRSA, Force: true}
		if cert.ValidationMode == types.SSLValidationDNS && cert.DNSMode == types.SSLDNSModeManual {
			payload.DNSMode = types.SSLDNSModeManual
			payload.CredentialID = cert.DNSCredentialID
		}
		return payload, 0, ""
	})
}

// ReissueSSLCertificate 使用原有签发参数重新签发同一张证书。
//
// @Summary 重新签发证书
// @Description 复用证书记录保存的签发参数重新排队 ssl.issue 任务，记录回到 issuing 状态。
// @Description 重复签发受 CA 速率限制（Let's Encrypt 同域名重复证书每周 5 张）。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书正在签发中"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/reissue [post]
func (s *Server) ReissueSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLIssue, types.SSLOpReissue, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status == types.SSLCertIssuing {
			return nil, http.StatusConflict, "证书正在签发中"}
		payload, status, message := s.reissuePayload(c.Request.Context(), cert)
		if status != 0 {
			return nil, status, message}
		return payload, 0, ""
	}, func(cert *types.SSLCertificate) {
		// 记录回到签发中并清空旧错误，等待任务结果与证书文件上报。
		cert.Status = types.SSLCertIssuing
		cert.Error = ""
	})
}

// reissuePayload 按证书记录保存的签发参数重建 ssl.issue 载荷（重新签发/手动继续共用）。
func (s *Server) reissuePayload(ctx context.Context, cert types.SSLCertificate) (types.SSLIssuePayload, int, string) {
	node, err := s.store.GetNode(ctx, cert.NodeID)
	if err != nil {
		return types.SSLIssuePayload{}, http.StatusNotFound, "节点不存在"}
	if !node.Acme.Installed {
		return types.SSLIssuePayload{}, http.StatusConflict, "请先安装 acme.sh"}
	setting, err := s.store.GetSSLSetting(ctx, cert.NodeID)
	if err != nil {
		return types.SSLIssuePayload{}, http.StatusInternalServerError, "无法读取 ACME 设置"}
	websites, err := s.store.ListWebsites(ctx, cert.NodeID)
	if err != nil {
		return types.SSLIssuePayload{}, http.StatusInternalServerError, "无法读取网站数据"}
	payload := types.SSLIssuePayload{
		CertificateID: cert.ID, Domain: cert.Domain, AltDomains: cert.AltDomains,
		KeyType: cert.KeyType, CA: cert.CA, Email: setting.Email,
		ValidationMode: cert.ValidationMode, Webroot: cert.Webroot,
		StandalonePort: cert.StandalonePort, DNSProvider: cert.DNSProvider,
		DNSMode: cert.DNSMode, CredentialID: cert.DNSCredentialID,
		ChallengeAlias: cert.ChallengeAlias, DeployWebsiteIDs: deployedWebsiteIDs(cert),
		Websites:       websites,
	}
	if payload.CA == "" {
		payload.CA = setting.DefaultCA
	}
	if payload.KeyType == "" {
		payload.KeyType = setting.DefaultKeyType
	}
	if cert.ValidationMode == types.SSLValidationHTTPAuto {
		site := findWebsiteByDomain(websites, cert.Domain)
		if site == nil {
			return types.SSLIssuePayload{}, http.StatusNotFound, "HTTP 自动验证的站点已不存在"}
		payload.WebsiteID = site.ID
		payload.Webroot = system.ResolveChallengeWebroot("")
	}
	return payload, 0, ""
}

// deployedWebsiteIDs 返回证书当前部署到的网站 ID，重新签发成功后自动重新部署。
func deployedWebsiteIDs(cert types.SSLCertificate) []string {
	ids := make([]string, 0, len(cert.Deployments))
	for _, deployment := range cert.Deployments {
		ids = append(ids, deployment.WebsiteID)
	}
	return ids
}

// ContinueSSLCertificate 继续 DNS 手动验证的签发（TXT 记录已添加）。
//
// @Summary 继续手动 DNS 签发
// @Description DNS 手动验证的第二阶段：排队 ssl.issue 任务（manual_continue），
// @Description acme.sh 校验已添加的 TXT 记录并完成签发。只适用于签发中且为手动 DNS
// @Description 验证的证书。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书不是手动 DNS 验证的签发中状态"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/continue [post]
func (s *Server) ContinueSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLIssue, types.SSLOpIssue, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status != types.SSLCertIssuing || cert.ValidationMode != types.SSLValidationDNS || cert.DNSMode != types.SSLDNSModeManual {
			return nil, http.StatusConflict, "只有手动 DNS 验证的签发中证书可以继续签发"}
		payload, status, message := s.reissuePayload(c.Request.Context(), cert)
		if status != 0 {
			return nil, status, message}
		payload.ManualContinue = true
		return payload, 0, ""
	})
}

// RevokeSSLCertificate 向 CA 吊销证书。
//
// @Summary 吊销证书
// @Description 排队 ssl.revoke 任务向 CA 吊销证书；吊销不可撤销，成功后证书状态转为
// @Description revoked，已部署的网站配置不会被自动修改。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书已吊销或尚未签发成功"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/revoke [post]
func (s *Server) RevokeSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLRevoke, types.SSLOpRevoke, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status == types.SSLCertRevoked {
			return nil, http.StatusConflict, "证书已吊销"}
		if cert.Status != types.SSLCertActive {
			return nil, http.StatusConflict, "只有已签发的证书可以吊销"}
		return types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain,
			ECC: cert.KeyType != types.SSLKeyTypeRSA}, 0, ""
	})
}

// DeleteSSLCertificate 删除证书记录并清理节点上的证书文件。
//
// @Summary 删除证书
// @Description 删除证书记录并排队 ssl.delete 任务清理节点上的 acme.sh 证书记录与证书目录；
// @Description 已部署网站的 SSL 配置同时被清除并排队配置应用。删除只清理记录与文件，
// @Description 不向 CA 吊销。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "记录已删除，清理任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书正在签发中，请先取消任务"
// @Router /api/nodes/{id}/ssl/certificates/{certID} [delete]
func (s *Server) DeleteSSLCertificate(c *gin.Context) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书"})
		return
	}
	if cert.Status == types.SSLCertIssuing {
		c.JSON(http.StatusConflict, gin.H{"error": "证书正在签发中，请先取消签发任务"})
		return
	}
	payload := types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain,
		ECC: cert.KeyType != types.SSLKeyTypeRSA}
	if err := s.store.DeleteSSLCertificate(c.Request.Context(), nodeID, certID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法删除证书记录"})
		return
	}
	// 已部署的网站：清除 SSL 配置并排队一次配置应用，避免 Nginx 引用已删除的证书文件。
	if len(cert.Deployments) > 0 {
		websiteIDs := deployedWebsiteIDs(cert)
		deployPayload, err := s.buildDeployPayload(c.Request.Context(), node, cert, websiteIDs, true)
		if err == nil {
			if task, _, _, qErr := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLDeploy,
				types.SSLTaskMethod(types.SSLOpUndeploy, cert.Domain), deployPayload); qErr == nil {
				_ = task
			}
		}
		// 证书记录即将删除，ssl.deploy 任务的结果回写找不到记录；网站的 SSL 配置列在这里直接清除。
		if err := s.store.ClearWebsitesSSL(c.Request.Context(), nodeID, websiteIDs); err != nil {
			s.logger.Warn("clear website ssl after cert delete", "node_id", nodeID, "error", err)
		}
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLDelete,
		types.SSLTaskMethod(types.SSLOpDelete, cert.Domain), payload)
	if err != nil {
		s.logger.Warn("queue ssl delete task", "node_id", nodeID, "cert_id", certID, "error", err)
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "deleted", "task_id": task.ID})
}

// CancelSSLCertificateTask 取消证书的未完成任务。
//
// @Summary 取消证书任务
// @Description 取消证书最近一个 ssl.* 任务：仍在排队时直接标记为已取消；本机节点正在执行的
// @Description 任务会被中断。签发任务取消后证书记录转为 failed。Agent 节点已领取执行的任务
// @Description 无法取消，返回 409。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 200 {object} apiStatus "已取消"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或任务不存在"
// @Failure 409 {object} apiError "任务已在执行中或已结束，无法取消"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/cancel [post]
func (s *Server) CancelSSLCertificateTask(c *gin.Context) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书"})
		return
	}
	if cert.TaskID == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有可取消的任务"})
		return
	}
	task, err := s.store.GetAgentTask(c.Request.Context(), nodeID, cert.TaskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有可取消的任务"})
		return
	}
	if task.Status == "queued" {
		cancelled, err := s.store.CancelQueuedAgentTask(c.Request.Context(), nodeID, task.ID)
		if err != nil || !cancelled {
			c.JSON(http.StatusConflict, gin.H{"error": "任务已在执行中，无法取消"})
			return
		}
	} else if task.Status == "running" {
		if !s.cancelLocalSSLTask(task.ID) {
			c.JSON(http.StatusConflict, gin.H{"error": "任务已在执行中，无法取消"})
			return
		}
	} else {
		c.JSON(http.StatusConflict, gin.H{"error": "任务已结束，无法取消"})
		return
	}
	// 签发任务被取消：记录转为 failed，避免停留在 issuing。
	if task.Type == types.AgentTaskSSLIssue && cert.Status == types.SSLCertIssuing {
		cert.Status = types.SSLCertFailed
		cert.Error = "已取消"
		_ = s.store.UpdateSSLCertificate(c.Request.Context(), cert)
	}
	c.JSON(http.StatusOK, gin.H{"status": "cancelled"})
}

type sslTaskResponse struct {
	Status string `json:"status"`
	TaskID string `json:"task_id"`
}

// runSSLCertAction 是 renew/revoke/reissue/continue 的公共流程：读取证书、构造载荷、
// 排队任务；beforeQueue 在排队前调整证书记录（如重新签发回到 issuing）。
func (s *Server) runSSLCertAction(c *gin.Context, taskType, op string, build func(cert types.SSLCertificate) (any, int, string), beforeQueue ...func(cert *types.SSLCertificate)) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "请先安装 acme.sh"})
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书"})
		return
	}
	payload, status, message := build(cert)
	if status != 0 {
		c.JSON(status, gin.H{"error": message})
		return
	}
	for _, hook := range beforeQueue {
		hook(&cert)
		cert.UpdatedAt = time.Now().UTC()
		if err := s.store.UpdateSSLCertificate(c.Request.Context(), cert); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法更新证书记录"})
			return
		}
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, taskType, types.SSLTaskMethod(op, cert.Domain), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// queueSSLTask 按节点类型排队任务：本机节点创建本地任务并异步执行，
// Agent 节点创建 Agent 任务并唤醒长轮询。
func (s *Server) queueSSLTask(ctx context.Context, node types.Node, taskType, method string, payload any) (storage.AgentTask, int, string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return storage.AgentTask{}, http.StatusInternalServerError, "无法生成任务载荷", err
	}
	if len(data) > 256<<10 {
		return storage.AgentTask{}, http.StatusRequestEntityTooLarge, "任务载荷超出限制", errors.New("payload too large")
	}
	params := storage.AgentTaskParams{NodeID: node.ID, Type: taskType, Method: method, Payload: string(data)}
	if node.ConnectionType == "local" {
		task, err := s.store.CreateLocalAgentTask(ctx, params)
		if err != nil {
			return storage.AgentTask{}, http.StatusInternalServerError, "无法创建任务", err
		}
		s.startLocalSSLTask(task)
		return task, 0, "", nil
	}
	task, err := s.store.CreateAgentTask(ctx, params)
	if err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) || errors.Is(err, storage.ErrNodeInactive) {
			return storage.AgentTask{}, http.StatusNotFound, "Agent 节点不可用", err
		}
		if errors.Is(err, storage.ErrTaskPayloadTooLarge) {
			return storage.AgentTask{}, http.StatusRequestEntityTooLarge, "任务载荷超出限制", err
		}
		return storage.AgentTask{}, http.StatusInternalServerError, "无法创建任务", err
	}
	s.wakeAgentTasks(node.ID)
	return task, 0, "", nil
}

// sslNode 读取目标节点；不存在时写入 404 响应。
func (s *Server) sslNode(c *gin.Context, id string) (types.Node, bool) {
	node, err := s.store.GetNode(c.Request.Context(), id)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return types.Node{}, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return types.Node{}, false
	}
	return node, true
}

func findWebsiteByID(websites []types.Website, id string) *types.Website {
	for index := range websites {
		if websites[index].ID == id {
			return &websites[index]
		}
	}
	return nil
}

func findWebsiteByDomain(websites []types.Website, domain string) *types.Website {
	for index := range websites {
		if strings.EqualFold(websites[index].Domain, domain) {
			return &websites[index]
		}
	}
	return nil
}

func newSSLCertID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return "cert_" + hex.EncodeToString(raw[:])
}

func validateCredentialValues(providerID string, values map[string]string) error {
	provider := types.FindDNSProvider(providerID)
	if provider == nil {
		return errors.New("DNS 服务商不在支持列表中")
	}
	for _, field := range provider.Fields {
		if strings.TrimSpace(values[field.ID]) == "" {
			return fmt.Errorf("缺少凭据字段 %s", field.Label)
		}
	}
	return nil
}

// SSLPreflight 执行签发前预检。
//
// @Summary 签发预检
// @Description 按验证方式检查签发条件：域名格式、acme.sh 环境、DNS 解析（A 记录）、
// @Description Nginx 运行状态与匹配站点等。DNS 解析失败只产生 warn（离线环境不阻断），
// @Description 其余硬性条件失败时 passed 为 false。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLPreflightInput true "预检参数"
// @Success 200 {object} types.SSLPreflightResult
// @Failure 400 {object} apiError "请求格式无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/preflight [post]
func (s *Server) SSLPreflight(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	var input types.SSLPreflightInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	domain := strings.ToLower(strings.TrimSpace(input.Domain))
	checks := []types.SSLPreflightCheck{}
	passed := true
	add := func(name, status, detail string) {
		if status == types.SSLPreflightFail {
			passed = false
		}
		checks = append(checks, types.SSLPreflightCheck{Name: name, Status: status, Detail: detail})
	}
	if !sslDomainPattern.MatchString(domain) {
		add("域名", types.SSLPreflightFail, "域名无效")
		c.JSON(http.StatusOK, types.SSLPreflightResult{Passed: false, Checks: checks})
		return
	}
	add("域名", types.SSLPreflightPass, domain)
	if node.Acme.Installed {
		detail := "acme.sh " + node.Acme.Version
		if node.Acme.CAName != "" {
			detail += " · CA " + node.Acme.CAName
		}
		add("acme.sh 环境", types.SSLPreflightPass, detail)
	} else {
		add("acme.sh 环境", types.SSLPreflightFail, "未检测到 acme.sh，请先安装")
	}
	// DNS 解析只作为参考：离线或内网环境解析失败不阻断签发。
	if !strings.HasPrefix(domain, "*.") {
		ips, err := net.LookupHost(domain)
		switch {
		case err != nil:
			add("DNS 解析", types.SSLPreflightWarn, "无法解析域名（离线环境可忽略），HTTP 验证要求域名指向本节点")
		case node.IP != "" && slices.Contains(ips, node.IP):
			add("DNS 解析", types.SSLPreflightPass, fmt.Sprintf("A 记录 %s → %s，与本节点地址一致", domain, node.IP))
		default:
			add("DNS 解析", types.SSLPreflightWarn, fmt.Sprintf("A 记录 %s → %s，与本节点地址 %s 不一致", domain, strings.Join(ips, ", "), node.IP))
		}
	}
	mode := input.ValidationMode
	switch mode {
	case types.SSLValidationHTTPAuto:
		if node.Nginx.Installed && node.Nginx.Running {
			detail := "Nginx 运行中"
			if node.Nginx.Version != "" {
				detail += "（" + node.Nginx.Version + "）"
			}
			add("Nginx", types.SSLPreflightPass, detail)
		} else {
			add("Nginx", types.SSLPreflightFail, "HTTP 验证要求 Nginx 正在运行")
		}
		websites, err := s.store.ListWebsites(c.Request.Context(), nodeID)
		if err != nil {
			add("匹配站点", types.SSLPreflightFail, "无法读取网站数据")
			break
		}
		site := findWebsiteByDomain(websites, domain)
		switch {
		case site == nil:
			add("匹配站点", types.SSLPreflightFail, "节点上没有域名为 "+domain+" 的网站，请先创建或改用其他验证方式")
		case !site.Enabled:
			add("匹配站点", types.SSLPreflightFail, "网站 "+domain+" 已停用，请先启用")
		case system.HasCustomConfig(*site):
			add("匹配站点", types.SSLPreflightFail, "网站 "+domain+" 使用自定义配置文件，不能自动写入 challenge location")
		default:
			add("匹配站点", types.SSLPreflightPass, "站点 "+domain+" 已启用")
		}
	case types.SSLValidationWebroot, types.SSLValidationStandalone:
		if node.Nginx.Running && mode == types.SSLValidationStandalone {
			add("端口占用", types.SSLPreflightWarn, "Nginx 正在运行，standalone 模式临时监听 80 端口可能冲突，建议签发前停止 Nginx")
		} else {
			add("端口占用", types.SSLPreflightPass, "无冲突")
		}
	case types.SSLValidationDNS:
		add("DNS 验证", types.SSLPreflightPass, "无需开放 80 端口，凭据在签发时校验")
	default:
		add("验证方式", types.SSLPreflightFail, "不支持的验证方式")
	}
	c.JSON(http.StatusOK, types.SSLPreflightResult{Passed: passed, Checks: checks})
}

// DeploySSLCertificate 把证书部署到网站。
//
// @Summary 部署证书到网站
// @Description 把证书部署到指定网站：server 块追加 443 监听与 ssl_certificate 指令，
// @Description 本机节点先 nginx -t 再 reload，Agent 节点排队 ssl.deploy 任务，均返回 202。
// @Description 网站必须与证书域名匹配且未使用自定义配置文件；证书必须已签发成功。
// @Description 部署后请确认防火墙已放行 443 端口。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Param body body types.SSLDeployInput true "要部署的网站 ID 列表"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 400 {object} apiError "网站与证书域名不匹配，或使用自定义配置文件"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或网站不存在"
// @Failure 409 {object} apiError "证书尚未签发成功"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/deploy [post]
func (s *Server) DeploySSLCertificate(c *gin.Context) {
	s.deploySSLCertificate(c, false)
}

// UndeploySSLCertificate 取消网站上的证书部署。
//
// @Summary 取消部署证书
// @Description 清除指定网站的 SSL 配置并重新应用 Nginx 配置（移除 443 监听与证书指令），
// @Description 本机节点同步校验后 reload，Agent 节点排队 ssl.deploy（undeploy）任务。
// @Description 需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Param body body types.SSLDeployInput true "要取消部署的网站 ID 列表"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或网站不存在"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/undeploy [post]
func (s *Server) UndeploySSLCertificate(c *gin.Context) {
	s.deploySSLCertificate(c, true)
}

func (s *Server) deploySSLCertificate(c *gin.Context, undeploy bool) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书"})
		return
	}
	if !undeploy && cert.Status != types.SSLCertActive {
		c.JSON(http.StatusConflict, gin.H{"error": "证书尚未签发成功，不能部署"})
		return
	}
	var input types.SSLDeployInput
	if err := c.ShouldBindJSON(&input); err != nil || len(input.WebsiteIDs) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请选择要操作的网站"})
		return
	}
	payload, err := s.buildDeployPayload(c.Request.Context(), node, cert, input.WebsiteIDs, undeploy)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, storage.ErrWebsiteNotFound) {
			status = http.StatusNotFound
		}
		c.JSON(status, gin.H{"error": err.Error()})
		return
	}
	// 排队前把部署状态标记为 pending，任务结果回写 applied/failed。
	deployments := cert.Deployments
	if undeploy {
		filtered := make([]types.SSLDeployment, 0, len(deployments))
		for _, deployment := range deployments {
			if !containsString(input.WebsiteIDs, deployment.WebsiteID) {
				filtered = append(filtered, deployment)
			}
		}
		deployments = filtered
	} else {
		for _, websiteID := range input.WebsiteIDs {
			site := findWebsiteByID(payload.Websites, websiteID)
			deployments = append(deployments, types.SSLDeployment{WebsiteID: websiteID,
				Domain: site.Domain, Target: site.Target, Status: types.SSLDeployPending})
		}
	}
	if err := s.store.SetSSLCertDeployments(c.Request.Context(), nodeID, certID, deployments); err != nil {
		s.logger.Error("mark ssl deployments pending", "error", err)
	}
	op := types.SSLOpDeploy
	if undeploy {
		op = types.SSLOpUndeploy
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLDeploy,
		types.SSLTaskMethod(op, cert.Domain), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// buildDeployPayload 校验部署目标并构造 ssl.deploy 载荷：Websites 是应用后的
// 完整期望网站列表（部署时已写入 SSL 配置，取消部署时已清除）。
func (s *Server) buildDeployPayload(ctx context.Context, node types.Node, cert types.SSLCertificate, websiteIDs []string, undeploy bool) (types.SSLDeployPayload, error) {
	websites, err := s.store.ListWebsites(ctx, node.ID)
	if err != nil {
		return types.SSLDeployPayload{}, errors.New("无法读取网站数据")
	}
	if !undeploy && !node.Nginx.Installed {
		return types.SSLDeployPayload{}, errors.New("请先安装 Nginx")
	}
	ssl := types.WebsiteSSL{}
	if !undeploy {
		certDir := cert.CertDir
		if certDir == "" {
			home := node.Acme.Home
			if home == "" {
				home = "/root/.acme.sh"
			}
			certDir = filepath.Join(home, types.AcmeCertDirName(cert.Domain, cert.KeyType != types.SSLKeyTypeRSA))
		}
		ssl = types.WebsiteSSL{Enabled: true, CertID: cert.ID,
			CertPath: filepath.Join(certDir, "fullchain.cer"),
			KeyPath:  filepath.Join(certDir, types.AcmeKeyFileName(cert.Domain))}
	}
	selected := map[string]bool{}
	for _, id := range websiteIDs {
		selected[id] = true
	}
	matched := 0
	for index := range websites {
		if !selected[websites[index].ID] {
			continue
		}
		matched++
		site := &websites[index]
		if undeploy {
			site.SSL = types.WebsiteSSL{}
			continue
		}
		if !types.SSLCertificateMatchesDomain(cert.Domain, cert.AltDomains, site.Domain) {
			return types.SSLDeployPayload{}, fmt.Errorf("网站 %s 的域名不在证书覆盖范围内", site.Domain)
		}
		if system.HasCustomConfig(*site) {
			return types.SSLDeployPayload{}, fmt.Errorf("网站 %s 使用自定义配置文件，需要手工引用证书路径", site.Domain)
		}
		site.SSL = ssl
	}
	if matched != len(websiteIDs) {
		return types.SSLDeployPayload{}, storage.ErrWebsiteNotFound
	}
	return types.SSLDeployPayload{CertificateID: cert.ID, Domain: cert.Domain,
		Undeploy: undeploy, WebsiteIDs: websiteIDs, Websites: websites}, nil
}

// InstallAcme 在线安装 acme.sh 并注册 ACME 账户。
//
// @Summary 安装 acme.sh
// @Description 排队 acme.install 任务：通过 curl https://get.acme.sh 在线安装，注册账户
// @Description（ZeroSSL 附带 EAB 凭据）并写入每天 00:32 的续期 cron。本机节点由控制中心
// @Description 异步执行，Agent 节点由 Agent 领取执行，进度与输出在「任务日志」查看。
// @Description 目前只支持在线安装，离线安装（上传 tar.gz）尚未实现。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLAcmeInstallInput true "安装参数"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 400 {object} apiError "邮箱或 CA 参数非法，或选择了未支持的离线安装"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "acme.sh 已安装"
// @Router /api/nodes/{id}/ssl/acme/install [post]
func (s *Server) InstallAcme(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "acme.sh 已安装"})
		return
	}
	var input types.SSLAcmeInstallInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if input.InstallPath == "" {
		input.InstallPath = types.AcmeInstallOnline
	}
	if input.InstallPath != types.AcmeInstallOnline {
		c.JSON(http.StatusBadRequest, gin.H{"error": "离线安装即将支持，目前仅支持在线安装"})
		return
	}
	email := strings.TrimSpace(input.Email)
	if !sslEmailPattern.MatchString(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账户邮箱无效"})
		return
	}
	ca := input.CA
	if ca == "" {
		ca = types.AcmeCALetsEncrypt
	}
	if ca != types.AcmeCALetsEncrypt && ca != types.AcmeCAZeroSSL {
		c.JSON(http.StatusBadRequest, gin.H{"error": "证书机构只支持 letsencrypt 或 zerossl"})
		return
	}
	setting, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	if ca == types.AcmeCAZeroSSL && setting.EABHmac == "" && strings.TrimSpace(input.EABHmac) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ZeroSSL 需要先在「ACME 设置」中配置 EAB"})
		return
	}
	// 安装请求中提供的 EAB 只用于本次注册，不落任务载荷；持久化载荷在领取/执行时注入。
	payload := types.AcmeInstallPayload{InstallPath: input.InstallPath, Email: email, CA: ca}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskAcmeInstall,
		types.SSLTaskMethod(types.SSLOpInstall, ""), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	// 请求中直接提供的 EAB 立即保存到节点设置，供任务执行时注入。
	if strings.TrimSpace(input.EABHmac) != "" && setting.EABHmac == "" {
		setting.EABKid, setting.EABHmac = strings.TrimSpace(input.EABKid), strings.TrimSpace(input.EABHmac)
		setting.Email, setting.DefaultCA = email, ca
		if err := s.store.SaveSSLSetting(c.Request.Context(), setting); err != nil {
			s.logger.Error("save ssl setting from install", "node_id", nodeID, "error", err)
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// UpgradeAcme 升级节点上的 acme.sh。
//
// @Summary 升级 acme.sh
// @Description 排队 acme.upgrade 任务（acme.sh --upgrade），输出在「任务日志」查看。
// @Description 需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "acme.sh 未安装"
// @Router /api/nodes/{id}/ssl/acme/upgrade [post]
func (s *Server) UpgradeAcme(c *gin.Context) {
	s.runAcmeTask(c, types.AgentTaskAcmeUpgrade, types.SSLOpUpgrade, nil)
}

// RenewCheckAcme 立即执行一次续期检查。
//
// @Summary 立即续期检查
// @Description 排队 acme.renew_check 任务（acme.sh --cron）：检查全部证书的到期时间，
// @Description 对满足续期条件的证书执行续期。与每天 00:32 的 cron 执行内容相同。
// @Description 需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "acme.sh 未安装"
// @Router /api/nodes/{id}/ssl/acme/renew-check [post]
func (s *Server) RenewCheckAcme(c *gin.Context) {
	s.runAcmeTask(c, types.AgentTaskAcmeRenewCheck, types.SSLOpRenewChk, nil)
}

// runAcmeTask 是 acme.* 环境任务的公共排队流程；payload 为 nil 时使用空载荷。
func (s *Server) runAcmeTask(c *gin.Context, taskType, op string, payload any) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "请先安装 acme.sh"})
		return
	}
	if payload == nil {
		payload = struct{}{}
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, taskType, types.SSLTaskMethod(op, ""), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// GetSSLSettings 返回节点的 ACME 设置。
//
// @Summary 获取 ACME 设置
// @Description 返回节点独立保存的 ACME 环境设置：账户邮箱、默认 CA 与密钥类型、
// @Description 默认验证方式、自动续期与 DNS 凭据引用。EAB HMAC 不回传，只返回 has_eab。
// @Description 没有保存过时返回默认值。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} types.SSLSetting
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/settings [get]
func (s *Server) GetSSLSettings(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	setting, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	c.JSON(http.StatusOK, redactSSLSetting(setting))
}

// SaveSSLSettings 保存节点的 ACME 设置。
//
// @Summary 保存 ACME 设置
// @Description 保存节点独立的一份 ACME 环境设置；EAB HMAC 留空表示沿用已保存的值。
// @Description acme.sh 已安装时同时排队 acme.settings 任务，在节点上注册账户并设置默认 CA，
// @Description 响应携带 task_id。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLSettingInput true "设置内容"
// @Success 200 {object} sslSettingsResponse "已保存；acme.sh 已安装时携带 task_id"
// @Failure 400 {object} apiError "邮箱、CA、密钥类型或续期阈值非法"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或引用的 DNS 凭据不存在"
// @Router /api/nodes/{id}/ssl/settings [put]
func (s *Server) SaveSSLSettings(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	var input types.SSLSettingInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	current, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	email := strings.TrimSpace(input.Email)
	if email != "" && !sslEmailPattern.MatchString(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账户邮箱无效"})
		return
	}
	ca := input.DefaultCA
	if ca == "" {
		ca = types.AcmeCALetsEncrypt
	}
	if ca != types.AcmeCALetsEncrypt && ca != types.AcmeCAZeroSSL {
		c.JSON(http.StatusBadRequest, gin.H{"error": "证书机构只支持 letsencrypt 或 zerossl"})
		return
	}
	keyType := input.DefaultKeyType
	if keyType == "" {
		keyType = types.SSLKeyTypeECC
	}
	if keyType != types.SSLKeyTypeECC && keyType != types.SSLKeyTypeRSA {
		c.JSON(http.StatusBadRequest, gin.H{"error": "密钥类型只支持 ecc 或 rsa"})
		return
	}
	validation := input.DefaultValidation
	if validation == "" {
		validation = types.SSLValidationHTTPAuto
	}
	switch validation {
	case types.SSLValidationHTTPAuto, types.SSLValidationWebroot, types.SSLValidationStandalone, types.SSLValidationDNS:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认验证方式无效"})
		return
	}
	renewDays := input.RenewDays
	if renewDays == 0 {
		renewDays = current.RenewDays
	}
	if renewDays < 1 || renewDays > 89 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "续期阈值必须在 1-89 天之间"})
		return
	}
	if input.DNSCredentialID != "" {
		if _, err := s.store.GetDNSCredentialSecret(c.Request.Context(), nodeID, input.DNSCredentialID); err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "DNS API 凭据不存在"})
			return
		}
	}
	autoRenew := current.AutoRenew
	if input.AutoRenew != nil {
		autoRenew = *input.AutoRenew
	}
	setting := types.SSLSetting{
		NodeID: nodeID, Email: email, DefaultCA: ca, DefaultKeyType: keyType,
		EABKid: strings.TrimSpace(input.EABKid), EABHmac: strings.TrimSpace(input.EABHmac),
		DefaultValidation: validation, DefaultHTTPMode: input.DefaultHTTPMode,
		DNSProviderID: input.DNSProviderID, DNSCredentialID: input.DNSCredentialID,
		AutoRenew: autoRenew, RenewDays: renewDays,
	}
	if ca == types.AcmeCAZeroSSL && setting.EABHmac == "" && current.EABHmac == "" && strings.TrimSpace(input.EABHmac) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ZeroSSL 需要填写 EAB Key ID 与 HMAC Key"})
		return
	}
	if err := s.store.SaveSSLSetting(c.Request.Context(), setting); err != nil {
		s.logger.Error("save ssl setting", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 ACME 设置"})
		return
	}
	saved, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	response := sslSettingsResponse{Setting: redactSSLSetting(saved)}
	// acme.sh 已安装：把账户注册与默认 CA 下发到节点。
	if node.Acme.Installed {
		payload := types.AcmeSettingsPayload{Email: saved.Email, CA: saved.DefaultCA}
		task, _, _, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskAcmeSettings,
			types.SSLTaskMethod(types.SSLOpSettings, ""), payload)
		if err != nil {
			s.logger.Warn("queue acme settings task", "node_id", nodeID, "error", err)
		} else {
			response.TaskID = task.ID
		}
	}
	c.JSON(http.StatusOK, response)
}

type sslSettingsResponse struct {
	Setting types.SSLSetting `json:"setting"`
	TaskID  string           `json:"task_id,omitempty"`
}

// redactSSLSetting 隐藏 EAB HMAC 明文，只保留 has_eab 标记。
func redactSSLSetting(setting types.SSLSetting) types.SSLSetting {
	setting.HasEAB = setting.EABHmac != ""
	setting.EABHmac = ""
	return setting
}

// ListDNSProviders 返回内置的 DNS 服务商目录。
//
// @Summary 获取 DNS 服务商列表
// @Description 返回内置的 acme.sh DNS 插件目录及每个服务商需要的凭据字段；
// @Description 插件是否可用取决于节点上 acme.sh 的版本。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Success 200 {array} types.DNSProvider
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Router /api/ssl/dns-providers [get]
func (s *Server) ListDNSProviders(c *gin.Context) {
	c.JSON(http.StatusOK, types.DNSProviders())
}

// ListDNSCredentials 返回节点保存的 DNS API 凭据。
//
// @Summary 获取 DNS 凭据列表
// @Description 返回节点的 DNS API 凭据列表；明文不回传，敏感字段只显示掩码，
// @Description 并附带引用该凭据的证书与设置数量。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {array} types.SSLDNSCredential
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/credentials [get]
func (s *Server) ListDNSCredentials(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	credentials, err := s.store.ListSSLDNSCredentials(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 DNS 凭据"})
		return
	}
	c.JSON(http.StatusOK, credentials)
}

// CreateDNSCredential 保存一条 DNS API 凭据。
//
// @Summary 创建 DNS 凭据
// @Description 校验服务商与必填字段后加密保存凭据；明文只在签发任务执行时解密注入，
// @Description 任务载荷与数据库不保存明文。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLDNSCredentialInput true "服务商、名称与字段值"
// @Success 201 {object} types.SSLDNSCredential "创建成功，字段值已掩码"
// @Failure 400 {object} apiError "服务商不支持或必填字段缺失"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/credentials [post]
func (s *Server) CreateDNSCredential(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	var input types.SSLDNSCredentialInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	provider := types.FindDNSProvider(input.ProviderID)
	if provider == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "DNS 服务商不在支持列表中"})
		return
	}
	values := credentialValuesFromEntries(input.Entries)
	if err := validateCredentialValues(input.ProviderID, values); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	credential, err := s.store.CreateSSLDNSCredential(c.Request.Context(), nodeID, input.ProviderID, strings.TrimSpace(input.Name), values)
	if err != nil {
		s.logger.Error("create ssl dns credential", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 DNS 凭据"})
		return
	}
	c.JSON(http.StatusCreated, credential)
}

// UpdateDNSCredential 更新一条 DNS API 凭据。
//
// @Summary 更新 DNS 凭据
// @Description 更新凭据名称与字段值；entries 为 null 表示保留已保存的明文值，
// @Description 提供 entries 时整体替换。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param credID path string true "凭据 ID，形如 cred_ 前缀"
// @Param body body types.SSLDNSCredentialInput true "名称与字段值"
// @Success 200 {object} types.SSLDNSCredential "更新成功，字段值已掩码"
// @Failure 400 {object} apiError "必填字段缺失"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或凭据不存在"
// @Router /api/nodes/{id}/ssl/credentials/{credID} [put]
func (s *Server) UpdateDNSCredential(c *gin.Context) {
	nodeID, credID := c.Param("id"), c.Param("credID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	var input types.SSLDNSCredentialInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	var values map[string]string
	if input.Entries != nil {
		values = credentialValuesFromEntries(input.Entries)
		providerID := input.ProviderID
		if providerID == "" {
			credentials, err := s.store.ListSSLDNSCredentials(c.Request.Context(), nodeID)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 DNS 凭据"})
				return
			}
			for _, credential := range credentials {
				if credential.ID == credID {
					providerID = credential.ProviderID
				}
			}
		}
		if err := validateCredentialValues(providerID, values); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	credential, err := s.store.UpdateSSLDNSCredential(c.Request.Context(), nodeID, credID, strings.TrimSpace(input.Name), values)
	if errors.Is(err, storage.ErrSSLCredentialNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "DNS 凭据不存在"})
		return
	}
	if err != nil {
		s.logger.Error("update ssl dns credential", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 DNS 凭据"})
		return
	}
	c.JSON(http.StatusOK, credential)
}

// DeleteDNSCredential 删除一条 DNS API 凭据。
//
// @Summary 删除 DNS 凭据
// @Description 删除凭据；仍被证书或 ACME 设置引用时返回 409，需要先处理使用中的证书。
// @Description 删除凭据不影响已签发的证书。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param credID path string true "凭据 ID"
// @Success 204 "已删除"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或凭据不存在"
// @Failure 409 {object} apiError "凭据仍被证书或设置引用"
// @Router /api/nodes/{id}/ssl/credentials/{credID} [delete]
func (s *Server) DeleteDNSCredential(c *gin.Context) {
	nodeID, credID := c.Param("id"), c.Param("credID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	err := s.store.DeleteSSLDNSCredential(c.Request.Context(), nodeID, credID)
	switch {
	case errors.Is(err, storage.ErrSSLCredentialNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "DNS 凭据不存在"})
	case errors.Is(err, storage.ErrSSLCredentialInUse):
		c.JSON(http.StatusConflict, gin.H{"error": "凭据仍被证书或设置引用，请先处理使用中的证书"})
	case err != nil:
		s.logger.Error("delete ssl dns credential", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法删除 DNS 凭据"})
	default:
		c.Status(http.StatusNoContent)
	}
}

func credentialValuesFromEntries(entries []types.SSLDNSCredentialEntry) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		value := strings.TrimSpace(entry.Value)
		if entry.FieldID != "" && value != "" {
			values[entry.FieldID] = value
		}
	}
	return values
}

// listAgentSSLCertificates 返回 Agent 需要在本机解析的证书列表。
//
// @Summary Agent 读取待解析证书
// @Description 返回凭据所属节点需要解析证书文件的记录（签发中与已生效的证书）；
// @Description Agent 在心跳后和每次任务结束后解析证书文件并回报状态。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentSSLCertListResponse "待解析证书引用列表"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/ssl/certificates [get]
func (s *Server) listAgentSSLCertificates(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	refs, err := s.store.ListAgentSSLCertRefs(c.Request.Context(), nodeID)
	if err != nil {
		s.logger.Error("list agent ssl certificates", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not list certificates"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"certificates": refs})
}

type agentSSLCertListResponse struct {
	Certificates []types.AgentSSLCertRef `json:"certificates"`
}

// reportAgentSSLCertificates 接收 Agent 解析证书文件的结果。
//
// @Summary Agent 上报证书状态
// @Description Agent 解析本机证书文件（fullchain.cer 等）后批量上报解析结果；
// @Description 控制中心据此刷新证书的有效期、序列号与文件信息，签发中的证书在文件
// @Description 出现后转为已生效。单次最多 500 条。只能上报凭据所属节点的证书。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentSSLCertReportRequest true "证书解析结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的证书状态列表，或超出数量限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 500 {object} apiError "无法保存证书状态"
// @Security AgentBearer
// @Router /api/agent/ssl/certificates [put]
func (s *Server) reportAgentSSLCertificates(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Results []types.AgentSSLCertStatus `json:"results"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid certificate report"})
		return
	}
	if len(request.Results) > 500 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many certificate results"})
		return
	}
	if err := s.store.SaveSSLCertStatuses(c.Request.Context(), nodeID, request.Results); err != nil {
		s.logger.Error("save agent ssl certificate statuses", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not save certificate statuses"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentSSLCertReportRequest struct {
	Results []types.AgentSSLCertStatus `json:"results"`
}
