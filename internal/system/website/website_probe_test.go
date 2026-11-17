//go:build linux

package website

import (
	"context"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"host-hive/pkg/types"
)

// startTestListener 返回一个接受连接的 TCP 监听器，测试结束自动关闭。
func startTestListener(t *testing.T) *net.TCPListener {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	return listener.(*net.TCPListener)
}

func TestProbeWebsiteTCPReachableAndRefused(t *testing.T) {
	listener := startTestListener(t)
	report := ProbeWebsite(t.Context(), types.Website{ID: "site_a", TargetType: types.WebsiteTargetURL,
		Target: "http://" + listener.Addr().String()})
	if report.ID != "site_a" || report.Status != types.WebsiteReachOK || report.Error != "" {
		t.Fatalf("reachable report = %#v", report)
	}

	refused := ProbeWebsite(t.Context(), types.Website{ID: "site_b", TargetType: types.WebsiteTargetURL,
		Target: "http://127.0.0.1:1"})
	if refused.Status != types.WebsiteReachUnreachable || refused.Error == "" {
		t.Fatalf("refused report = %#v", refused)
	}
}

// TestWebsiteProbeAddress 校验代理目标到拨号地址的转换：未写端口时按 scheme 使用 80/443。
func TestWebsiteProbeAddress(t *testing.T) {
	cases := []struct {
		name        string
		website     types.Website
		network     string
		address     string
		expectError bool
	}{
		{name: "http default port", website: types.Website{TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1"}, network: "tcp", address: "127.0.0.1:80"},
		{name: "https default port", website: types.Website{TargetType: types.WebsiteTargetURL, Target: "https://internal-api"}, network: "tcp", address: "internal-api:443"},
		{name: "explicit port", website: types.Website{TargetType: types.WebsiteTargetURL, Target: "http://10.0.0.5:3000/path"}, network: "tcp", address: "10.0.0.5:3000"},
		{name: "ipv6 host", website: types.Website{TargetType: types.WebsiteTargetURL, Target: "http://[::1]:8080"}, network: "tcp", address: "[::1]:8080"},
		{name: "unix socket", website: types.Website{TargetType: types.WebsiteTargetUNIX, Target: "/run/app.sock"}, network: "unix", address: "/run/app.sock"},
		{name: "empty unix path", website: types.Website{TargetType: types.WebsiteTargetUNIX, Target: "  "}, expectError: true},
		{name: "invalid url", website: types.Website{TargetType: types.WebsiteTargetURL, Target: "://bad"}, expectError: true},
		{name: "relative url", website: types.Website{TargetType: types.WebsiteTargetURL, Target: "127.0.0.1:3000"}, expectError: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			network, address, err := websiteProbeAddress(testCase.website)
			if testCase.expectError {
				if err == nil {
					t.Fatalf("address = %s %s, want error", network, address)
				}
				return
			}
			if err != nil {
				t.Fatalf("websiteProbeAddress: %v", err)
			}
			if network != testCase.network || address != testCase.address {
				t.Fatalf("address = %s %s, want %s %s", network, address, testCase.network, testCase.address)
			}
		})
	}
}

// TestProbeWebsiteInvalidTarget 确认无法解析的代理目标直接判定为不可用，不发起连接。
func TestProbeWebsiteInvalidTarget(t *testing.T) {
	report := ProbeWebsite(t.Context(), types.Website{ID: "site_d", TargetType: types.WebsiteTargetURL, Target: "://bad"})
	if report.Status != types.WebsiteReachUnreachable || report.Error == "" {
		t.Fatalf("invalid target report = %#v", report)
	}
}

func TestProbeWebsiteUnixSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	report := ProbeWebsite(t.Context(), types.Website{ID: "site_e", TargetType: types.WebsiteTargetUNIX, Target: path})
	if report.Status != types.WebsiteReachOK || report.Error != "" {
		t.Fatalf("unix report = %#v", report)
	}

	missing := ProbeWebsite(t.Context(), types.Website{ID: "site_f", TargetType: types.WebsiteTargetUNIX,
		Target: filepath.Join(t.TempDir(), "missing.sock")})
	if missing.Status != types.WebsiteReachUnreachable || missing.Error == "" {
		t.Fatalf("missing socket report = %#v", missing)
	}
}

func TestProbeWebsitesConcurrentAndOrderPreserved(t *testing.T) {
	listener := startTestListener(t)
	websites := make([]types.Website, 0, 12)
	for index := 0; index < 10; index++ {
		websites = append(websites, types.Website{ID: "up_" + strconv.Itoa(index), TargetType: types.WebsiteTargetURL,
			Target: "http://" + listener.Addr().String()})
	}
	websites = append(websites, types.Website{ID: "down_a", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:1"})
	websites = append(websites, types.Website{ID: "down_b", TargetType: types.WebsiteTargetURL, Target: "http://127.0.0.1:2"})

	start := time.Now()
	reports := ProbeWebsites(context.Background(), websites)
	if elapsed := time.Since(start); elapsed > WebsiteProbeTimeout {
		t.Fatalf("probe took %v, want concurrent execution", elapsed)
	}
	if len(reports) != len(websites) {
		t.Fatalf("reports = %d, want %d", len(reports), len(websites))
	}
	for index, website := range websites {
		if reports[index].ID != website.ID {
			t.Fatalf("report order broken at %d: %#v", index, reports[index])
		}
	}
	if reports[10].Status != types.WebsiteReachUnreachable || reports[11].Status != types.WebsiteReachUnreachable {
		t.Fatalf("down reports = %#v %#v", reports[10], reports[11])
	}
}

func TestProbeWebsiteContextDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report := ProbeWebsite(ctx, types.Website{ID: "site_g", TargetType: types.WebsiteTargetURL,
		Target: "http://127.0.0.1:1"})
	if report.Status != types.WebsiteReachUnreachable || report.Error == "" {
		t.Fatalf("cancelled report = %#v", report)
	}
}

// TestProbeWebsiteUsesCustomConfigTarget 确认使用自定义配置的站点探测配置中的 proxy_pass，
// 而不是网站记录里已经不再写入 Nginx 的旧地址；地址含 nginx 变量时记为未检测。
func TestProbeWebsiteUsesCustomConfigTarget(t *testing.T) {
	listener := startTestListener(t)
	report := ProbeWebsite(t.Context(), types.Website{ID: "site_h", TargetType: types.WebsiteTargetURL,
		Target: "http://127.0.0.1:1", CustomConfig: "proxy_pass http://" + listener.Addr().String() + ";\n"})
	if report.Status != types.WebsiteReachOK || report.Error != "" {
		t.Fatalf("custom config report = %#v", report)
	}

	dynamic := ProbeWebsite(t.Context(), types.Website{ID: "site_i", TargetType: types.WebsiteTargetURL,
		Target: "http://127.0.0.1:1", CustomConfig: "proxy_pass http://$backend;\n"})
	if dynamic.Status != types.WebsiteReachUnknown || !strings.Contains(dynamic.Error, "nginx 变量") {
		t.Fatalf("dynamic target report = %#v", dynamic)
	}

	// 自定义配置中没有 proxy_pass 时仍按网站记录的目标探测。
	fallback := ProbeWebsite(t.Context(), types.Website{ID: "site_j", TargetType: types.WebsiteTargetURL,
		Target: "http://" + listener.Addr().String(), CustomConfig: "server {\n    return 404;\n}\n"})
	if fallback.Status != types.WebsiteReachOK {
		t.Fatalf("fallback report = %#v", fallback)
	}
}
