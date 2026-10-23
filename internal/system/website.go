//go:build linux

package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"host-hive/pkg/types"
)

var websiteDomainPattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)
var websitePathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`)

// websiteTemplate 为每个启用站点生成一个 server 块；Apply 在渲染前统一校验字段。
var websiteTemplate = template.Must(template.New("website").Parse(`server {
    listen 80;
    server_name {{.Domain}};

    location / {
        proxy_set_header Host {{.ProxyHost}};
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        {{- range .Rewrites}}
        rewrite {{.From}} {{.To}} last;
        {{- end}}
        proxy_pass {{.ProxyPass}};
    }
}
`))

type WebsiteManager struct {
	ConfigDir string
	NginxPath string
	Runner    func(context.Context, string, ...string) ([]byte, error)
}

// Apply 以原子替换方式更新配置文件：先写临时文件，nginx -t 通过后 reload；
// 校验或重载失败时恢复旧配置，避免留下无法加载的配置。
func (m WebsiteManager) Apply(ctx context.Context, websites []types.Website) error {
	if strings.TrimSpace(m.ConfigDir) == "" {
		return errors.New("nginx config directory is empty")
	}
	if err := os.MkdirAll(m.ConfigDir, 0o750); err != nil {
		return fmt.Errorf("create nginx config directory: %w", err)
	}
	for _, website := range websites {
		if err := ValidateWebsite(website); err != nil {
			return err
		}
	}
	content, err := RenderWebsites(websites)
	if err != nil {
		return err
	}
	path := filepath.Join(m.ConfigDir, "host-hive-websites.conf")
	oldContent, oldErr := os.ReadFile(path)
	hadOldConfig := oldErr == nil
	if oldErr != nil && !errors.Is(oldErr, os.ErrNotExist) {
		return fmt.Errorf("read existing nginx config: %w", oldErr)
	}
	temporary, err := os.CreateTemp(m.ConfigDir, ".host-hive-websites-*.conf")
	if err != nil {
		return fmt.Errorf("create temporary nginx config: %w", err)
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return fmt.Errorf("write nginx config: %w", err)
	}
	if err := temporary.Chmod(0o640); err != nil {
		temporary.Close()
		return fmt.Errorf("set nginx config permissions: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close nginx config: %w", err)
	}
	if err := os.Rename(temporaryName, path); err != nil {
		return fmt.Errorf("activate nginx config: %w", err)
	}
	restore := func() {
		if hadOldConfig {
			_ = os.WriteFile(path, oldContent, 0o640)
		} else {
			_ = os.Remove(path)
		}
	}
	if _, err := m.run(ctx, "-t"); err != nil {
		restore()
		return fmt.Errorf("nginx -t failed: %w", err)
	}
	if _, err := m.run(ctx, "-s", "reload"); err != nil {
		restore()
		return fmt.Errorf("nginx reload failed: %w", err)
	}
	return nil
}

func (m WebsiteManager) run(ctx context.Context, args ...string) ([]byte, error) {
	if m.Runner != nil {
		return m.Runner(ctx, m.NginxPath, args...)
	}
	path := m.NginxPath
	if path == "" {
		path = "nginx"
	}
	return exec.CommandContext(ctx, path, args...).CombinedOutput()
}

// ValidateWebsite 同时承担 Nginx 配置注入防护：拒绝换行和分号，并限制 URL/Rewrite 字符集。
func ValidateWebsite(website types.Website) error {
	if !websiteDomainPattern.MatchString(strings.TrimSpace(website.Domain)) || strings.Contains(website.Domain, "..") {
		return errors.New("域名格式无效")
	}
	if website.TargetType != types.WebsiteTargetURL && website.TargetType != types.WebsiteTargetUNIX {
		return errors.New("目标类型不受支持")
	}
	if website.TargetType == types.WebsiteTargetURL {
		u, err := url.ParseRequestURI(website.Target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("URL 目标地址无效")
		}
	} else if !strings.HasPrefix(website.Target, "/") || strings.ContainsAny(website.Target, "\r\n;") {
		return errors.New("UNIX Socket 路径无效")
	}
	if website.ProxyHost == "" || strings.ContainsAny(website.ProxyHost, "\r\n;{}") {
		return errors.New("发送主机无效")
	}
	for _, rewrite := range website.Rewrites {
		if !websitePathPattern.MatchString(rewrite.From) || !websitePathPattern.MatchString(rewrite.To) {
			return errors.New("URL Rewrite 路径无效")
		}
	}
	return nil
}

// RenderWebsites 只渲染启用的站点；UNIX Socket 目标会转换为 http://unix:... 形式。
func RenderWebsites(websites []types.Website) ([]byte, error) {
	var output bytes.Buffer
	for _, website := range websites {
		if !website.Enabled {
			continue
		}
		proxyPass := website.Target
		if website.TargetType == types.WebsiteTargetUNIX {
			proxyPass = "http://unix:" + website.Target + ":"
		}
		data := struct {
			Domain    string
			ProxyHost string
			ProxyPass string
			Rewrites  []types.WebsiteRewrite
		}{website.Domain, website.ProxyHost, proxyPass, website.Rewrites}
		if err := websiteTemplate.Execute(&output, data); err != nil {
			return nil, fmt.Errorf("render nginx config: %w", err)
		}
	}
	return output.Bytes(), nil
}

func IsValidProxyHost(host string) bool {
	return host != "" && net.ParseIP(host) == nil
}
