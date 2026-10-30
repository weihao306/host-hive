//go:build linux

package system

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"

	"host-hive/pkg/types"
)

type packageManager struct {
	name string
	path string
}

type lookPathFunc func(string) (string, error)
type commandRunner func(context.Context, string, ...string) ([]byte, error)

var errNginxInstallUnsupported = errors.New("Nginx package installation is not supported on this system")

// StartNginx enables the systemd unit at boot and starts it now.
func StartNginx(ctx context.Context) error {
	return runNginxSystemctl(ctx, "start and enable Nginx", "enable", "--now", "nginx")
}

// StopNginx 停止 Nginx 服务，保留既有开机自启设置。
func StopNginx(ctx context.Context) error {
	return runNginxSystemctl(ctx, "stop Nginx", "stop", "nginx")
}

// RestartNginx 重启 Nginx 服务。
func RestartNginx(ctx context.Context) error {
	return runNginxSystemctl(ctx, "restart Nginx", "restart", "nginx")
}

// ReloadNginx 重载 Nginx 配置，不中断服务。
func ReloadNginx(ctx context.Context) error {
	return runNginxSystemctl(ctx, "reload Nginx", "reload", "nginx")
}

// runNginxSystemctl 通过 systemd 执行 Nginx 服务操作；非 root 时使用 sudo -n，避免交互式密码提示挂起。
func runNginxSystemctl(ctx context.Context, description string, args ...string) error {
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd systemctl is not available")
	}
	command := "systemctl"
	if os.Geteuid() != 0 {
		sudo, err := exec.LookPath("sudo")
		if err != nil {
			return errors.New("Nginx service operation requires root or sudo -n")
		}
		command = sudo
		args = append([]string{"-n", "systemctl"}, args...)
	}
	output, err := exec.CommandContext(ctx, command, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", description, err, strings.TrimSpace(string(output)))
	}
	return nil
}

// UninstallNginx 使用系统包管理器移除 Nginx 软件包；软件包脚本会同时停止服务并取消开机自启。
func UninstallNginx(ctx context.Context) error {
	values, err := readOSRelease("/etc/os-release")
	if err != nil {
		return fmt.Errorf("read operating system information: %w", err)
	}
	manager, ok := packageManagerForOS(values["ID"], values["ID_LIKE"], exec.LookPath)
	if !ok {
		return errors.New("Nginx package manager uninstall is not supported on this system")
	}
	return runPackageManagerCommand(ctx, manager, os.Geteuid(), exec.LookPath, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
	}, "remove", "-y", "nginx")
}

// InstallNginx installs Nginx using the supported system package manager.
// Installation intentionally does not enable or start the Nginx service.
func InstallNginx(ctx context.Context, method string) error {
	return InstallNginxWithOutput(ctx, method, nil)
}

// InstallNginxWithOutput installs Nginx and streams package-manager output as it is produced.
func InstallNginxWithOutput(ctx context.Context, method string, output func(string)) error {
	if method != types.NginxInstallMethodPackageManager {
		return errNginxInstallUnsupported
	}

	values, err := readOSRelease("/etc/os-release")
	if err != nil {
		return fmt.Errorf("read operating system information: %w", err)
	}
	manager, ok := packageManagerForOS(values["ID"], values["ID_LIKE"], exec.LookPath)
	if !ok {
		return errNginxInstallUnsupported
	}

	return runPackageManagerInstall(ctx, manager, os.Geteuid(), exec.LookPath, func(ctx context.Context, name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		pipe, err := cmd.StdoutPipe()
		if err != nil {
			return nil, err
		}
		stderr, err := cmd.StderrPipe()
		if err != nil {
			return nil, err
		}
		if err := cmd.Start(); err != nil {
			return nil, err
		}
		var captured strings.Builder
		copyOutput := func(reader io.Reader) {
			scanner := bufio.NewScanner(reader)
			scanner.Buffer(make([]byte, 4096), 1024*1024)
			for scanner.Scan() {
				line := scanner.Text() + "\n"
				captured.WriteString(line)
				if output != nil {
					output(line)
				}
			}
			if err := scanner.Err(); err != nil {
				captured.WriteString(err.Error())
			}
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); copyOutput(pipe) }()
		go func() { defer wg.Done(); copyOutput(stderr) }()
		err = cmd.Wait()
		wg.Wait()
		return []byte(captured.String()), err
	})
}

func nginxInstallMethods() []string {
	values, err := readOSRelease("/etc/os-release")
	if err != nil {
		return []string{}
	}
	if _, ok := packageManagerForOS(values["ID"], values["ID_LIKE"], exec.LookPath); !ok {
		return []string{}
	}
	return []string{types.NginxInstallMethodPackageManager}
}

// packageManagerForOS 只识别 RedHat 系发行版，并优先使用 dnf，其次 yum。
func packageManagerForOS(id, idLike string, lookPath lookPathFunc) (packageManager, bool) {
	redHatFamily := map[string]bool{
		"almalinux": true,
		"amzn":      true,
		"centos":    true,
		"fedora":    true,
		"ol":        true,
		"oracle":    true,
		"redhat":    true,
		"rhel":      true,
		"rocky":     true,
	}
	family := strings.Fields(strings.ToLower(id + " " + idLike))
	if !hasFamily(family, redHatFamily) {
		return packageManager{}, false
	}

	for _, name := range []string{"dnf", "yum"} {
		path, err := lookPath(name)
		if err == nil {
			return packageManager{name: name, path: path}, true
		}
	}
	return packageManager{}, false
}

func hasFamily(values []string, family map[string]bool) bool {
	for _, value := range values {
		if family[value] {
			return true
		}
	}
	return false
}

// runPackageManagerInstall 在非 root 时使用 sudo -n，避免安装过程因交互式密码提示而挂起。
func runPackageManagerInstall(ctx context.Context, manager packageManager, effectiveUID int, lookPath lookPathFunc, run commandRunner) error {
	return runPackageManagerCommand(ctx, manager, effectiveUID, lookPath, run, "install", "-y", "nginx")
}

// runPackageManagerCommand 在非 root 时使用 sudo -n 执行包管理器命令，失败时附带命令输出。
func runPackageManagerCommand(ctx context.Context, manager packageManager, effectiveUID int, lookPath lookPathFunc, run commandRunner, args ...string) error {
	command := manager.path
	if effectiveUID != 0 {
		sudo, err := lookPath("sudo")
		if err != nil {
			return errors.New("Nginx 包管理器操作需要 root 权限；请以 root 运行服务或配置 sudo -n 权限")
		}
		command = sudo
		args = append([]string{"-n", manager.path}, args...)
	}

	output, err := run(ctx, command, args...)
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message != "" {
			return fmt.Errorf("package manager %s failed: %w: %s", manager.name, err, message)
		}
		return fmt.Errorf("package manager %s failed: %w", manager.name, err)
	}
	return nil
}

func readOSRelease(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		value = strings.TrimSpace(value)
		if unquoted, err := strconv.Unquote(value); err == nil {
			value = unquoted
		} else {
			value = strings.Trim(value, "'\"")
		}
		values[key] = value
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return values, nil
}
