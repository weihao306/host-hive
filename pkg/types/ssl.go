package types

import (
	"strings"
	"time"
)

// ACME CA 标识与对应的 ACME 服务器地址。acme.sh 通过 --server 指定 CA，
// account.conf 中保存的是服务器 URL，检测时按 URL 反向映射为 CA 标识。
const (
	AcmeCALetsEncrypt = "letsencrypt"
	AcmeCAZeroSSL     = "zerossl"

	AcmeServerLetsEncrypt = "https://acme-v02.api.letsencrypt.org/directory"
	AcmeServerZeroSSL     = "https://acme.zerossl.com/v2/DV90"
)

// AcmeCANames 返回 CA 标识的展示名。
var AcmeCANames = map[string]string{
	AcmeCALetsEncrypt: "Let's Encrypt",
	AcmeCAZeroSSL:     "ZeroSSL",
}

// AcmeCAServer 返回 CA 标识对应的 acme.sh --server 地址；未知标识返回空。
func AcmeCAServer(ca string) string {
	switch ca {
	case AcmeCALetsEncrypt:
		return AcmeServerLetsEncrypt
	case AcmeCAZeroSSL:
		return AcmeServerZeroSSL
	}
	return ""
}

// AcmeCAFromServer 把 account.conf 中的 CA 服务器 URL 映射回 CA 标识；未知 URL 返回空。
func AcmeCAFromServer(server string) string {
	switch server {
	case AcmeServerLetsEncrypt:
		return AcmeCALetsEncrypt
	case AcmeServerZeroSSL:
		return AcmeCAZeroSSL
	}
	return ""
}

// AcmeStatus 是节点上 acme.sh 环境的检测结果，随节点信息与心跳一起上报。
type AcmeStatus struct {
	Installed bool   `json:"installed"`
	Version   string `json:"version,omitempty"`
	// Home 是 acme.sh 的安装目录（证书目录的父目录），如 /root/.acme.sh。
	Home string `json:"home,omitempty"`
	// Email 是 account.conf 中注册的账户邮箱。
	Email string `json:"email,omitempty"`
	// CA 是当前默认 CA 标识（letsencrypt/zerossl），CAName 为展示名。
	CA     string `json:"ca,omitempty"`
	CAName string `json:"ca_name,omitempty"`
	// Cron 表示检测到 acme.sh --cron 的续期计划任务。
	Cron bool `json:"cron"`
}

// SSL 任务类型。acme.* 管理节点上的 acme.sh 环境，ssl.* 管理单张证书。
// 所有任务类型都是控制中心预定义的固定操作，载荷在执行前重新校验。
const (
	AgentTaskAcmeInstall    = "acme.install"
	AgentTaskAcmeUpgrade    = "acme.upgrade"
	AgentTaskAcmeRenewCheck = "acme.renew_check"
	AgentTaskAcmeSettings   = "acme.settings"
	AgentTaskSSLIssue       = "ssl.issue"
	AgentTaskSSLRenew       = "ssl.renew"
	AgentTaskSSLRevoke      = "ssl.revoke"
	AgentTaskSSLDelete      = "ssl.delete"
	AgentTaskSSLDeploy      = "ssl.deploy"
)

// SSLTaskOp 是 ssl.* 任务写入 Method 的操作名，与域名组合为 "<操作>:<域名>"，
// 与 website.apply 的 Method 约定一致，供任务日志展示中文任务名。
const (
	SSLOpIssue     = "issue"
	SSLOpRenew     = "renew"
	SSLOpRevoke    = "revoke"
	SSLOpDelete    = "delete"
	SSLOpDeploy    = "deploy"
	SSLOpUndeploy  = "undeploy"
	SSLOpReissue   = "reissue"
	SSLOpInstall   = "install"
	SSLOpUpgrade   = "upgrade"
	SSLOpRenewChk  = "renew_check"
	SSLOpSettings  = "settings"
	SSLOpAcmeLabel = "acme.sh"
)

// SSLTaskMethod 生成 ssl.* 任务的 Method 值，格式为 "<操作>:<域名>"；
// acme.* 环境任务没有域名，使用 SSLOpAcmeLabel 占位。
func SSLTaskMethod(op, domain string) string {
	if domain == "" {
		domain = SSLOpAcmeLabel
	}
	return op + ":" + domain
}

// 证书的基础状态。展示状态（有效/即将到期/已到期）由 NotAfter 派生，不单独存储。
const (
	SSLCertIssuing = "issuing"
	SSLCertActive  = "active"
	SSLCertFailed  = "failed"
	SSLCertRevoked = "revoked"
)

// 验证方式。http-auto 在匹配站点的 server 块临时写入 challenge location，
// webroot 使用用户指定的目录，standalone 由 acme.sh 临时监听端口，dns 走服务商 API。
const (
	SSLValidationHTTPAuto   = "http-auto"
	SSLValidationWebroot    = "webroot"
	SSLValidationStandalone = "standalone"
	SSLValidationDNS        = "dns"
)

// DNS 验证的 TXT 记录写入方式：自动（服务商 API）或手动（展示 TXT 值等待用户添加）。
const (
	SSLDNSModeAuto   = "auto"
	SSLDNSModeManual = "manual"
)

// 密钥类型。ecc 对应 acme.sh --keylength ec-256（ECDSA P-256），rsa 对应 2048。
const (
	SSLKeyTypeECC = "ecc"
	SSLKeyTypeRSA = "rsa"
)

// AcmeInstallPath 是 acme.sh 的安装方式。离线安装（上传 tar.gz）尚未实现，
// 页面应显示为不可用。
const (
	AcmeInstallOnline = "online"
	AcmeInstallOffline = "offline"
)

// 证书部署到网站后的状态。pending 表示配置已下发等待应用结果，
// applied 表示 Nginx 已 reload 生效，failed 表示应用失败。
const (
	SSLDeployPending = "pending"
	SSLDeployApplied = "applied"
	SSLDeployFailed  = "failed"
)

// SSL 签发预检结果的单条检查状态。warn 不阻断签发（如离线环境无法解析 DNS），
// fail 表示不满足签发条件。
const (
	SSLPreflightPass = "pass"
	SSLPreflightWarn = "warn"
	SSLPreflightFail = "fail"
)

// SSLDeployment 记录证书部署到一个网站的结果。
type SSLDeployment struct {
	WebsiteID string `json:"website_id"`
	Domain    string `json:"domain"`
	// Target 是站点的代理目标，仅用于展示。
	Target string `json:"target,omitempty"`
	Status string `json:"status"`
	// DeployedAt 是部署生效时间（RFC3339）。
	DeployedAt string `json:"deployed_at,omitempty"`
	Error string `json:"error,omitempty"`
}

// SSLChallengeRecord 是 DNS 手动验证时待添加的 TXT 记录。
type SSLChallengeRecord struct {
	Domain string `json:"domain"`
	Value  string `json:"value"`
}

// SSLCertificate 是一张 ACME 证书的 API 数据结构。
type SSLCertificate struct {
	ID     string `json:"id"`
	NodeID string `json:"node_id"`
	Domain string `json:"domain"`
	// AltDomains 是同一张证书中的附加域名（SAN，不含主域名）。
	AltDomains []string `json:"alt_domains"`
	Status     string   `json:"status"`
	Error      string   `json:"error,omitempty"`
	KeyType    string   `json:"key_type"`
	CA         string   `json:"ca,omitempty"`
	// 以下字段由节点解析证书文件得到，签发前为空。
	Issuer        string     `json:"issuer,omitempty"`
	Serial        string     `json:"serial,omitempty"`
	Fingerprint   string     `json:"fingerprint,omitempty"`
	PublicKeyAlgo string     `json:"public_key_algo,omitempty"`
	NotBefore     *time.Time `json:"not_before,omitempty"`
	NotAfter      *time.Time `json:"not_after,omitempty"`
	// CertDir 是证书文件在节点上的目录（<acme home>/<域名>[_ecc]）。
	CertDir string `json:"cert_dir,omitempty"`
	// Files 是证书目录内主要文件的路径与大小，由节点上报。
	Files []SSLCertFile `json:"files,omitempty"`
	// 签发参数，重新签发时沿用。
	ValidationMode   string `json:"validation_mode"`
	DNSProvider      string `json:"dns_provider,omitempty"`
	DNSMode          string `json:"dns_mode,omitempty"`
	DNSCredentialID  string `json:"dns_credential_id,omitempty"`
	ChallengeAlias   string `json:"challenge_alias,omitempty"`
	Webroot          string `json:"webroot,omitempty"`
	StandalonePort   int    `json:"standalone_port,omitempty"`
	AutoRenew        bool   `json:"auto_renew"`
	RenewDays        int    `json:"renew_days,omitempty"`
	// ChallengeRecords 是 DNS 手动验证待添加的 TXT 记录，签发完成后清空。
	ChallengeRecords []SSLChallengeRecord `json:"challenge_records,omitempty"`
	// Deployments 是已部署的网站；DeployWebsiteIDs 是签发成功后要自动部署的网站。
	Deployments      []SSLDeployment `json:"deployments"`
	DeployWebsiteIDs []string        `json:"deploy_website_ids,omitempty"`
	IssuedAt         *time.Time      `json:"issued_at,omitempty"`
	CreatedAt        time.Time       `json:"created_at"`
	UpdatedAt        time.Time       `json:"updated_at"`
	// ExpiresInDays 是距到期的天数（向下取整），未知时为 0；由服务端在返回时计算。
	ExpiresInDays int `json:"expires_in_days"`
	// TaskID 是证书最近一个未结束（或最新）的 ssl.* 任务，供页面取消与轮询。
	TaskID string `json:"task_id,omitempty"`
}

// SSLCertFile 是证书目录内一个文件的路径与大小。
type SSLCertFile struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// SSLStats 是证书列表页的状态统计。
type SSLStats struct {
	Total    int `json:"total"`
	Valid    int `json:"valid"`
	Expiring int `json:"expiring"`
	Expired  int `json:"expired"`
	Issuing  int `json:"issuing"`
	Failed   int `json:"failed"`
}

// SSLOverview 是证书列表页一次拉取的全部数据。
type SSLOverview struct {
	Acme         AcmeStatus       `json:"acme"`
	Certificates []SSLCertificate `json:"certificates"`
	Stats        SSLStats         `json:"stats"`
}

// SSLSetting 是每个节点独立保存的 ACME 环境设置。
type SSLSetting struct {
	NodeID string `json:"node_id"`
	// Email 是注册 ACME 账户并接收到期通知的邮箱。
	Email string `json:"email,omitempty"`
	// DefaultCA 与 DefaultKeyType 是新证书的默认 CA 和密钥类型。
	DefaultCA      string `json:"default_ca"`
	DefaultKeyType string `json:"default_key_type"`
	// EABKid 与 EABHmac 仅 ZeroSSL 需要，在其控制台生成。
	EABKid  string `json:"eab_kid,omitempty"`
	EABHmac string `json:"-"`
	// HasEAB 只在响应中出现，表示已保存 EAB 凭据。
	HasEAB bool `json:"has_eab,omitempty"`
	// 签发表单的默认验证方式：HTTP 验证（auto/webroot/standalone）或 DNS 验证。
	DefaultValidation  string `json:"default_validation"`
	DefaultHTTPMode    string `json:"default_http_mode,omitempty"`
	DNSProviderID      string `json:"dns_provider_id,omitempty"`
	DNSCredentialID    string `json:"dns_credential_id,omitempty"`
	AutoRenew          bool   `json:"auto_renew"`
	RenewDays          int    `json:"renew_days"`
	UpdatedAt          time.Time `json:"updated_at"`
}

// SSLSettingInput 是保存 ACME 设置的请求体；EABHmac 留空表示沿用已保存的值。
type SSLSettingInput struct {
	Email              string `json:"email"`
	DefaultCA          string `json:"default_ca"`
	DefaultKeyType     string `json:"default_key_type"`
	EABKid             string `json:"eab_kid"`
	EABHmac            string `json:"eab_hmac"`
	DefaultValidation  string `json:"default_validation"`
	DefaultHTTPMode    string `json:"default_http_mode"`
	DNSProviderID      string `json:"dns_provider_id"`
	DNSCredentialID    string `json:"dns_credential_id"`
	AutoRenew          *bool  `json:"auto_renew"`
	RenewDays          int    `json:"renew_days"`
}

// DNSProviderField 是服务商 API 凭据的一个字段。
type DNSProviderField struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Secret 为 true 时页面用密码框展示，列表只显示掩码。
	Secret bool `json:"secret,omitempty"`
}

// DNSProvider 是 acme.sh 支持的 DNS 服务商插件及所需凭据字段。
type DNSProvider struct {
	ID     string             `json:"id"`
	Name   string             `json:"name"`
	Fields []DNSProviderField `json:"fields"`
}

// DNSProviders 返回内置的 DNS 服务商目录；插件是否可用取决于节点上 acme.sh 的版本。
func DNSProviders() []DNSProvider {
	return []DNSProvider{
		{ID: "dns_ali", Name: "阿里云 DNS", Fields: []DNSProviderField{
			{ID: "Ali_Key", Label: "Ali_Key（Access Key ID）"},
			{ID: "Ali_Secret", Label: "Ali_Secret（Access Key Secret）", Secret: true},
		}},
		{ID: "dns_dp", Name: "DNSPod", Fields: []DNSProviderField{
			{ID: "DP_Id", Label: "DP_Id（API ID）"},
			{ID: "DP_Key", Label: "DP_Key（API Key）", Secret: true},
		}},
		{ID: "dns_cf", Name: "Cloudflare", Fields: []DNSProviderField{
			{ID: "CF_Token", Label: "CF_Token（API Token）", Secret: true},
		}},
		{ID: "dns_he", Name: "Hurricane Electric", Fields: []DNSProviderField{
			{ID: "HE_Username", Label: "HE_Username（用户名）"},
			{ID: "HE_Key", Label: "HE_Key（API Key）", Secret: true},
		}},
		{ID: "dns_aws", Name: "AWS Route 53", Fields: []DNSProviderField{
			{ID: "AWS_ACCESS_KEY_ID", Label: "AWS_ACCESS_KEY_ID"},
			{ID: "AWS_SECRET_ACCESS_KEY", Label: "AWS_SECRET_ACCESS_KEY", Secret: true},
		}},
		{ID: "dns_gd", Name: "GoDaddy", Fields: []DNSProviderField{
			{ID: "GD_Key", Label: "GD_Key（API Key）"},
			{ID: "GD_Secret", Label: "GD_Secret（API Secret）", Secret: true},
		}},
		{ID: "dns_namecom", Name: "Name.com", Fields: []DNSProviderField{
			{ID: "Namecom_Username", Label: "Namecom_Username（用户名）"},
			{ID: "Namecom_Token", Label: "Namecom_Token（API Token）", Secret: true},
		}},
		{ID: "dns_namesilo", Name: "NameSilo", Fields: []DNSProviderField{
			{ID: "Namesilo_Key", Label: "Namesilo_Key（API Key）", Secret: true},
		}},
		{ID: "dns_vultr", Name: "Vultr", Fields: []DNSProviderField{
			{ID: "VULTR_API_KEY", Label: "VULTR_API_KEY（API Key）", Secret: true},
		}},
		{ID: "dns_ovh", Name: "OVH", Fields: []DNSProviderField{
			{ID: "OVH_AK", Label: "OVH_AK（Application Key）"},
			{ID: "OVH_AS", Label: "OVH_AS（Application Secret）", Secret: true},
			{ID: "OVH_EP", Label: "OVH_EP（Endpoint）"},
			{ID: "OVH_CK", Label: "OVH_CK（Consumer Key）", Secret: true},
		}},
	}
}

// FindDNSProvider 按 ID 查找服务商；未找到时返回 nil。
func FindDNSProvider(id string) *DNSProvider {
	for _, provider := range DNSProviders() {
		if provider.ID == id {
			return &provider
		}
	}
	return nil
}

// SSLDNSCredentialEntry 是凭据的一个字段值；Value 只在请求中出现，
// 响应仅返回掩码后的展示值。
type SSLDNSCredentialEntry struct {
	FieldID string `json:"field_id"`
	Label   string `json:"label,omitempty"`
	Value   string `json:"value"`
}

// SSLDNSCredential 是保存在控制中心的 DNS API 凭据（加密存储）。
type SSLDNSCredential struct {
	ID         string `json:"id"`
	NodeID     string `json:"node_id"`
	ProviderID string `json:"provider_id"`
	// ProviderName 是服务商展示名，由服务端填充。
	ProviderName string `json:"provider_name,omitempty"`
	Name         string `json:"name,omitempty"`
	// Entries 只包含字段与掩码值，明文不回传。
	Entries []SSLDNSCredentialEntry `json:"entries"`
	// UsedBy 是引用该凭据的证书数量，删除前提示。
	UsedBy    int       `json:"used_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SSLDNSCredentialInput 是创建/更新凭据的请求体；更新时 Entries 为 nil 表示保留原值。
type SSLDNSCredentialInput struct {
	ProviderID string                  `json:"provider_id"`
	Name       string                  `json:"name"`
	Entries    []SSLDNSCredentialEntry `json:"entries"`
}

// SSLIssueInput 是申请证书的请求体。
type SSLIssueInput struct {
	Domain     string   `json:"domain"`
	AltDomains []string `json:"alt_domains"`
	KeyType    string   `json:"key_type"`
	CA         string   `json:"ca"`
	// ValidationMode 为 http-auto/webroot/standalone/dns。
	ValidationMode string `json:"validation_mode"`
	// WebsiteID 是 http-auto 模式写入 challenge location 的站点。
	WebsiteID string `json:"website_id"`
	Webroot   string `json:"webroot"`
	// DNSProvider 与 CredentialID 用于 DNS 自动验证；DNSMode 为 auto/manual。
	DNSProvider   string `json:"dns_provider"`
	DNSMode       string `json:"dns_mode"`
	CredentialID  string `json:"credential_id"`
	// CredentialValues 允许签发时直接输入凭据（不保存）；提供时优先于 CredentialID。
	CredentialValues map[string]string `json:"credential_values"`
	ChallengeAlias   string            `json:"challenge_alias"`
	AutoRenew        *bool             `json:"auto_renew"`
	RenewDays        int               `json:"renew_days"`
	// DeployWebsiteIDs 是签发成功后自动部署的网站。
	DeployWebsiteIDs []string `json:"deploy_website_ids"`
	// Reissue 为 true 时复用已保存的签发参数重新签发同一张证书。
	Reissue bool `json:"reissue"`
}

// SSLAcmeInstallInput 是安装 acme.sh 的请求体。
type SSLAcmeInstallInput struct {
	// InstallPath 目前只支持 online（curl get.acme.sh）。
	InstallPath string `json:"install_path"`
	Email       string `json:"email"`
	CA          string `json:"ca"`
	EABKid      string `json:"eab_kid"`
	EABHmac     string `json:"eab_hmac"`
}

// SSLDeployInput 是部署/取消部署证书到网站的请求体。
type SSLDeployInput struct {
	WebsiteIDs []string `json:"website_ids"`
}

// SSLPreflightInput 是签发预检的请求体。
type SSLPreflightInput struct {
	Domain         string `json:"domain"`
	ValidationMode string `json:"validation_mode"`
	WebsiteID      string `json:"website_id"`
}

// SSLPreflightCheck 是一条预检结果；Status 为 pass/warn/fail。
type SSLPreflightCheck struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

// SSLPreflightResult 是签发预检的汇总；存在 fail 项时 Passed 为 false。
type SSLPreflightResult struct {
	Passed bool                `json:"passed"`
	Checks []SSLPreflightCheck `json:"checks"`
}

// AcmeInstallPayload 是 acme.install 任务的载荷。
type AcmeInstallPayload struct {
	InstallPath string `json:"install_path"`
	Email       string `json:"email"`
	CA          string `json:"ca"`
	// EAB 凭据在任务入队时不落库，由控制中心在领取/执行时注入。
	EABKid  string `json:"eab_kid,omitempty"`
	EABHmac string `json:"eab_hmac,omitempty"`
}

// AcmeSettingsPayload 是 acme.settings 任务的载荷：注册账户并设置默认 CA。
type AcmeSettingsPayload struct {
	Email   string `json:"email"`
	CA      string `json:"ca"`
	EABKid  string `json:"eab_kid,omitempty"`
	EABHmac string `json:"eab_hmac,omitempty"`
}

// SSLIssuePayload 是 ssl.issue 任务的载荷。DNSEnv 与 EAB 凭据是敏感值，
// 持久化的载荷只携带 CredentialID，由控制中心在 Agent 领取任务时解密注入，
// 本机节点在执行时注入，数据库中的任务记录不保存明文。
type SSLIssuePayload struct {
	CertificateID  string   `json:"certificate_id"`
	Domain         string   `json:"domain"`
	AltDomains     []string `json:"alt_domains,omitempty"`
	KeyType        string   `json:"key_type"`
	CA             string   `json:"ca,omitempty"`
	Email          string   `json:"email,omitempty"`
	EABKid         string   `json:"eab_kid,omitempty"`
	EABHmac        string   `json:"eab_hmac,omitempty"`
	ValidationMode string   `json:"validation_mode"`
	// WebsiteID 是 http-auto 模式注入 challenge location 的站点。
	WebsiteID      string `json:"website_id,omitempty"`
	Webroot        string `json:"webroot,omitempty"`
	StandalonePort int    `json:"standalone_port,omitempty"`
	DNSProvider    string `json:"dns_provider,omitempty"`
	DNSMode        string `json:"dns_mode,omitempty"`
	CredentialID   string `json:"credential_id,omitempty"`
	// DNSEnv 是服务商 API 凭据的环境变量，领取时注入，不落库。
	DNSEnv         map[string]string `json:"dns_env,omitempty"`
	ChallengeAlias string            `json:"challenge_alias,omitempty"`
	DeployWebsiteIDs []string        `json:"deploy_website_ids,omitempty"`
	// Websites 是排队时的完整网站快照：challenge 注入与签发后部署都基于该快照。
	Websites []Website `json:"websites,omitempty"`
	// ManualContinue 为 true 表示 DNS 手动验证的第二阶段：TXT 已添加，继续完成签发。
	ManualContinue bool `json:"manual_continue,omitempty"`
}

// SSLActionPayload 是 ssl.renew/ssl.revoke/ssl.delete 任务的载荷。
type SSLActionPayload struct {
	CertificateID string `json:"certificate_id"`
	Domain        string `json:"domain"`
	ECC           bool   `json:"ecc"`
	// Force 表示强制续期（--renew --force），重新签发与手动续期使用。
	Force bool `json:"force,omitempty"`
	// DNSMode 与 DNSEnv 供手动 DNS 验证的强制续期使用（第二阶段）。
	DNSMode string            `json:"dns_mode,omitempty"`
	DNSEnv  map[string]string `json:"dns_env,omitempty"`
	CredentialID string       `json:"credential_id,omitempty"`
}

// SSLDeployPayload 是 ssl.deploy 任务的载荷；Websites 是应用后的完整期望网站列表，
// 与 website.apply 相同由执行方重新校验后整体应用。
type SSLDeployPayload struct {
	CertificateID string `json:"certificate_id"`
	Domain        string `json:"domain"`
	// Undeploy 为 true 表示取消部署：Websites 中相关站点已清除 SSL 配置。
	Undeploy bool      `json:"undeploy,omitempty"`
	WebsiteIDs []string `json:"website_ids,omitempty"`
	Websites  []Website `json:"websites"`
}

// AgentSSLCertRef 是控制中心下发给 Agent 的待解析证书引用。
type AgentSSLCertRef struct {
	ID      string `json:"id"`
	Domain  string `json:"domain"`
	ECC     bool   `json:"ecc"`
	CertDir string `json:"cert_dir,omitempty"`
}

// AgentSSLFileRequest 是控制中心下发给 Agent 的证书文件读取请求。
// Path 是证书记录中上报的节点绝对路径，为空时由 Agent 按 CertDir/File 解析。
type AgentSSLFileRequest struct {
	ID      string `json:"id"`
	CertID  string `json:"cert_id"`
	Domain  string `json:"domain"`
	ECC     bool   `json:"ecc"`
	CertDir string `json:"cert_dir,omitempty"`
	File    string `json:"file"`
	Path    string `json:"path,omitempty"`
}

// AgentSSLFileResult 是 Agent 读取证书文件的回报；Found 为 false 时文件不存在或不可读，
// Content 为文件原文（PEM 私钥等敏感内容只在内存中转，不落库）。
type AgentSSLFileResult struct {
	ID      string `json:"id"`
	Found   bool   `json:"found"`
	Content string `json:"content,omitempty"`
	Error   string `json:"error,omitempty"`
}

// AgentSSLCertStatus 是 Agent 解析证书文件后上报的状态；Found 为 false 表示
// 节点上不存在证书文件（尚未签发成功或已被清理）。ChallengeRecords 非空时表示
// DNS 手动验证第一阶段产生的待添加 TXT 记录。
type AgentSSLCertStatus struct {
	ID               string                  `json:"id"`
	Found            bool                    `json:"found"`
	NotBefore        *time.Time              `json:"not_before,omitempty"`
	NotAfter         *time.Time              `json:"not_after,omitempty"`
	Serial           string                  `json:"serial,omitempty"`
	Issuer           string                  `json:"issuer,omitempty"`
	Fingerprint      string                  `json:"fingerprint,omitempty"`
	PublicKeyAlgo    string                  `json:"public_key_algo,omitempty"`
	KeyType          string                  `json:"key_type,omitempty"`
	AltDomains       []string                `json:"alt_domains,omitempty"`
	CertDir          string                  `json:"cert_dir,omitempty"`
	Files            []SSLCertFile           `json:"files,omitempty"`
	ChallengeRecords []SSLChallengeRecord    `json:"challenge_records,omitempty"`
}

// WebsiteSSL 是站点部署证书后的 HTTPS 配置。Enabled 为 true 时 server 块
// 追加 443 监听与证书指令；CertPath/KeyPath 是节点上的绝对路径。
type WebsiteSSL struct {
	Enabled  bool   `json:"enabled"`
	CertID   string `json:"cert_id,omitempty"`
	CertPath string `json:"cert_path,omitempty"`
	KeyPath  string `json:"key_path,omitempty"`
}

// AcmeCertDirName 返回 acme.sh 证书目录名：泛域名的 * 被转义为 _，
// ECC 证书目录追加 _ecc 后缀。
func AcmeCertDirName(domain string, ecc bool) string {
	name := strings.ReplaceAll(domain, "*", "_")
	if ecc {
		name += "_ecc"
	}
	return name
}

// AcmeKeyFileName 返回证书目录内私钥文件的文件名（与 acme.sh 的转义规则一致）。
func AcmeKeyFileName(domain string) string {
	return strings.ReplaceAll(domain, "*", "_") + ".key"
}

// SSLCertificateMatchesDomain 判断证书（主域名 + SAN）是否覆盖给定域名；
// 泛域名证书 *.example.com 覆盖其下一级的任意单标签子域名。
func SSLCertificateMatchesDomain(domain string, altDomains []string, target string) bool {
	names := append([]string{domain}, altDomains...)
	for _, name := range names {
		if strings.EqualFold(name, target) {
			return true
		}
		if strings.HasPrefix(name, "*.") {
			suffix := name[1:] // ".example.com"
			if strings.HasSuffix(target, suffix) {
				label := strings.TrimSuffix(target, suffix)
				if label != "" && !strings.Contains(label, ".") {
					return true
				}
			}
		}
	}
	return false
}
