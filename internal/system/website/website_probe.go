//go:build linux

package website

import (
	"context"
	"errors"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"host-hive/pkg/types"
)

const (
	// WebsiteProbeTimeout 是单个代理目标建立传输层连接的超时时间。
	WebsiteProbeTimeout = 3 * time.Second
	// websiteProbeConcurrency 限制并发探测数量，避免网站较多时同时打开大量连接。
	websiteProbeConcurrency = 8
	// websiteProbeErrorLimit 限制探测错误信息长度，避免数据库与响应携带过长的底层错误。
	websiteProbeErrorLimit = 200
)

// ProbeWebsites 并发探测每个网站的代理目标，返回与输入顺序一致的探测结果。
// 单个目标失败不影响其他目标；结果只关心 ip:port（或 UNIX Socket）是否可连接。
func ProbeWebsites(ctx context.Context, websites []types.Website) []types.WebsiteReachabilityReport {
	reports := make([]types.WebsiteReachabilityReport, len(websites))
	semaphore := make(chan struct{}, websiteProbeConcurrency)
	var group sync.WaitGroup
	for index, website := range websites {
		group.Add(1)
		go func(index int, website types.Website) {
			defer group.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			reports[index] = ProbeWebsite(ctx, website)
		}(index, website)
	}
	group.Wait()
	return reports
}

// ProbeWebsite 探测单个网站的代理目标：URL 目标按 host:port 建立 TCP 连接
// （未写端口时按 scheme 使用 80/443），UNIX Socket 目标连接套接字文件。
// 只建立并立即关闭连接，不发送任何应用层请求，因此不关心具体服务。
func ProbeWebsite(ctx context.Context, website types.Website) types.WebsiteReachabilityReport {
	report := types.WebsiteReachabilityReport{ID: website.ID}
	// 使用自定义配置的站点按配置中实际生效的 proxy_pass 探测，避免探测已经不再使用的旧地址。
	website.TargetType, website.Target = EffectiveWebsiteTarget(website)
	if strings.Contains(website.Target, "$") {
		// 地址含 nginx 变量时无法确定实际目标，记为未检测而不是不可用。
		report.Status, report.Error = types.WebsiteReachUnknown, "代理目标包含 nginx 变量，无法探测"
		return report
	}
	network, address, err := websiteProbeAddress(website)
	if err != nil {
		report.Status, report.Error = types.WebsiteReachUnreachable, err.Error()
		return report
	}
	probeCtx, cancel := context.WithTimeout(ctx, WebsiteProbeTimeout)
	defer cancel()
	start := time.Now()
	conn, dialErr := (&net.Dialer{}).DialContext(probeCtx, network, address)
	elapsed := time.Since(start)
	if dialErr != nil {
		// 无权限访问 UNIX Socket 时无法判断上游是否可连接，返回 unknown 而不是不可用。
		if errors.Is(dialErr, os.ErrPermission) {
			report.Status, report.Error = types.WebsiteReachUnknown, truncateProbeError(dialErr.Error())
			return report
		}
		report.Status, report.Error = types.WebsiteReachUnreachable, truncateProbeError(dialErr.Error())
		return report
	}
	_ = conn.Close()
	report.Status, report.LatencyMS = types.WebsiteReachOK, elapsed.Milliseconds()
	return report
}

// websiteProbeAddress 把代理目标转换为可拨号的网络与地址。
func websiteProbeAddress(website types.Website) (network, address string, err error) {
	if website.TargetType == types.WebsiteTargetUNIX {
		path := strings.TrimSpace(website.Target)
		if path == "" {
			return "", "", errors.New("UNIX Socket 路径为空")
		}
		return "unix", path, nil
	}
	u, parseErr := url.ParseRequestURI(strings.TrimSpace(website.Target))
	if parseErr != nil || u.Host == "" {
		return "", "", errors.New("代理目标地址无效")
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return "tcp", net.JoinHostPort(u.Hostname(), port), nil
}

func truncateProbeError(message string) string {
	if len(message) > websiteProbeErrorLimit {
		return message[:websiteProbeErrorLimit]
	}
	return message
}
