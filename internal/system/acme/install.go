//go:build linux

package acme

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"host-hive/internal/platform/commandutil"
	"host-hive/pkg/types"
)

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
			return commandutil.Error("设置默认 CA 失败", err, result)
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
		return commandutil.Error("注册 ACME 账户失败", err, result)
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
		return commandutil.Error("升级 acme.sh 失败", err, result)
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
		return commandutil.Error("执行续期检查失败", err, result)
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
			return commandutil.Error("设置默认 CA 失败", err, result)
		}
	}
	if payload.Email != "" {
		if err := m.registerAccount(ctx, home, payload.Email, payload.EABKid, payload.EABHmac, payload.CA); err != nil {
			return err
		}
	}
	return nil
}
