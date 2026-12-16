//go:build linux

package acme

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"host-hive/internal/platform/commandutil"
	"host-hive/pkg/types"
)

// IssueCertificate 按载荷签发证书，成功后把证书登记到 acme.sh 的续期计划中
// （--install-cert 指向证书目录内的文件并附带 nginx reload 钩子，续期时自动重载）。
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
		return "", nil, commandutil.Error("签发证书失败", err, result)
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
		return commandutil.Error("续期证书失败", err, result)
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
		return commandutil.Error("吊销证书失败", err, result)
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
			return commandutil.Error("删除证书记录失败", err, result)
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
		return commandutil.Error("登记证书部署路径失败", err, result)
	}
	return nil
}

func acmeCertDir(home, domain string, ecc bool) string {
	return filepath.Join(home, types.AcmeCertDirName(domain, ecc))
}

func acmeKeyLength(keyType string) string {
	if keyType == types.SSLKeyTypeRSA {
		return "2048"
	}
	// acme.sh 3.1.x 起不再推荐 ec-256，默认使用 ec-384。
	return "ec-384"
}

func acmeECC(keyType string) bool { return keyType != types.SSLKeyTypeRSA }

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

// ResolveChallengeWebroot 返回 http-auto 模式使用的 challenge 目录。
func ResolveChallengeWebroot(webroot string) string {
	if webroot != "" {
		return webroot
	}
	return acmeChallengeWebroot
}
