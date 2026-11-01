//go:build linux

package system

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"host-hive/pkg/types"
)

type Node = types.Node

var nginxVersionPattern = regexp.MustCompile(`nginx version: nginx/([^\s]+)`)

// LocalNode 只读取运行控制中心的主机信息。
// 当前实现面向 Linux：内存信息从 /proc 读取，磁盘信息通过 Statfs 获取。
// 采集失败时返回错误，不静默提供不完整的指标。
func LocalNode() (Node, error) {
	hostname, err := os.Hostname()
	if err != nil {
		return Node{}, fmt.Errorf("get hostname: %w", err)
	}

	osName := readOSName()
	disk, err := diskUsage("/")
	if err != nil {
		return Node{}, fmt.Errorf("get disk usage: %w", err)
	}
	memory, err := memoryUsage()
	if err != nil {
		return Node{}, fmt.Errorf("get memory usage: %w", err)
	}
	loadAverage, err := readLoadAverage()
	if err != nil {
		return Node{}, fmt.Errorf("get load average: %w", err)
	}
	uptime, err := readUptime()
	if err != nil {
		return Node{}, fmt.Errorf("get uptime: %w", err)
	}
	cpuModel, err := readCPUModel()
	if err != nil {
		return Node{}, fmt.Errorf("get cpu model: %w", err)
	}

	return Node{
		ID:             "local",
		Name:           hostname,
		Hostname:       hostname,
		IP:             primaryIPv4(),
		ConnectionType: "local",
		Status:         "online",
		OS:             osName,
		Arch:           runtime.GOARCH,
		Capabilities:   []string{"metrics"},
		Nginx:          detectNginx(),
		Metrics: types.Metrics{
			CPUCount:      runtime.NumCPU(),
			CPUModel:      cpuModel,
			LoadAverage:   loadAverage,
			UptimeSeconds: uptime,
			MemoryTotal:   memory.total,
			MemoryUsed:    memory.used,
			DiskTotal:     disk.total,
			DiskUsed:      disk.used,
		},
	}, nil
}

func detectNginx() types.Nginx {
	result := types.Nginx{InstallMethods: nginxInstallMethods()}
	path, err := exec.LookPath("nginx")
	if err != nil {
		return result
	}

	result.Installed = true
	result.Running = nginxServiceActive()
	result.Enabled = nginxServiceEnabled()
	output, err := exec.Command(path, "-v").CombinedOutput()
	if err == nil {
		if match := nginxVersionPattern.FindStringSubmatch(string(output)); len(match) == 2 {
			result.Version = match[1]
		}
	}
	return result
}

func nginxServiceActive() bool {
	return exec.Command("systemctl", "is-active", "--quiet", "nginx").Run() == nil
}

func nginxServiceEnabled() bool {
	return exec.Command("systemctl", "is-enabled", "--quiet", "nginx").Run() == nil
}

// primaryIPv4 返回主机首个处于启用状态、非回环网卡上的全局 IPv4 地址，
// 用于在节点列表中标识主机。未找到时返回空字符串，不影响其他指标的采集。
func primaryIPv4() string {
	interfaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip != nil && ip.IsGlobalUnicast() && !ip.IsLinkLocalUnicast() {
				return ip.String()
			}
		}
	}
	return ""
}

func readLoadAverage() ([]float64, error) {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 {
		return nil, errors.New("/proc/loadavg contains fewer than three values")
	}
	loads := make([]float64, 3)
	for i := range loads {
		loads[i], err = strconv.ParseFloat(fields[i], 64)
		if err != nil || loads[i] < 0 {
			return nil, fmt.Errorf("invalid load average %q", fields[i])
		}
	}
	return loads, nil
}

// readCPUModel 返回 /proc/cpuinfo 中首个处理器的 model name 字段。
// 部分平台（如多数 ARM 系统）不提供该字段，此时返回空字符串，不视为采集失败。
func readCPUModel() (string, error) {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "", err
	}
	return parseCPUModel(data), nil
}

// parseCPUModel 从 /proc/cpuinfo 内容中提取第一个 model name 字段值。
func parseCPUModel(data []byte) string {
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		if strings.TrimSpace(key) == "model name" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func readUptime() (uint64, error) {
	data, err := os.ReadFile("/proc/uptime")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(data))
	if len(fields) == 0 {
		return 0, errors.New("/proc/uptime is empty")
	}
	seconds, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || seconds < 0 {
		return 0, fmt.Errorf("invalid uptime %q", fields[0])
	}
	return uint64(seconds), nil
}

func readOSName() string {
	values, err := readOSRelease("/etc/os-release")
	if err != nil {
		return runtime.GOOS
	}
	if name := values["PRETTY_NAME"]; name != "" {
		return name
	}
	return runtime.GOOS
}

// memoryInfo 保存以字节为单位的内存数据，仅作为解析 Linux /proc/meminfo 的内部结构。
type memoryInfo struct{ total, used uint64 }

// memoryUsage 使用 MemAvailable 估算当前可供应用使用的内存；该值包含可回收的缓存和缓冲区。
func memoryUsage() (memoryInfo, error) {
	file, err := os.Open("/proc/meminfo")
	if err != nil {
		return memoryInfo{}, err
	}
	defer file.Close()
	values := map[string]uint64{}
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 {
			value, parseErr := strconv.ParseUint(fields[1], 10, 64)
			if parseErr == nil {
				values[strings.TrimSuffix(fields[0], ":")] = value * 1024
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return memoryInfo{}, err
	}
	total := values["MemTotal"]
	available := values["MemAvailable"]
	if total == 0 {
		return memoryInfo{}, errors.New("MemTotal is unavailable")
	}
	return memoryInfo{total: total, used: total - min(total, available)}, nil
}

type diskInfo struct{ total, used uint64 }

// diskUsage 返回 path 所在文件系统的总容量和已用容量，单位为字节。
// Bavail 不包含普通用户无权使用的磁盘块。
func diskUsage(path string) (diskInfo, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return diskInfo{}, err
	}
	total := stat.Blocks * uint64(stat.Bsize)
	free := stat.Bavail * uint64(stat.Bsize)
	return diskInfo{total: total, used: total - min(total, free)}, nil
}

// min 避免数据源报告的可用容量大于总容量时，无符号减法发生下溢。
func min(a, b uint64) uint64 {
	if a < b {
		return a
	}
	return b
}
