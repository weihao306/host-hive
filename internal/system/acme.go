//go:build linux

package system

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"host-hive/pkg/types"
)

// AcmeManager 执行节点上的 acme.sh 操作。Runner 与 ShRunner 注入便于测试：
// Runner 执行外部命令，ShRunner 执行带环境变量的 shell 片段（在线安装使用）。
// Home 留空时自动检测（/root/.acme.sh、$HOME/.acme.sh 或 PATH 中的 acme.sh）。
type AcmeManager struct {
	Home     string
	Runner   func(ctx context.Context, name string, args ...string) ([]byte, error)
	ShRunner func(ctx context.Context, env []string, script string) ([]byte, error)
}

const (
	// acmeChallengeWebroot 是 http-auto 验证写入 challenge location 的默认根目录，
	// 由签发任务创建并由 Nginx 直接静态服务。
	acmeChallengeWebroot = "/var/www/acme-challenge"
	// acmeDefaultStandalonePort 是 standalone 模式临时监听的端口。
	acmeDefaultStandalonePort = 80
	// acmeCronMinute/acmeCronHour 是安装时写入的续期 cron 时间（每天 00:32）。
	acmeCronMinute = "32"
	acmeCronHour   = "0"
)

var acmeVersionPattern = regexp.MustCompile(`\bv[0-9][0-9A-Za-z.-]*`)
var acmeAccountFieldPattern = regexp.MustCompile(`(?m)^([A-Za-z0-9_]+)='([^']*)'`)

// DetectAcme 检测节点上的 acme.sh 环境：可执行文件、版本、安装目录、账户邮箱、
// 默认 CA 与续期 cron。未安装时 Installed 为 false。
func (m AcmeManager) DetectAcme() types.AcmeStatus {
	status := types.AcmeStatus{}
	home := m.Home
	if home == "" {
		home = DetectAcmeHome()
	}
	if home == "" {
		return status
	}
	binary := filepath.Join(home, "acme.sh")
	if _, err := os.Stat(binary); err != nil {
		// acme.sh 可能只装在 PATH 中（指向脚本本体）。
		if path, lookErr := exec.LookPath("acme.sh"); lookErr == nil {
			binary = path
		} else {
			return status
		}
	}
	status.Installed = true
	status.Home = home
	if output, err := m.run(context.Background(), binary, "--version"); err == nil {
		if match := acmeVersionPattern.FindString(string(output)); match != "" {
			status.Version = match
		}
	}
	email, caServer := parseAcmeAccountConf(filepath.Join(home, "account.conf"))
	status.Email = email
	status.CA = types.AcmeCAFromServer(caServer)
	if status.CA == "" && caServer == "" {
		// acme.sh 3.x 未显式设置时默认 ZeroSSL。
		status.CA = types.AcmeCAZeroSSL
	}
	status.CAName = types.AcmeCANames[status.CA]
	status.Cron = m.acmeCronInstalled(context.Background())
	return status
}

// DetectAcmeHome 返回 acme.sh 的安装目录，按 /root/.acme.sh、$HOME/.acme.sh、
// PATH 中的可执行文件所在目录顺序查找；找不到返回空。
func DetectAcmeHome() string {
	candidates := []string{"/root/.acme.sh"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".acme.sh"))
	}
	for _, candidate := range candidates {
		if info, err := os.Stat(filepath.Join(candidate, "acme.sh")); err == nil && !info.IsDir() {
			return candidate
		}
	}
	if path, err := exec.LookPath("acme.sh"); err == nil {
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		return filepath.Dir(path)
	}
	return ""
}

// parseAcmeAccountConf 解析 account.conf 中的账户邮箱与 CA 服务器。
func parseAcmeAccountConf(path string) (email, caServer string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	for _, match := range acmeAccountFieldPattern.FindAllStringSubmatch(string(data), -1) {
		switch match[1] {
		case "ACCOUNT_EMAIL":
			email = match[2]
		case "ACCOUNT_CA_SERVER":
			caServer = match[2]
		}
	}
	return email, caServer
}

// acmeCronInstalled 检查 root 的 crontab 中是否登记了 acme.sh --cron。
func (m AcmeManager) acmeCronInstalled(ctx context.Context) bool {
	if os.Geteuid() != 0 {
		// 非 root 无法读取 crontab；acme.sh 以 root 安装时 cron 属于 root。
		return false
	}
	output, err := m.run(ctx, "crontab", "-l")
	if err != nil {
		return false
	}
	return strings.Contains(string(output), "acme.sh") && strings.Contains(string(output), "--cron")
}

// InstallAcme 在线安装 acme.sh（curl https://get.acme.sh），注册 ACME 账户并
// 写入每天 00:32 的续期 cron。output 用于转发安装输出。
func (m AcmeManager) InstallAcme(ctx context.Context, payload types.AcmeInstallPayload, output func(string)) error {
	if payload.InstallPath != "" && payload.InstallPath != types.AcmeInstallOnline {
		return fmt.Errorf("不支持的安装方式：%s", payload.InstallPath)
	}
	home := m.Home
	if home == "" {
		home = DetectAcmeHome()
	}
	if home != "" {
		if _, err := os.Stat(filepath.Join(home, "acme.sh")); err == nil {
			// 已安装：只执行账户注册与 cron 配置，保持幂等。
			return m.finishInstall(ctx, home, payload, output)
		}
	}
	script := "curl -sSL https://get.acme.sh | sh -s email=" + shellQuote(payload.Email)
	result, err := m.runSh(ctx, nil, script)
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return fmt.Errorf("在线安装 acme.sh 失败：%w", err)
	}
	if home == "" {
		home = DetectAcmeHome()
	}
	if home == "" {
		return errors.New("安装完成后未找到 acme.sh")
	}
	return m.finishInstall(ctx, home, payload, output)
}

// finishInstall 设置默认 CA、注册账户并写入续期 cron。
func (m AcmeManager) finishInstall(ctx context.Context, home string, payload types.AcmeInstallPayload, output func(string)) error {
	binary := filepath.Join(home, "acme.sh")
	if ca := types.AcmeCAServer(payload.CA); ca != "" {
		args := []string{"--home", home, "--set-default-ca", "--server", ca}
		if result, err := m.run(ctx, binary, args...); err != nil {
			return commandError("设置默认 CA 失败", err, result)
		}
	}
	if err := m.registerAccount(ctx, home, payload.Email, payload.EABKid, payload.EABHmac, payload.CA); err != nil {
		return err
	}
	if err := m.installCron(ctx, home); err != nil {
		if output != nil {
			output(fmt.Sprintf("写入续期 cron 失败：%v\n", err))
		}
	}
	return nil
}

// registerAccount 注册 ACME 账户；ZeroSSL 的 EAB 凭据只在注册时需要。
// account.conf 保存后，签发与续期复用同一账户。
func (m AcmeManager) registerAccount(ctx context.Context, home, email, eabKid, eabHmac, ca string) error {
	args := []string{"--home", home, "--register-account", "-m", email}
	if types.AcmeCAServer(ca) != "" {
		args = append(args, "--server", types.AcmeCAServer(ca))
	}
	if eabKid != "" && eabHmac != "" {
		args = append(args, "--eab-kid", eabKid, "--eab-hmac", eabHmac)
	}
	if result, err := m.run(ctx, filepath.Join(home, "acme.sh"), args...); err != nil {
		return commandError("注册 ACME 账户失败", err, result)
	}
	return nil
}

// installCron 写入每天 00:32 的续期 cron：先移除安装脚本生成的随机时间条目，
// 再追加固定时间条目，保证页面展示的计划时间与实际一致。
func (m AcmeManager) installCron(ctx context.Context, home string) error {
	if os.Geteuid() != 0 {
		return errors.New("写入续期 cron 需要 root")
	}
	if _, err := m.run(ctx, filepath.Join(home, "acme.sh"), "--home", home, "--uninstall-cronjob"); err != nil {
		// 首次安装可能没有旧条目，失败不阻断。
		_ = err
	}
	existing, err := m.run(ctx, "crontab", "-l")
	if err != nil {
		existing = nil
	}
	entry := fmt.Sprintf("%s %s * * * %s --home %s --cron > /dev/null 2>&1",
		acmeCronMinute, acmeCronHour, shellQuote(filepath.Join(home, "acme.sh")), shellQuote(home))
	lines := []string{}
	for _, line := range strings.Split(strings.TrimSpace(string(existing)), "\n") {
		line = strings.TrimSpace(line)
		if line != "" && !strings.Contains(line, "acme.sh") {
			lines = append(lines, line)
		}
	}
	lines = append(lines, entry)
	content := strings.Join(lines, "\n") + "\n"
	if _, err := m.runStdin(ctx, content, "crontab", "-"); err != nil {
		return fmt.Errorf("写入 crontab 失败：%w", err)
	}
	return nil
}

// UpgradeAcme 升级 acme.sh 到最新版本。
func (m AcmeManager) UpgradeAcme(ctx context.Context, output func(string)) error {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return err
	}
	result, err := m.run(ctx, binary, "--home", home, "--upgrade")
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return commandError("升级 acme.sh 失败", err, result)
	}
	return nil
}

// RenewCheckAcme 立即执行一次 acme.sh --cron：检查全部证书并对到期证书续期。
func (m AcmeManager) RenewCheckAcme(ctx context.Context, output func(string)) error {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return err
	}
	result, err := m.run(ctx, binary, "--home", home, "--cron")
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return commandError("执行续期检查失败", err, result)
	}
	return nil
}

// ApplyAcmeSettings 注册账户并设置默认 CA（ACME 设置保存后下发）。
func (m AcmeManager) ApplyAcmeSettings(ctx context.Context, payload types.AcmeSettingsPayload) error {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return err
	}
	if ca := types.AcmeCAServer(payload.CA); ca != "" {
		if result, err := m.run(ctx, binary, "--home", home, "--set-default-ca", "--server", ca); err != nil {
			return commandError("设置默认 CA 失败", err, result)
		}
	}
	if payload.Email != "" {
		if err := m.registerAccount(ctx, home, payload.Email, payload.EABKid, payload.EABHmac, payload.CA); err != nil {
			return err
		}
	}
	return nil
}

// IssueCertificate 按载荷签发证书，成功后把证书登记到 acme.sh 的续期计划中
//（--install-cert 指向证书目录内的文件并附带 nginx reload 钩子，续期时自动重载）。
// 返回证书目录。手动 DNS 验证（ManualContinue 为 false）只输出 TXT 记录，
// 解析结果保存在 challengeRecords 中返回，证书尚未完成签发。
func (m AcmeManager) IssueCertificate(ctx context.Context, payload types.SSLIssuePayload, output func(string)) (certDir string, challengeRecords []types.SSLChallengeRecord, err error) {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return "", nil, err
	}
	args := []string{"--home", home, "--issue"}
	if ca := types.AcmeCAServer(payload.CA); ca != "" {
		args = append(args, "--server", ca)
	}
	if payload.Email != "" {
		args = append(args, "-m", payload.Email)
	}
	args = append(args, "-d", payload.Domain)
	for _, alt := range payload.AltDomains {
		if strings.TrimSpace(alt) != "" {
			args = append(args, "-d", strings.TrimSpace(alt))
		}
	}
	args = append(args, "--keylength", acmeKeyLength(payload.KeyType))
	webroot := payload.Webroot
	switch payload.ValidationMode {
	case types.SSLValidationHTTPAuto:
		if webroot == "" {
			webroot = acmeChallengeWebroot
		}
		if err := os.MkdirAll(webroot, 0o755); err != nil {
			return "", nil, fmt.Errorf("创建 challenge 目录失败：%w", err)
		}
		args = append(args, "--webroot", webroot)
	case types.SSLValidationWebroot:
		if webroot == "" {
			return "", nil, errors.New("webroot 验证方式需要指定目录")
		}
		if err := os.MkdirAll(webroot, 0o755); err != nil {
			return "", nil, fmt.Errorf("创建 challenge 目录失败：%w", err)
		}
		args = append(args, "--webroot", webroot)
	case types.SSLValidationStandalone:
		args = append(args, "--standalone")
		if payload.StandalonePort > 0 && payload.StandalonePort != acmeDefaultStandalonePort {
			args = append(args, "--httpport", strconv.Itoa(payload.StandalonePort))
		}
	case types.SSLValidationDNS:
		if payload.DNSMode == types.SSLDNSModeManual {
			// 手动模式：第一阶段 --issue 只输出 TXT 值后退出，第二阶段由下方追加 --renew --force。
			args = append(args, "--dns", "--yes-I-know-dns-manual-mode-enough-go-ahead-please")
		} else {
			if payload.DNSProvider == "" {
				return "", nil, errors.New("DNS 自动验证需要指定服务商")
			}
			args = append(args, "--dns", payload.DNSProvider)
		}
	default:
		return "", nil, fmt.Errorf("不支持的验证方式：%s", payload.ValidationMode)
	}
	if payload.ChallengeAlias != "" && payload.ValidationMode == types.SSLValidationDNS {
		args = append(args, "--challenge-alias", payload.ChallengeAlias)
	}
	if payload.DNSMode == types.SSLDNSModeManual && payload.ManualContinue {
		// 手动模式第二阶段：TXT 已添加，用 --renew --force 继续完成签发。
		args = append(args, "--renew", "--force")
	}
	result, err := m.runEnv(ctx, acmeEnvList(payload.DNSEnv), binary, args...)
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return "", nil, commandError("签发证书失败", err, result)
	}
	if payload.DNSMode == types.SSLDNSModeManual && !payload.ManualContinue {
		records := parseAcmeChallengeRecords(string(result))
		if len(records) == 0 {
			// 解析不到 TXT 值时保留原始输出尾部，供页面展示。
			records = []types.SSLChallengeRecord{{Domain: "_acme-challenge." + payload.Domain, Value: tailOutput(string(result), 400)}}
		}
		return "", records, nil
	}
	certDir, err = m.ResolveCertDir(home, payload.Domain, payload.KeyType)
	if err != nil {
		return "", nil, err
	}
	if err := m.installCertificate(ctx, home, payload.Domain, acmeECC(payload.KeyType), certDir, output); err != nil {
		return certDir, nil, err
	}
	return certDir, nil, nil
}

// RenewCertificate 强制续期一张证书。acme.sh 会按 --install-cert 登记的路径
// 更新文件并执行 reload 钩子。
func (m AcmeManager) RenewCertificate(ctx context.Context, payload types.SSLActionPayload, output func(string)) error {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return err
	}
	args := []string{"--home", home, "--renew", "-d", payload.Domain, "--force"}
	if payload.ECC {
		args = append(args, "--ecc")
	}
	if payload.DNSMode == types.SSLDNSModeManual {
		args = append(args, "--dns", "--yes-I-know-dns-manual-mode-enough-go-ahead-please")
	}
	result, err := m.runEnv(ctx, acmeEnvList(payload.DNSEnv), binary, args...)
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return commandError("续期证书失败", err, result)
	}
	return nil
}

// RevokeCertificate 向 CA 吊销证书；吊销不可撤销。
func (m AcmeManager) RevokeCertificate(ctx context.Context, payload types.SSLActionPayload, output func(string)) error {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return err
	}
	args := []string{"--home", home, "--revoke-cert", "-d", payload.Domain}
	if payload.ECC {
		args = append(args, "--ecc")
	}
	result, err := m.runEnv(ctx, acmeEnvList(payload.DNSEnv), binary, args...)
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return commandError("吊销证书失败", err, result)
	}
	return nil
}

// RemoveCertificate 删除 acme.sh 中的证书记录与证书目录。
func (m AcmeManager) RemoveCertificate(ctx context.Context, payload types.SSLActionPayload, output func(string)) error {
	home, binary, err := m.acmeBinary()
	if err != nil {
		return err
	}
	args := []string{"--home", home, "--remove", "-d", payload.Domain}
	if payload.ECC {
		args = append(args, "--ecc")
	}
	result, err := m.runEnv(ctx, acmeEnvList(payload.DNSEnv), binary, args...)
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		// 记录已不存在时 acme.sh 可能报错，继续清理目录。
		if !strings.Contains(strings.ToLower(string(result)), "not found") {
			return commandError("删除证书记录失败", err, result)
		}
	}
	certDir := acmeCertDir(home, payload.Domain, payload.ECC)
	if err := os.RemoveAll(certDir); err != nil {
		return fmt.Errorf("删除证书目录失败：%w", err)
	}
	return nil
}

// ResolveCertDir 返回证书目录：<home>/<域名> 或 <home>/<域名>_ecc（不存在时按
// 密钥类型推测）。签发完成后目录一定存在，直接拼接即可。
func (m AcmeManager) ResolveCertDir(home, domain, keyType string) (string, error) {
	ecc := acmeECC(keyType)
	if _, err := os.Stat(acmeCertDir(home, domain, ecc)); err == nil {
		return acmeCertDir(home, domain, ecc), nil
	}
	if _, err := os.Stat(acmeCertDir(home, domain, !ecc)); err == nil {
		return acmeCertDir(home, domain, !ecc), nil
	}
	return acmeCertDir(home, domain, ecc), nil
}

// installCertificate 把证书登记进续期计划：--install-cert 指向证书目录内文件，
// 续期时 acme.sh 重写文件并执行 nginx reload，实现自动重新部署。
func (m AcmeManager) installCertificate(ctx context.Context, home, domain string, ecc bool, certDir string, output func(string)) error {
	fullchain := filepath.Join(certDir, "fullchain.cer")
	key := filepath.Join(certDir, types.AcmeKeyFileName(domain))
	if _, err := os.Stat(key); err != nil {
		// 泛域名等场景下 acme.sh 会转义文件名（* → _），按目录内唯一的 .key 文件兜底。
		if matches, globErr := filepath.Glob(filepath.Join(certDir, "*.key")); globErr == nil && len(matches) == 1 {
			key = matches[0]
		}
	}
	ca := filepath.Join(certDir, "ca.cer")
	args := []string{"--home", home, "--install-cert", "-d", domain}
	if ecc {
		args = append(args, "--ecc")
	}
	args = append(args, "--fullchain-file", fullchain, "--key-file", key, "--ca-file", ca, "--reloadcmd", "nginx -s reload")
	result, err := m.run(ctx, binaryPath(home), args...)
	if output != nil {
		output(string(result) + "\n")
	}
	if err != nil {
		return commandError("登记证书部署路径失败", err, result)
	}
	return nil
}

func binaryPath(home string) string { return filepath.Join(home, "acme.sh") }

// acmeBinary 返回安装目录与 acme.sh 可执行文件路径；未安装时报错。
func (m AcmeManager) acmeBinary() (home string, binary string, err error) {
	home = m.Home
	if home == "" {
		home = DetectAcmeHome()
	}
	if home == "" {
		return "", "", errors.New("未安装 acme.sh")
	}
	binary = binaryPath(home)
	if _, statErr := os.Stat(binary); statErr != nil {
		return "", "", errors.New("未安装 acme.sh")
	}
	return home, binary, nil
}

func acmeCertDir(home, domain string, ecc bool) string {
	return filepath.Join(home, types.AcmeCertDirName(domain, ecc))
}

func acmeKeyLength(keyType string) string {
	if keyType == types.SSLKeyTypeRSA {
		return "2048"
	}
	return "ec-256"
}

func acmeECC(keyType string) bool { return keyType != types.SSLKeyTypeRSA }

func acmeEnvList(env map[string]string) []string {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for key := range env {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make([]string, 0, len(env))
	for _, key := range keys {
		result = append(result, key+"="+env[key])
	}
	return result
}

// acmeChallengePattern 匹配 acme.sh 手动模式输出的 TXT 记录行。
var acmeChallengeDomainPattern = regexp.MustCompile(`(?i)domain\s*:\s*([^\s]+)`)
var acmeChallengeValuePattern = regexp.MustCompile(`(?i)txt value\s*:\s*'?([^'\s]+)'?`)

// parseAcmeChallengeRecords 从 acme.sh 输出中解析手动模式待添加的 TXT 记录。
func parseAcmeChallengeRecords(output string) []types.SSLChallengeRecord {
	var records []types.SSLChallengeRecord
	domain := ""
	for _, line := range strings.Split(output, "\n") {
		if match := acmeChallengeDomainPattern.FindStringSubmatch(line); match != nil {
			// acme.sh 输出的域名带单引号，去掉引号后保存。
			domain = strings.Trim(match[1], `'"`)
			continue
		}
		if match := acmeChallengeValuePattern.FindStringSubmatch(line); match != nil && domain != "" {
			records = append(records, types.SSLChallengeRecord{Domain: domain, Value: match[1]})
			domain = ""
		}
	}
	return records
}

func tailOutput(output string, limit int) string {
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) > 12 {
		lines = lines[len(lines)-12:]
	}
	result := strings.Join(lines, "\n")
	if len(result) > limit {
		result = "…" + result[len(result)-limit:]
	}
	return result
}

// ParseCertificateFiles 解析证书目录中的证书文件，返回证书详情。
// fullchain.cer 的第一张证书是终端实体证书；目录内的其他 .cer/.key 文件只统计大小。
func ParseCertificateFiles(certDir string) (types.AgentSSLCertStatus, error) {
	status := types.AgentSSLCertStatus{CertDir: certDir}
	fullchain := filepath.Join(certDir, "fullchain.cer")
	data, err := os.ReadFile(fullchain)
	if err != nil {
		return status, fmt.Errorf("读取证书文件失败：%w", err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return status, errors.New("证书文件不是合法的 PEM 格式")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return status, fmt.Errorf("解析证书失败：%w", err)
	}
	notBefore := cert.NotBefore.UTC()
	notAfter := cert.NotAfter.UTC()
	status.Found = true
	status.NotBefore = &notBefore
	status.NotAfter = &notAfter
	status.Serial = formatCertHex(cert.SerialNumber.Bytes())
	status.Issuer = cert.Issuer.CommonName
	if len(cert.Issuer.Organization) > 0 {
		status.Issuer = strings.Join(cert.Issuer.Organization, ", ") + " · " + cert.Issuer.CommonName
	}
	sum := sha256.Sum256(cert.Raw)
	status.Fingerprint = formatCertHex(sum[:])
	status.PublicKeyAlgo = certPublicKeyAlgo(cert)
	status.KeyType = types.SSLKeyTypeECC
	if _, ok := cert.PublicKey.(*rsa.PublicKey); ok {
		status.KeyType = types.SSLKeyTypeRSA
	}
	// 证书的第一个 SAN 是主域名；泛域名证书目录名经过 acme.sh 转义（* → _），
	// 因此以证书内容为准，不从目录名推导。
	if len(cert.DNSNames) > 1 {
		status.AltDomains = cert.DNSNames[1:]
	}
	status.Files = []types.SSLCertFile{
		{Name: "fullchain.cer", Path: fullchain, Size: int64(len(data))},
	}
	if entries, err := os.ReadDir(certDir); err == nil {
		for _, entry := range entries {
			name := entry.Name()
			// 只登记证书与密钥文件（.cer/.key），conf、csr 等辅助文件不进入列表；
			// fullchain.cer 已在上方单独登记，跳过避免重复。
			if entry.IsDir() || name == "fullchain.cer" ||
				(!strings.HasSuffix(name, ".key") && !strings.HasSuffix(name, ".cer")) {
				continue
			}
			if info, err := entry.Info(); err == nil {
				status.Files = append(status.Files, types.SSLCertFile{Name: name, Path: filepath.Join(certDir, name), Size: info.Size()})
			}
		}
		sort.Slice(status.Files, func(i, j int) bool { return status.Files[i].Name < status.Files[j].Name })
	}
	return status, nil
}

// rsaPublicKey 与 ecdsaPublicKey 只用于类型断言判断密钥类型。

// certPublicKeyAlgo 返回证书的公钥算法描述，例如「ECDSA P-256 · ecdsa-with-SHA384」。
func certPublicKeyAlgo(cert *x509.Certificate) string {
	switch pub := cert.PublicKey.(type) {
	case *ecdsa.PublicKey:
		return "ECDSA " + pub.Curve.Params().Name + " · " + cert.SignatureAlgorithm.String()
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d · %s", pub.N.BitLen(), cert.SignatureAlgorithm)
	default:
		return cert.PublicKeyAlgorithm.String()
	}
}

// formatCertHex 把字节序列格式化为冒号分隔的大写十六进制（每字节一组）。
func formatCertHex(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	hexed := make([]string, 0, len(data))
	for _, value := range data {
		hexed = append(hexed, strings.ToUpper(hex.EncodeToString([]byte{value})))
	}
	return strings.Join(hexed, ":")
}

func shellQuote(value string) string {
	if value == "" {
		return "''"
	}
	if !strings.ContainsAny(value, `"'$\\`+"`") {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func (m AcmeManager) run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if m.Runner != nil {
		return m.Runner(ctx, name, args...)
	}
	cmd := exec.CommandContext(ctx, name, args...)
	return cmd.CombinedOutput()
}

func (m AcmeManager) runEnv(ctx context.Context, env []string, name string, args ...string) ([]byte, error) {
	if len(env) == 0 {
		return m.run(ctx, name, args...)
	}
	script := "env " + strings.Join(envQuote(env), " ") + " " + shellQuote(name) + " " + commandArgsQuote(args)
	return m.runSh(ctx, nil, script)
}

func (m AcmeManager) runSh(ctx context.Context, env []string, script string) ([]byte, error) {
	if m.ShRunner != nil {
		return m.ShRunner(ctx, env, script)
	}
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Env = append(os.Environ(), env...)
	return cmd.CombinedOutput()
}

// runStdin 通过 stdin 传递内容执行命令（写入 crontab 使用）。
func (m AcmeManager) runStdin(ctx context.Context, stdin string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin = strings.NewReader(stdin)
	cmd.Env = os.Environ()
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	err := cmd.Run()
	return output.Bytes(), err
}

func envQuote(env []string) []string {
	result := make([]string, 0, len(env))
	for _, entry := range env {
		result = append(result, shellQuote(entry))
	}
	return result
}

func commandArgsQuote(args []string) string {
	quoted := make([]string, 0, len(args))
	for _, arg := range args {
		quoted = append(quoted, shellQuote(arg))
	}
	return strings.Join(quoted, " ")
}

// ResolveChallengeWebroot 返回 http-auto 模式使用的 challenge 目录。
func ResolveChallengeWebroot(webroot string) string {
	if webroot != "" {
		return webroot
	}
	return acmeChallengeWebroot
}
