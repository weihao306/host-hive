package ssl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	acmeops "host-hive/internal/system/acme"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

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
func (s *Handler) IssueSSLCertificate(c *gin.Context) {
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

type sslIssueResponse = schema.SslIssueResponse // @name server.sslIssueResponse

// buildSSLIssue 校验签发参数并构造证书记录与任务载荷；失败时返回 HTTP 状态码与原因。
func (s *Handler) buildSSLIssue(ctx context.Context, node types.Node, input types.SSLIssueInput, setting types.SSLSetting, websites []types.Website) (types.SSLCertificate, types.SSLIssuePayload, int, string) {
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
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusNotFound, "HTTP 自动验证需要选择本节点上已存在的网站"
		}
		if !strings.EqualFold(site.Domain, domain) {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "所选网站的域名与证书主域名不一致"
		}
		if websiteops.HasCustomConfig(*site) {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "使用自定义配置文件的站点不能作为 HTTP 自动验证站点"
		}
		if !node.Nginx.Running {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusUnprocessableEntity, "HTTP 验证要求 Nginx 正在运行"
		}
		payload.WebsiteID = site.ID
		payload.Webroot = acmeops.ResolveChallengeWebroot("")
	case types.SSLValidationWebroot:
		webroot := strings.TrimSpace(input.Webroot)
		if !filepath.IsAbs(webroot) || strings.Contains(webroot, "..") {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "Webroot 必须是绝对路径"
		}
		if !node.Nginx.Running {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusUnprocessableEntity, "HTTP 验证要求 Nginx 正在运行"
		}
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
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "DNS 服务商不在支持列表中"
		}
		dnsMode := input.DNSMode
		if dnsMode == "" {
			dnsMode = types.SSLDNSModeAuto
		}
		if dnsMode != types.SSLDNSModeAuto && dnsMode != types.SSLDNSModeManual {
			return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "TXT 记录写入方式只支持 auto 或 manual"
		}
		payload.DNSProvider = provider
		payload.DNSMode = dnsMode
		cert.DNSProvider, cert.DNSMode = provider, dnsMode
		alias := strings.ToLower(strings.TrimSpace(input.ChallengeAlias))
		if alias != "" {
			if !sslDomainPattern.MatchString(alias) {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "挑战别名域名无效"
			}
			payload.ChallengeAlias = alias
			cert.ChallengeAlias = alias
		}
		if dnsMode == types.SSLDNSModeAuto {
			if len(input.CredentialValues) > 0 {
				if err := validateCredentialValues(provider, input.CredentialValues); err != nil {
					return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, err.Error()
				}
				payload.DNSEnv = input.CredentialValues
			} else {
				credentialID := input.CredentialID
				if credentialID == "" {
					credentialID = setting.DNSCredentialID
				}
				if credentialID == "" {
					return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "DNS 自动验证需要 API 凭据"
				}
				if _, err := s.store.GetDNSCredentialSecret(ctx, node.ID, credentialID); err != nil {
					return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusNotFound, "DNS API 凭据不存在"
				}
				payload.CredentialID = credentialID
				cert.DNSCredentialID = credentialID
			}
		}
	default:
		return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, "不支持的验证方式"
	}
	// 自动部署的网站：必须存在、域名被证书覆盖且未使用自定义配置。
	if len(input.DeployWebsiteIDs) > 0 {
		ids := make([]string, 0, len(input.DeployWebsiteIDs))
		for _, id := range input.DeployWebsiteIDs {
			site := findWebsiteByID(websites, id)
			if site == nil {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusNotFound, fmt.Sprintf("网站 %s 不存在", id)
			}
			if !types.SSLCertificateMatchesDomain(domain, altDomains, site.Domain) {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, fmt.Sprintf("网站 %s 的域名不在证书覆盖范围内", site.Domain)
			}
			if websiteops.HasCustomConfig(*site) {
				return types.SSLCertificate{}, types.SSLIssuePayload{}, http.StatusBadRequest, fmt.Sprintf("网站 %s 使用自定义配置文件，不能自动部署", site.Domain)
			}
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

// reissuePayload 按证书记录保存的签发参数重建 ssl.issue 载荷（重新签发/手动继续共用）。
func (s *Handler) reissuePayload(ctx context.Context, cert types.SSLCertificate) (types.SSLIssuePayload, int, string) {
	node, err := s.store.GetNode(ctx, cert.NodeID)
	if err != nil {
		return types.SSLIssuePayload{}, http.StatusNotFound, "节点不存在"
	}
	if !node.Acme.Installed {
		return types.SSLIssuePayload{}, http.StatusConflict, "请先安装 acme.sh"
	}
	setting, err := s.store.GetSSLSetting(ctx, cert.NodeID)
	if err != nil {
		return types.SSLIssuePayload{}, http.StatusInternalServerError, "无法读取 ACME 设置"
	}
	websites, err := s.store.ListWebsites(ctx, cert.NodeID)
	if err != nil {
		return types.SSLIssuePayload{}, http.StatusInternalServerError, "无法读取网站数据"
	}
	payload := types.SSLIssuePayload{
		CertificateID: cert.ID, Domain: cert.Domain, AltDomains: cert.AltDomains,
		KeyType: cert.KeyType, CA: cert.CA, Email: setting.Email,
		ValidationMode: cert.ValidationMode, Webroot: cert.Webroot,
		StandalonePort: cert.StandalonePort, DNSProvider: cert.DNSProvider,
		DNSMode: cert.DNSMode, CredentialID: cert.DNSCredentialID,
		ChallengeAlias: cert.ChallengeAlias, DeployWebsiteIDs: deployedWebsiteIDs(cert),
		Websites: websites,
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
			return types.SSLIssuePayload{}, http.StatusNotFound, "HTTP 自动验证的站点已不存在"
		}
		payload.WebsiteID = site.ID
		payload.Webroot = acmeops.ResolveChallengeWebroot("")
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
