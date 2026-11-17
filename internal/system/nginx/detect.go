//go:build linux

package nginx

import (
	"os/exec"
	"regexp"

	"host-hive/pkg/types"
)

var nginxVersionPattern = regexp.MustCompile(`nginx version: nginx/([^\s]+)`)

func Detect() types.Nginx {
	result := types.Nginx{InstallMethods: nginxInstallMethods()}
	path, err := exec.LookPath("nginx")
	if err != nil {
		return result
	}

	result.Installed = true
	result.Running = nginxServiceActive()
	result.Enabled = nginxServiceEnabled()
	// -V 输出构建参数，可同时解析版本号和访问日志目录。
	output, err := exec.Command(path, "-V").CombinedOutput()
	if err == nil {
		if match := nginxVersionPattern.FindStringSubmatch(string(output)); len(match) == 2 {
			result.Version = match[1]
		}
		result.LogDir = LogDir(string(output))
	}
	return result
}

func nginxServiceActive() bool {
	return exec.Command("systemctl", "is-active", "--quiet", "nginx").Run() == nil
}

func nginxServiceEnabled() bool {
	return exec.Command("systemctl", "is-enabled", "--quiet", "nginx").Run() == nil
}
