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
	"sort"
	"strings"
	"text/template"

	"host-hive/pkg/types"
)

var websiteDomainPattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)
var websitePathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`)
var websiteLogPathPattern = regexp.MustCompile(`^/([A-Za-z0-9._+@:-]+/?)+$`)

// websiteTemplate 为每个启用站点生成一个 server 块；Apply 在渲染前统一校验字段。
var websiteTemplate = template.Must(template.New("website").Parse(`server {
    listen 80;
    server_name {{.Domain}};
    {{- if .AccessLog}}
    access_log {{.AccessLog}};
    {{- end}}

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
	dir, err := m.websiteConfigDir(ctx)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create nginx config directory: %w", err)
	}
	for _, website := range websites {
		if err := ValidateWebsite(website); err != nil {
			return err
		}
	}
	// 启用记录日志但未指定路径的站点使用默认位置：nginx -V 解析出的日志目录 + 域名.log。
	logDir := ""
	for _, website := range websites {
		if website.Enabled && website.LogEnabled && strings.TrimSpace(website.LogPath) == "" {
			logDir, err = m.WebsiteLogDir(ctx)
			if err != nil {
				return err
			}
			break
		}
	}
	desired := map[string][]byte{}
	logDirs := map[string]bool{}
	for _, website := range websites {
		if !website.Enabled {
			continue
		}
		if website.LogEnabled && strings.TrimSpace(website.LogPath) == "" {
			website.LogPath = filepath.Join(logDir, website.Domain+".log")
		}
		if website.LogEnabled && website.LogPath != "" {
			logDirs[filepath.Dir(website.LogPath)] = true
		}
		content, err := RenderWebsite(website)
		if err != nil {
			return err
		}
		desired[WebsiteConfigName(website.Domain)] = content
	}
	// 日志目录不存在时 nginx -t 打不开日志文件会失败，先确保目录存在。
	for logDir := range logDirs {
		if err := os.MkdirAll(logDir, 0o750); err != nil {
			return fmt.Errorf("create log directory: %w", err)
		}
	}
	// 快照当前由 Host Hive 管理的文件，失败时整体恢复。
	snapshot, err := m.snapshotManaged(dir)
	if err != nil {
		return err
	}
	if err := m.writeManaged(dir, desired); err != nil {
		return err
	}
	rollback := func() {
		_ = m.restoreManaged(dir, snapshot)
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

var (
	nginxConfPathPattern = regexp.MustCompile(`--conf-path=(\S+)`)
	nginxPrefixPattern   = regexp.MustCompile(`--prefix=(\S+)`)
)

// websiteConfigDir 返回网站配置目录：显式设置时直接使用（视为管理员确认的有效目录），
// 否则解析 nginx -V 与主配置的 include 指令自动检测，并确认目录确实被 Nginx 加载。
func (m WebsiteManager) websiteConfigDir(ctx context.Context) (string, error) {
	if strings.TrimSpace(m.ConfigDir) != "" {
		return m.ConfigDir, nil
	}
	return m.detectWebsiteConfigDir(ctx)
}

// detectWebsiteConfigDir 解析 nginx -V 找到主配置，再从 include 指令中确认网站配置目录；
// 优先选择名为 conf.d 的目录，没有任何被 include 的目录时返回错误而不是写入无效位置。
func (m WebsiteManager) detectWebsiteConfigDir(ctx context.Context) (string, error) {
	output, err := m.run(ctx, "-V")
	if err != nil {
		return "", fmt.Errorf("read nginx build configuration: %w", err)
	}
	confPath, prefix := parseNginxBuildConfig(string(output))
	if confPath == "" {
		if prefix == "" {
			return "", errors.New("nginx -V 输出中未找到 --conf-path 或 --prefix，无法确定主配置位置")
		}
		confPath = filepath.Join(prefix, "conf", "nginx.conf")
	}
	if !filepath.IsAbs(confPath) {
		confPath = filepath.Join(prefix, confPath)
	}
	dirs, err := includedConfigDirs(confPath, prefix)
	if err != nil {
		return "", err
	}
	if len(dirs) == 0 {
		return "", fmt.Errorf("nginx 主配置 %s 未 include 任何配置目录，网站配置无处可写", confPath)
	}
	for _, dir := range dirs {
		if filepath.Base(dir) == "conf.d" {
			return dir, nil
		}
	}
	return dirs[0], nil
}

var (
	nginxHTTPLogPathPattern  = regexp.MustCompile(`--http-log-path=(\S+)`)
	nginxErrorLogPathPattern = regexp.MustCompile(`--error-log-path=(\S+)`)
)

// WebsiteLogDir 返回该节点 Nginx 的访问日志目录，从 nginx -V 构建参数解析。
func (m WebsiteManager) WebsiteLogDir(ctx context.Context) (string, error) {
	output, err := m.run(ctx, "-V")
	if err != nil {
		return "", fmt.Errorf("read nginx build configuration: %w", err)
	}
	dir := parseNginxLogDir(string(output))
	if dir == "" {
		return "", errors.New("nginx -V 输出中未找到 --http-log-path 或 --error-log-path，无法确定日志目录")
	}
	return dir, nil
}

// parseNginxLogDir 从 nginx -V 输出解析访问日志目录：优先 --http-log-path 所在目录，
// 其次 --error-log-path 所在目录，最后回落到 --prefix/logs；均不可用时返回空字符串。
func parseNginxLogDir(output string) string {
	for _, pattern := range []*regexp.Regexp{nginxHTTPLogPathPattern, nginxErrorLogPathPattern} {
		if match := pattern.FindStringSubmatch(output); len(match) == 2 && filepath.IsAbs(match[1]) {
			return filepath.Dir(match[1])
		}
	}
	if match := nginxPrefixPattern.FindStringSubmatch(output); len(match) == 2 && filepath.IsAbs(match[1]) {
		return filepath.Join(match[1], "logs")
	}
	return ""
}

func parseNginxBuildConfig(output string) (confPath, prefix string) {
	if match := nginxConfPathPattern.FindStringSubmatch(output); len(match) == 2 {
		confPath = match[1]
	}
	if match := nginxPrefixPattern.FindStringSubmatch(output); len(match) == 2 {
		prefix = match[1]
	}
	return confPath, prefix
}

// includedConfigDirs 从主配置出发递归解析 include 指令（限深 8 层，防循环引用），
// 返回在 http 上下文中以通配符方式被 include 的目录。include 的相对路径按 Nginx 规则
// 基于 prefix 解析；只有 http 块内的通配目录才适合放置网站 server 块，server 等其它
// 上下文中的 include（如 AlmaLinux default.d）会被跳过。
func includedConfigDirs(mainConf, prefix string) ([]string, error) {
	dirs := map[string]bool{}
	visited := map[string]bool{}
	var walk func(path string, depth int, context []string) error
	walk = func(path string, depth int, context []string) error {
		if depth > 8 || visited[path] {
			return nil
		}
		visited[path] = true
		data, err := os.ReadFile(path)
		if err != nil {
			// 被 include 的文件可能尚未存在；只有主配置缺失才是错误。
			if depth == 0 {
				return fmt.Errorf("read nginx main config: %w", err)
			}
			return nil
		}
		for _, include := range parseNginxIncludes(string(data), context) {
			target := include.target
			if !filepath.IsAbs(target) {
				target = filepath.Join(prefix, target)
			}
			if strings.ContainsAny(target, "*?[") {
				if len(include.context) == 1 && include.context[0] == "http" {
					dirs[filepath.Dir(target)] = true
				}
				matches, _ := filepath.Glob(target)
				for _, match := range matches {
					if err := walk(match, depth+1, include.context); err != nil {
						return err
					}
				}
				continue
			}
			// 文件 include 会把当前上下文带入被包含的文件。
			if err := walk(target, depth+1, include.context); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(mainConf, 0, nil); err != nil {
		return nil, err
	}
	result := make([]string, 0, len(dirs))
	for dir := range dirs {
		result = append(result, dir)
	}
	sort.Strings(result)
	return result, nil
}

// nginxInclude 是一条 include 指令：目标路径和指令所在的块上下文（如 ["http"]）。
type nginxInclude struct {
	target  string
	context []string
}

// parseNginxIncludes 提取配置文件中的 include 指令，并记录指令所在的块上下文。
// base 是该文件被 include 时继承的上下文；# 之后的内容视为注释。
// 这是一个轻量扫描器，只跟踪块名，不处理引号内的特殊字符。
func parseNginxIncludes(content string, base []string) []nginxInclude {
	// 先去掉注释，再按空白切分，{ } ; 视为独立 token。
	var cleaned strings.Builder
	for _, line := range strings.Split(content, "\n") {
		if index := strings.Index(line, "#"); index >= 0 {
			line = line[:index]
		}
		cleaned.WriteString(line)
		cleaned.WriteByte('\n')
	}
	tokens := strings.FieldsFunc(cleaned.String(), func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\r' || r == '\n'
	})
	stack := append([]string(nil), base...)
	var includes []nginxInclude
	var words []string
	flush := func() {
		if len(words) == 2 && words[0] == "include" {
			includes = append(includes, nginxInclude{target: words[1], context: append([]string(nil), stack...)})
		}
		words = words[:0]
	}
	for _, token := range tokens {
		// token 可能混合指令与分隔符（如 "include"、"/path;"），逐字符拆分。
		for _, part := range splitNginxToken(token) {
			switch part {
			case "{":
				if len(words) > 0 {
					stack = append(stack, words[0])
				} else {
					stack = append(stack, "")
				}
				words = words[:0]
			case "}":
				if len(stack) > 0 {
					stack = stack[:len(stack)-1]
				}
				words = words[:0]
			case ";":
				flush()
			default:
				words = append(words, part)
			}
		}
	}
	return includes
}

// splitNginxToken 把扫描出的字段进一步按 { } ; 拆成单独的分隔符 token。
func splitNginxToken(token string) []string {
	var parts []string
	start := -1
	for i := 0; i < len(token); i++ {
		if token[i] == '{' || token[i] == '}' || token[i] == ';' {
			if start >= 0 {
				parts = append(parts, token[start:i])
				start = -1
			}
			parts = append(parts, token[i:i+1])
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		parts = append(parts, token[start:])
	}
	return parts
}

// snapshotManaged 读取配置目录中全部 host-hive-*.conf 及历史共用配置的内容。
func (m WebsiteManager) snapshotManaged(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read nginx config directory: %w", err)
	}
	snapshot := map[string][]byte{}
	for _, entry := range entries {
		if entry.IsDir() || !managedWebsiteConfig(entry.Name()) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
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
func (m WebsiteManager) writeManaged(dir string, desired map[string][]byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read nginx config directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !managedWebsiteConfig(name) {
			continue
		}
		if content, ok := desired[name]; ok {
			if existing, readErr := os.ReadFile(filepath.Join(dir, name)); readErr == nil && string(existing) == string(content) {
				delete(desired, name)
			}
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("remove stale nginx config %s: %w", name, err)
		}
	}
	for name, content := range desired {
		if err := m.writeConfig(dir, name, content); err != nil {
			return err
		}
	}
	return nil
}

func (m WebsiteManager) writeConfig(dir, name string, content []byte) error {
	temporary, err := os.CreateTemp(dir, ".host-hive-site-*.conf")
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
	if err := os.Rename(temporaryName, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("activate nginx config: %w", err)
	}
	return nil
}

// restoreManaged 把配置目录恢复到快照状态：删除快照之外的托管文件，重写快照内容。
func (m WebsiteManager) restoreManaged(dir string, snapshot map[string][]byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read nginx config directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !managedWebsiteConfig(name) {
			continue
		}
		if _, ok := snapshot[name]; !ok {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	for name, content := range snapshot {
		if err := m.writeConfig(dir, name, content); err != nil {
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
	// 启用记录日志时允许留空（应用配置时解析默认位置），自定义路径必须是绝对路径。
	if website.LogEnabled && website.LogPath != "" {
		if !filepath.IsAbs(website.LogPath) || len(website.LogPath) > 1024 ||
			!websiteLogPathPattern.MatchString(website.LogPath) ||
			strings.Contains(website.LogPath, "..") || strings.HasSuffix(website.LogPath, "/") {
			return errors.New("日志文件路径无效")
		}
	}
	return nil
}

// RenderWebsite 渲染单个站点的 server 块；UNIX Socket 目标会转换为 http://unix:... 形式。
// 启用记录日志且未解析日志路径（LogPath 为空）时返回错误；Apply 会先解析默认位置再调用。
func RenderWebsite(website types.Website) ([]byte, error) {
	var output bytes.Buffer
	proxyPass := website.Target
	if website.TargetType == types.WebsiteTargetUNIX {
		proxyPass = "http://unix:" + website.Target + ":"
	}
	accessLog := website.LogPath
	if !website.LogEnabled {
		accessLog = ""
	} else if strings.TrimSpace(accessLog) == "" {
		return nil, errors.New("启用记录日志时必须先解析日志文件路径")
	}
	data := struct {
		Domain    string
		ProxyHost string
		ProxyPass string
		Rewrites  []types.WebsiteRewrite
		AccessLog string
	}{website.Domain, website.ProxyHost, proxyPass, website.Rewrites, accessLog}
	if err := websiteTemplate.Execute(&output, data); err != nil {
		return nil, fmt.Errorf("render nginx config: %w", err)
	}
	return output.Bytes(), nil
}

func IsValidProxyHost(host string) bool {
	return host != "" && net.ParseIP(host) == nil
}
