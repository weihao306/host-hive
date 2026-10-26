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
	if _, err := exec.LookPath("systemctl"); err != nil {
		return errors.New("systemd systemctl is not available")
	}
	args := []string{"enable", "--now", "nginx"}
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
		return fmt.Errorf("start and enable Nginx: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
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
	command := manager.path
	args := []string{"install", "-y", "nginx"}
	if effectiveUID != 0 {
		sudo, err := lookPath("sudo")
		if err != nil {
			return errors.New("Nginx 安装需要 root 权限；请以 root 运行服务或配置 sudo -n 权限")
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
