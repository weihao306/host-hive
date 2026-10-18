//go:build linux

package system

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"host-hive/pkg/types"
)

type packageManager struct {
	name string
	path string
}

type lookPathFunc func(string) (string, error)
type commandRunner func(context.Context, string, ...string) ([]byte, error)

var errNginxInstallUnsupported = errors.New("Nginx package installation is not supported on this system")

// InstallNginx installs Nginx using the supported system package manager.
// Installation intentionally does not enable or start the Nginx service.
func InstallNginx(ctx context.Context, method string) error {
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
		return exec.CommandContext(ctx, name, args...).CombinedOutput()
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
