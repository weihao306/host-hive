//go:build linux

package host

import (
	"bufio"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"host-hive/internal/platform/osrelease"
	"host-hive/internal/system/acme"
	"host-hive/internal/system/nginx"
	"host-hive/pkg/types"
)

type Node = types.Node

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
	cpuModel, cpuMHz, err := readCPUInfo()
	if err != nil {
		return Node{}, fmt.Errorf("get cpu info: %w", err)
	}
	cpuTicksTotal, cpuTicksIdle, err := readCPUTicks()
	if err != nil {
		return Node{}, fmt.Errorf("get cpu ticks: %w", err)
	}

	return Node{
		ID:             types.LocalNodeID,
		Name:           hostname,
		Hostname:       hostname,
		IP:             primaryIPv4(),
		ConnectionType: types.NodeConnectionLocal,
		Status:         types.NodeStatusOnline,
		OS:             osName,
		Arch:           runtime.GOARCH,
		Capabilities:   []string{"metrics", types.AgentCapabilityFirewall, types.AgentCapabilityFirewallState, types.AgentCapabilityFirewallView, types.AgentCapabilityFirewallStateFresh},
		Nginx:          nginx.Detect(),
		Acme:           acme.AcmeManager{}.DetectAcme(),
		Metrics: types.Metrics{
			CPUCount:      runtime.NumCPU(),
			CPUModel:      cpuModel,
			CPUMHz:        cpuMHz,
			LoadAverage:   loadAverage,
			UptimeSeconds: uptime,
			MemoryTotal:   memory.total,
			MemoryUsed:    memory.used,
			DiskTotal:     disk.total,
			DiskUsed:      disk.used,
			CPUTicksTotal: cpuTicksTotal,
			CPUTicksIdle:  cpuTicksIdle,
		},
	}, nil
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

// readCPUInfo 返回处理器型号与主频（MHz）。型号取自 /proc/cpuinfo 首个
// 处理器的 model name；主频按优先级解析：cpufreq 的 base_frequency、型号
// 字符串中的标称频率（Intel 的 “@ 3.00GHz”）、cpufreq 的 cpuinfo_max_freq、
// /proc/cpuinfo 中所有核心里最大的 cpu MHz。字段缺失的平台返回空字符串或 0，
// 不视为采集失败；无法读取 /proc/cpuinfo 时返回错误。
func readCPUInfo() (string, float64, error) {
	data, err := os.ReadFile("/proc/cpuinfo")
	if err != nil {
		return "", 0, err
	}
	model, maxCurrentMHz := parseCPUInfo(data)
	mhz := firstPositiveFloat(
		readSysfsMHz("base_frequency"),
		parseModelMHz(model),
		readSysfsMHz("cpuinfo_max_freq"),
		maxCurrentMHz,
	)
	return model, mhz, nil
}

// parseCPUInfo 从 /proc/cpuinfo 内容中提取首个 model name 字段值和所有
// 核心中最大的 cpu MHz。
func parseCPUInfo(data []byte) (model string, maxMHz float64) {
	for _, line := range strings.Split(string(data), "\n") {
		key, value, found := strings.Cut(line, ":")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		switch key {
		case "model name":
			if model == "" {
				model = value
			}
		case "cpu MHz":
			if current, parseErr := strconv.ParseFloat(value, 64); parseErr == nil && current > maxMHz {
				maxMHz = current
			}
		}
	}
	return model, maxMHz
}

// cpuModelMHzPattern 匹配 Intel 型号字符串中的标称主频，如 “@ 3.00GHz”。
var cpuModelMHzPattern = regexp.MustCompile(`(?i)@\s*([0-9]+(?:\.[0-9]+)?)\s*ghz`)

// parseModelMHz 解析型号字符串中的标称主频（MHz），没有频率信息时返回 0。
func parseModelMHz(model string) float64 {
	match := cpuModelMHzPattern.FindStringSubmatch(model)
	if match == nil {
		return 0
	}
	mhz, err := strconv.ParseFloat(match[1], 64)
	if err != nil || mhz <= 0 {
		return 0
	}
	return mhz * 1000
}

// readSysfsMHz 读取 cpufreq 指定频率文件（单位 kHz，各核心一致，读取 cpu0）
// 并换算为 MHz；文件缺失或无法解析时返回 0。
func readSysfsMHz(name string) float64 {
	data, err := os.ReadFile(filepath.Join("/sys/devices/system/cpu/cpu0/cpufreq", name))
	if err != nil {
		return 0
	}
	khz, err := strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	if err != nil || khz <= 0 {
		return 0
	}
	return khz / 1000
}

func firstPositiveFloat(values ...float64) float64 {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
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

// readCPUTicks 返回累计 CPU tick 计数与 idle+wait 部分（单位百毫秒），供
// 两次采样差分计算 CPU 使用率。无法读取 /proc/stat 时汇总行格式无效时
// 返回错误，与其他采集的 fail-fast 一致；非 Linux 平台时节点上报提供字段或 0。
func readCPUTicks() (uint64, uint64, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return 0, 0, err
	}
	total, idle, ok := parseCPUTicks(string(data))
	if !ok {
		return 0, 0, errors.New("/proc/stat has no valid cpu aggregate line")
	}
	return total, idle, nil
}

// parseCPUTicks 计算 user 到 steal 的总计与 idle + iowait；guest 时间已包含
// 在 user/nice 中，不能重复计数。irq 和 softirq 是忙碌时间。
func parseCPUTicks(content string) (uint64, uint64, bool) {
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 || fields[0] != "cpu" {
			continue
		}
		var total, idle uint64
		for i := 1; i < len(fields); i++ {
			value, err := strconv.ParseUint(fields[i], 10, 64)
			if err != nil {
				return 0, 0, false
			}
			if i <= 8 {
				total += value
			}
			if i == 4 || i == 5 {
				idle += value
			}
		}
		return total, idle, true
	}
	return 0, 0, false
}

func readOSName() string {
	values, err := osrelease.Read("/etc/os-release")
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
