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

// 每个网站一个配置文件，文件名由网站域名派生并带 host-hive- 前缀，
// 这样 Apply 能识别并清理不再需要的站点文件，同时不会误动目录里其他配置。
// legacyWebsiteConfig 是早期版本所有网站共用的配置文件，应用时会被移除。
const (
	websiteConfigPrefix = "host-hive-"
	legacyWebsiteConfig = "host-hive-websites.conf"
)

// WebsiteConfigName 返回网站对应的配置文件名；域名中不适合文件名的字符替换为 _。
func WebsiteConfigName(domain string) string {
	var name strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(domain)) {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_':
			name.WriteRune(r)
		default:
			name.WriteByte('_')
		}
	}
	if name.Len() == 0 {
		name.WriteString("site")
	}
	return websiteConfigPrefix + name.String() + ".conf"
}

// Apply 以原子替换方式更新每个网站的配置文件：先写临时文件，nginx -t 通过后 reload；
// 校验或重载失败时恢复原有文件集合，避免留下无法加载的配置。
// 不在期望列表中的 host-hive-*.conf（停用或已删除的网站）会被移除。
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
	desired := map[string][]byte{}
	for _, website := range websites {
		if !website.Enabled {
			continue
		}
		content, err := RenderWebsite(website)
		if err != nil {
			return err
		}
		desired[WebsiteConfigName(website.Domain)] = content
	}
	// 快照当前由 Host Hive 管理的文件，失败时整体恢复。
	snapshot, err := m.snapshotManaged()
	if err != nil {
		return err
	}
	if err := m.writeManaged(desired); err != nil {
		return err
	}
	rollback := func() {
		_ = m.restoreManaged(snapshot)
	}
	if _, err := m.run(ctx, "-t"); err != nil {
		rollback()
		return fmt.Errorf("nginx -t failed: %w", err)
	}
	if _, err := m.run(ctx, "-s", "reload"); err != nil {
		rollback()
		return fmt.Errorf("nginx reload failed: %w", err)
	}
	return nil
}

// snapshotManaged 读取配置目录中全部 host-hive-*.conf 及历史共用配置的内容。
func (m WebsiteManager) snapshotManaged() (map[string][]byte, error) {
	entries, err := os.ReadDir(m.ConfigDir)
	if err != nil {
		return nil, fmt.Errorf("read nginx config directory: %w", err)
	}
	snapshot := map[string][]byte{}
	for _, entry := range entries {
		if entry.IsDir() || !managedWebsiteConfig(entry.Name()) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(m.ConfigDir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read existing nginx config: %w", err)
		}
		snapshot[entry.Name()] = content
	}
	return snapshot, nil
}

func managedWebsiteConfig(name string) bool {
	return strings.HasPrefix(name, websiteConfigPrefix) && strings.HasSuffix(name, ".conf") || name == legacyWebsiteConfig
}

// writeManaged 写入内容有变化的站点文件，并移除不再需要的托管文件。
func (m WebsiteManager) writeManaged(desired map[string][]byte) error {
	entries, err := os.ReadDir(m.ConfigDir)
	if err != nil {
		return fmt.Errorf("read nginx config directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !managedWebsiteConfig(name) {
			continue
		}
		if content, ok := desired[name]; ok {
			if existing, readErr := os.ReadFile(filepath.Join(m.ConfigDir, name)); readErr == nil && string(existing) == string(content) {
				delete(desired, name)
			}
			continue
		}
		if err := os.Remove(filepath.Join(m.ConfigDir, name)); err != nil {
			return fmt.Errorf("remove stale nginx config %s: %w", name, err)
		}
	}
	for name, content := range desired {
		if err := m.writeConfig(name, content); err != nil {
			return err
		}
	}
	return nil
}

func (m WebsiteManager) writeConfig(name string, content []byte) error {
	temporary, err := os.CreateTemp(m.ConfigDir, ".host-hive-site-*.conf")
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
	if err := os.Rename(temporaryName, filepath.Join(m.ConfigDir, name)); err != nil {
		return fmt.Errorf("activate nginx config: %w", err)
	}
	return nil
}

// restoreManaged 把配置目录恢复到快照状态：删除快照之外的托管文件，重写快照内容。
func (m WebsiteManager) restoreManaged(snapshot map[string][]byte) error {
	entries, err := os.ReadDir(m.ConfigDir)
	if err != nil {
		return fmt.Errorf("read nginx config directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !managedWebsiteConfig(name) {
			continue
		}
		if _, ok := snapshot[name]; !ok {
			_ = os.Remove(filepath.Join(m.ConfigDir, name))
		}
	}
	for name, content := range snapshot {
		if err := m.writeConfig(name, content); err != nil {
			return err
		}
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

// RenderWebsite 渲染单个站点的 server 块；UNIX Socket 目标会转换为 http://unix:... 形式。
func RenderWebsite(website types.Website) ([]byte, error) {
	var output bytes.Buffer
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
	return output.Bytes(), nil
}

func IsValidProxyHost(host string) bool {
	return host != "" && net.ParseIP(host) == nil
}
