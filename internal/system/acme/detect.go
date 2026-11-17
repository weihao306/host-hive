//go:build linux

package acme

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"host-hive/pkg/types"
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
