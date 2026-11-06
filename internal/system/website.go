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
	"strconv"
	"strings"
	"text/template"

	"host-hive/pkg/types"
)

var websiteDomainPattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)
var websitePathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`)
var websiteLogPathPattern = regexp.MustCompile(`^/([A-Za-z0-9._+@:-]+/?)+$`)

// websiteRedirectPathPattern 限制重定向源路径和站内目标路径的字符集：在通用 URI 路径字符
// 基础上排除对 Nginx 配置有语法含义的字符（$ 变量、; 分隔符和引号），
// 生成的 location 与 return 指令因此不需要任何转义。
var websiteRedirectPathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!&()*+,=:@/%-]*$`)

// websiteTemplate 为每个启用站点生成配置：站点能力（缓存、WebSocket）需要 http 上下文的
// 指令时先渲染 Prelude，随后是 server 块——根路径 location 来自代理目标，能力设置的
// server 级指令（缓存、压缩、访问控制、认证）排在 location 之前，每条路径级代理规则追加
// 一个 location 块，配置了静态资源后缀时追加一个正则 location，每条启用的重定向规则追加
// 一个精确匹配的 location 块；Apply 在渲染前统一校验字段。
var websiteTemplate = template.Must(template.New("website").Parse(`{{.Prelude}}server {
    listen 80;
    {{- if .SSLEnabled}}
    listen 443 ssl;
    listen [::]:443 ssl;
    http2 on;
    ssl_certificate {{.SSLCert}};
    ssl_certificate_key {{.SSLKey}};
    ssl_protocols TLSv1.2 TLSv1.3;
    {{- end}}
    server_name {{.ServerNames}};
    {{- if .AccessLog}}
    access_log {{.AccessLog}};
    {{- end}}
    {{- if .ChallengeRoot}}

    location ^~ /.well-known/acme-challenge/ {
        default_type "text/plain";
        root {{.ChallengeRoot}};
    }
    {{- end}}
    {{- range .ServerDirectives}}
    {{.}}
    {{- end}}

    location / {
        proxy_set_header Host {{.ProxyHost}};
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        {{- range .LocationDirectives}}
        {{.}}
        {{- end}}
        {{- range .Rewrites}}
        rewrite {{.From}} {{.To}} last;
        {{- end}}
        proxy_pass {{.ProxyPass}};
    }
    {{- if .StaticPattern}}

    location ~* \.({{.StaticPattern}})$ {
        proxy_set_header Host {{$.ProxyHost}};
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        {{- range $.LocationDirectives}}
        {{.}}
        {{- end}}
        {{- if .StaticExpires}}
        expires {{.StaticExpires}};
        {{- end}}
        proxy_pass {{$.ProxyPass}};
    }
    {{- end}}
    {{- range .Locations}}

    location {{.Path}} {
        proxy_set_header Host {{$.ProxyHost}};
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        {{- range $.LocationDirectives}}
        {{.}}
        {{- end}}
        proxy_pass {{.ProxyPass}};
    }
    {{- end}}
    {{- range .Redirects}}

    location = {{.Path}} {
        return {{.Code}} {{.Target}};
    }
    {{- end}}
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
	// websiteAuthFileSuffix 是站点 HTTP 认证密码文件的后缀；文件名与站点配置文件
	// 共用域名派生前缀，由 Apply 一起写入、清理和回滚。
	websiteAuthFileSuffix = ".htpasswd"
)

// WebsiteConfigName 返回网站对应的配置文件名；域名中不适合文件名的字符替换为 _。
func WebsiteConfigName(domain string) string {
	return websiteConfigPrefix + websiteSafeName(domain) + ".conf"
}

// Apply 以原子替换方式更新每个网站的配置文件与认证密码文件：先写临时文件，
// nginx -t 通过后 reload；
// 校验或重载失败时恢复原有文件集合，避免留下无法加载的配置。
// 不在期望列表中的 host-hive-*.conf 与 host-hive-*.htpasswd（停用或已删除的网站）会被移除。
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
	// 启用缓存但未指定目录的站点使用默认相对路径，创建其父目录需要 Nginx prefix。
	// 使用自定义配置的站点自行书写这些指令，不需要解析默认位置。
	logDir := ""
	prefix := ""
	for _, website := range websites {
		if !website.Enabled || HasCustomConfig(website) {
			continue
		}
		if logDir == "" && website.LogEnabled && strings.TrimSpace(website.LogPath) == "" {
			logDir, err = m.WebsiteLogDir(ctx)
			if err != nil {
				return err
			}
		}
		if prefix == "" && website.Settings.Cache.Enabled && strings.TrimSpace(website.Settings.Cache.Path) == "" {
			prefix, err = m.WebsitePrefix(ctx)
			if err != nil {
				return err
			}
		}
	}
	desired := map[string][]byte{}
	logDirs := map[string]bool{}
	cacheDirs := map[string]bool{}
	for _, website := range websites {
		if !website.Enabled {
			continue
		}
		if !HasCustomConfig(website) {
			if website.LogEnabled && strings.TrimSpace(website.LogPath) == "" {
				website.LogPath = filepath.Join(logDir, website.Domain+".log")
			}
			if website.LogEnabled && website.LogPath != "" {
				logDirs[filepath.Dir(website.LogPath)] = true
			}
			// 认证密码文件与站点配置文件放在同一目录，由 Apply 统一写入。
			if website.Settings.Auth.Enabled {
				website.Settings.Auth.FilePath = filepath.Join(dir, WebsiteAuthFileName(website.Domain))
			}
			if website.Settings.Cache.Enabled {
				// Nginx 只创建缓存目录本身，父目录缺失会让 nginx -t 直接失败。
				parent, cacheErr := websiteCacheParentDir(prefix, website.Settings.Cache, website.Domain)
				if cacheErr != nil {
					return cacheErr
				}
				cacheDirs[parent] = true
			}
		}
		content, err := RenderWebsite(website)
		if err != nil {
			return err
		}
		desired[WebsiteConfigName(website.Domain)] = content
		if !HasCustomConfig(website) && website.Settings.Auth.Enabled {
			desired[WebsiteAuthFileName(website.Domain)] = []byte(WebsiteAuthFileContent(website.Settings.Auth.Users))
		}
	}
	// 日志目录不存在时 nginx -t 打不开日志文件会失败，先确保目录存在。
	for logDir := range logDirs {
		if err := os.MkdirAll(logDir, 0o750); err != nil {
			return fmt.Errorf("create log directory: %w", err)
		}
	}
	// 缓存目录由 Nginx 启动或 -t 时创建并 chown 给 worker 用户，这里只补上父目录。
	for cacheDir := range cacheDirs {
		if err := os.MkdirAll(cacheDir, 0o755); err != nil {
			return fmt.Errorf("create cache directory: %w", err)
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
	if output, err := m.run(ctx, "-t"); err != nil {
		rollback()
		// 保留 nginx 输出：其中包含出错文件与行号，编辑配置文件的页面据此定位错误。
		return &ConfigTestError{Output: string(output), Err: err}
	}
	if output, err := m.run(ctx, "-s", "reload"); err != nil {
		rollback()
		return commandError("nginx reload failed", err, output)
	}
	return nil
}

// commandError 把命令错误与输出拼成一条错误信息，输出为空时不追加多余分隔符。
func commandError(prefix string, err error, output []byte) error {
	message := strings.TrimSpace(string(output))
	if message == "" {
		return fmt.Errorf("%s: %w", prefix, err)
	}
	return fmt.Errorf("%s: %w: %s", prefix, err, message)
}

// ConfigTestError 表示 nginx -t 校验失败；配置未生效，原有配置已恢复。
// Output 是 nginx 的原始输出，Err 是命令本身的错误。
type ConfigTestError struct {
	Output string
	Err    error
}

func (e *ConfigTestError) Error() string {
	message := strings.TrimSpace(e.Output)
	switch {
	case e.Err != nil && message == "":
		return "nginx -t failed: " + e.Err.Error()
	case e.Err != nil:
		return "nginx -t failed: " + e.Err.Error() + ": " + message
	case message == "":
		return "nginx -t failed"
	default:
		return "nginx -t failed: " + message
	}
}

func (e *ConfigTestError) Unwrap() error { return e.Err }

// nginxConfigErrorPattern 匹配 nginx -t 输出中的「in <文件>:<行号>」。
var nginxConfigErrorPattern = regexp.MustCompile(`(\S+):(\d+)`)

// ParseNginxErrorLine 从 nginx -t 输出中提取指定配置文件的出错行号；
// 输出中没有指向该文件的行号时返回 0，表示错误位置未知（例如错误来自其它配置文件）。
func ParseNginxErrorLine(output, path string) int {
	if strings.TrimSpace(output) == "" || path == "" {
		return 0
	}
	base := filepath.Base(path)
	for _, match := range nginxConfigErrorPattern.FindAllStringSubmatch(output, -1) {
		if match[1] != path && filepath.Base(match[1]) != base {
			continue
		}
		line, err := strconv.Atoi(match[2])
		if err == nil && line > 0 {
			return line
		}
	}
	return 0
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

// WebsiteConfigDir 返回该节点实际使用的网站配置目录，供接口展示配置文件路径。
func (m WebsiteManager) WebsiteConfigDir(ctx context.Context) (string, error) {
	return m.websiteConfigDir(ctx)
}

// WebsiteConfigPath 返回站点配置文件的绝对路径；目录解析失败时返回错误。
func (m WebsiteManager) WebsiteConfigPath(ctx context.Context, domain string) (string, error) {
	dir, err := m.websiteConfigDir(ctx)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, WebsiteConfigName(domain)), nil
}

// ReadWebsiteConfig 读取节点上站点配置文件的路径与内容；文件不存在时返回的路径仍然有效，
// 调用方用 errors.Is(err, fs.ErrNotExist) 区分「站点尚未生成配置文件」与读取失败。
func (m WebsiteManager) ReadWebsiteConfig(ctx context.Context, domain string) (string, string, error) {
	path, err := m.WebsiteConfigPath(ctx, domain)
	if err != nil {
		return "", "", err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return path, "", err
	}
	return path, string(data), nil
}

// PreviewWebsite 渲染站点将要写入配置文件的内容：自定义配置原样返回，
// 否则按网站字段生成 server 块。logDir 是站点的 Nginx 日志目录，站点启用记录日志
// 且使用默认位置时必须提供，否则返回错误（调用方负责按节点解析日志目录）。
// configDir 是站点的 Nginx 配置目录，启用 HTTP 认证时用于展示认证密码文件的绝对路径；
// 为空时（Agent 节点在控制中心预览）退回文件名。
func PreviewWebsite(website types.Website, logDir, configDir string) (string, error) {
	if HasCustomConfig(website) {
		return NormalizeWebsiteConfig(website.CustomConfig)
	}
	if website.LogEnabled && strings.TrimSpace(website.LogPath) == "" {
		if strings.TrimSpace(logDir) == "" {
			return "", errors.New("节点未提供 Nginx 日志目录，无法解析默认日志位置")
		}
		website.LogPath = filepath.Join(strings.TrimRight(logDir, "/"), website.Domain+".log")
	}
	if website.Settings.Auth.Enabled && strings.TrimSpace(website.Settings.Auth.FilePath) == "" &&
		strings.TrimSpace(configDir) != "" {
		website.Settings.Auth.FilePath = filepath.Join(strings.TrimRight(configDir, "/"), WebsiteAuthFileName(website.Domain))
	}
	content, err := RenderWebsite(website)
	if err != nil {
		return "", err
	}
	return string(content), nil
}

// maxWebsiteCustomConfigBytes 限制单个站点自定义配置的大小，避免超长内容占满数据库和任务载荷。
const maxWebsiteCustomConfigBytes = 64 << 10

// ErrWebsiteConfigTooLarge 表示自定义配置内容超出大小限制。
var ErrWebsiteConfigTooLarge = errors.New("website config too large")

// HasCustomConfig 判断站点是否使用自定义配置文件内容。
func HasCustomConfig(website types.Website) bool {
	return strings.TrimSpace(website.CustomConfig) != ""
}

// NormalizeWebsiteConfig 规范化用户提交的配置内容：统一换行符为 LF、去掉首尾空白并保证以换行结尾，
// 超出大小限制或包含 NUL 字节时返回错误。返回空字符串表示恢复自动生成。
func NormalizeWebsiteConfig(content string) (string, error) {
	if len(content) > maxWebsiteCustomConfigBytes {
		return "", ErrWebsiteConfigTooLarge
	}
	if strings.ContainsRune(content, 0) {
		return "", errors.New("配置内容包含非法字符")
	}
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	normalized = strings.TrimSpace(normalized)
	if normalized == "" {
		return "", nil
	}
	return normalized + "\n", nil
}

// proxyPassPattern 匹配一条 proxy_pass 指令，捕获其目标值（可能带结尾分号）。
var proxyPassPattern = regexp.MustCompile(`\bproxy_pass\s+(\S+)`)

// ParseProxyTarget 从站点配置内容中解析实际生效的转发地址，返回文档顺序中的第一个
// proxy_pass 指令的目标：http://unix:/path 形式转换为 UNIX Socket 目标，其余按 URL 处理，
// 注释掉的指令会被忽略。配置中没有 proxy_pass 或目标为空时返回 ok=false，调用方回落到
// 网站记录中的 target。值中的 nginx 变量（如 http://$backend）原样返回，由探测方标记为无法探测。
func ParseProxyTarget(content string) (targetType, target string, ok bool) {
	for _, line := range strings.Split(content, "\n") {
		match := proxyPassPattern.FindStringSubmatch(stripNginxComment(line))
		if match == nil {
			continue
		}
		value := strings.TrimSuffix(strings.TrimSpace(match[1]), ";")
		if value == "" {
			continue
		}
		if rest, found := strings.CutPrefix(value, "http://unix:"); found {
			// nginx 的 UNIX Socket 目标写作 http://unix:/path[:uri]，自动生成的配置以 ":" 结尾。
			path, _, _ := strings.Cut(rest, ":")
			if path == "" {
				continue
			}
			return types.WebsiteTargetUNIX, path, true
		}
		return types.WebsiteTargetURL, value, true
	}
	return "", "", false
}

// stripNginxComment 去掉一行中位于引号外的注释内容，避免把注释里的指令当作配置。
func stripNginxComment(line string) string {
	inSingle, inDouble := false, false
	for index, char := range line {
		switch char {
		case '\'':
			if !inDouble {
				inSingle = !inSingle
			}
		case '"':
			if !inSingle {
				inDouble = !inDouble
			}
		case '#':
			if !inSingle && !inDouble {
				return line[:index]
			}
		}
	}
	return line
}

// EffectiveWebsiteTarget 返回站点实际生效的转发地址（类型与值）：站点使用自定义配置且能从中
// 解析出 proxy_pass 时为解析结果，否则为网站记录中的 target_type 与 target。
func EffectiveWebsiteTarget(website types.Website) (targetType, target string) {
	if HasCustomConfig(website) {
		if parsedType, parsed, ok := ParseProxyTarget(website.CustomConfig); ok {
			return parsedType, parsed
		}
	}
	return website.TargetType, website.Target
}

// EffectiveWebsite 返回填充了 effective_target_type 与 effective_target 的网站副本，供 API
// 响应使用；网站记录中的 target 保持不变，前端据此展示实际生效的转发地址及其来源。
func EffectiveWebsite(website types.Website) types.Website {
	website.EffectiveTargetType, website.EffectiveTarget = EffectiveWebsiteTarget(website)
	return website
}

// RedactedWebsite 返回隐藏 HTTP 认证密码哈希的网站副本：管理端只需要知道账号是否已设置密码
// （HasPassword），哈希本身只写入节点上的密码文件，不出现在 API 响应里。
// 下发给 Agent 的 website.apply 载荷不经过该函数，Agent 需要哈希来生成密码文件。
func RedactedWebsite(website types.Website) types.Website {
	if len(website.Settings.Auth.Users) == 0 {
		return website
	}
	users := make([]types.WebsiteAuthUser, 0, len(website.Settings.Auth.Users))
	for _, user := range website.Settings.Auth.Users {
		user.HasPassword = ValidAPR1Hash(user.Hash)
		user.Hash, user.Password = "", ""
		users = append(users, user)
	}
	website.Settings.Auth.Users = users
	return website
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
	if name == legacyWebsiteConfig {
		return true
	}
	if !strings.HasPrefix(name, websiteConfigPrefix) {
		return false
	}
	return strings.HasSuffix(name, ".conf") || strings.HasSuffix(name, websiteAuthFileSuffix)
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
		if err := m.writeConfig(dir, name, content, websiteFileMode(name)); err != nil {
			return err
		}
	}
	return nil
}

// websiteFileMode 返回托管文件的权限：配置文件保持 0640，认证密码文件放宽到 0644，
// 因为 Nginx worker 进程（通常是 nginx 用户）需要读取它。
func websiteFileMode(name string) os.FileMode {
	if strings.HasSuffix(name, websiteAuthFileSuffix) {
		return 0o644
	}
	return 0o640
}

func (m WebsiteManager) writeConfig(dir, name string, content []byte, mode os.FileMode) error {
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
	if err := temporary.Chmod(mode); err != nil {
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
		if err := m.writeConfig(dir, name, content, websiteFileMode(name)); err != nil {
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
	seen := map[string]bool{strings.ToLower(website.Domain): true}
	for _, alias := range website.Aliases {
		alias = strings.TrimSpace(alias)
		if !validWebsiteServerName(alias) || seen[strings.ToLower(alias)] {
			return errors.New("别名域名格式无效或重复")
		}
		seen[strings.ToLower(alias)] = true
	}
	if err := validateWebsiteTarget(website.TargetType, website.Target); err != nil {
		return err
	}
	if website.ProxyHost == "" || strings.ContainsAny(website.ProxyHost, "\r\n;{}") {
		return errors.New("发送主机无效")
	}
	for _, rewrite := range website.Rewrites {
		if !websitePathPattern.MatchString(rewrite.From) || !websitePathPattern.MatchString(rewrite.To) {
			return errors.New("URL Rewrite 路径无效")
		}
	}
	if err := validateWebsiteProxies(website.Proxies); err != nil {
		return err
	}
	if err := validateWebsiteRedirects(website.Redirects, website.Proxies); err != nil {
		return err
	}
	if err := validateWebsiteSettings(website.Settings); err != nil {
		return err
	}
	// 启用记录日志时允许留空（应用配置时解析默认位置），自定义路径必须是绝对路径。
	if website.LogEnabled && website.LogPath != "" {
		if !filepath.IsAbs(website.LogPath) || len(website.LogPath) > 1024 ||
			!websiteLogPathPattern.MatchString(website.LogPath) ||
			strings.Contains(website.LogPath, "..") || strings.HasSuffix(website.LogPath, "/") {
			return errors.New("日志文件路径无效")
		}
	}
	// 部署证书的站点：证书与私钥路径必须是绝对路径且不含路径穿越，文件是否存在由 nginx -t 校验。
	if website.SSL.Enabled {
		for _, path := range []string{website.SSL.CertPath, website.SSL.KeyPath} {
			if !filepath.IsAbs(path) || len(path) > 1024 ||
				!websiteLogPathPattern.MatchString(path) || strings.Contains(path, "..") {
				return errors.New("证书文件路径无效")
			}
		}
	}
	// 签发期间临时注入的 ACME challenge 目录：同样是绝对路径约束。
	if website.ChallengeRoot != "" {
		if !filepath.IsAbs(website.ChallengeRoot) || strings.Contains(website.ChallengeRoot, "..") {
			return errors.New("challenge 目录路径无效")
		}
	}
	return nil
}

// maxWebsiteProxies 限制单站点的路径级代理规则数量，避免生成过长的 server 块。
const maxWebsiteProxies = 32

// maxWebsiteProxyNoteRunes 限制单条代理规则备注的长度，与列表展示宽度保持同一量级。
const maxWebsiteProxyNoteRunes = 200

// validateWebsiteProxies 校验路径级代理规则：路径必须是以 / 开头的合法 URI 路径且互不重复，
// 根路径 / 由站点的代理目标决定，不允许再写一条规则；目标与站点代理目标使用同一套校验。
func validateWebsiteProxies(proxies []types.WebsiteProxy) error {
	if len(proxies) > maxWebsiteProxies {
		return fmt.Errorf("代理规则数量超出限制（最多 %d 条）", maxWebsiteProxies)
	}
	seen := map[string]bool{}
	for _, proxy := range proxies {
		if proxy.Path == "/" {
			return errors.New("代理规则路径不能为 /，根路径由代理目标决定")
		}
		if !websitePathPattern.MatchString(proxy.Path) {
			return fmt.Errorf("代理规则路径 %q 无效", proxy.Path)
		}
		if seen[proxy.Path] {
			return fmt.Errorf("代理规则路径 %q 重复", proxy.Path)
		}
		seen[proxy.Path] = true
		if err := validateWebsiteTarget(proxy.TargetType, proxy.Target); err != nil {
			return fmt.Errorf("代理规则 %s：%w", proxy.Path, err)
		}
		if len([]rune(proxy.Note)) > maxWebsiteProxyNoteRunes || strings.ContainsAny(proxy.Note, "\r\n") {
			return fmt.Errorf("代理规则 %s 的备注无效", proxy.Path)
		}
	}
	return nil
}

// validateWebsiteTarget 校验一个代理目标：URL 目标必须是 http/https 绝对地址，
// UNIX Socket 目标必须是以 / 开头且不含换行和分号的路径；站点与路径规则共用。
func validateWebsiteTarget(targetType, target string) error {
	switch targetType {
	case types.WebsiteTargetURL:
		u, err := url.ParseRequestURI(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("URL 目标地址无效")
		}
	case types.WebsiteTargetUNIX:
		if !strings.HasPrefix(target, "/") || strings.ContainsAny(target, "\r\n;") {
			return errors.New("UNIX Socket 路径无效")
		}
	default:
		return errors.New("目标类型不受支持")
	}
	return nil
}

// maxWebsiteRedirects 限制单站点的路径级重定向规则数量，与代理规则保持同一量级。
const maxWebsiteRedirects = 32

// validateWebsiteRedirects 校验路径级重定向规则：源路径必须以 / 开头、不能为根路径 /、
// 互不重复，也不能与代理规则路径冲突（精确匹配的 location 会让同路径代理规则失效）；
// 状态码仅支持 301 和 302；目标必须是 http/https 绝对地址或以 / 开头的站内路径。
func validateWebsiteRedirects(redirects []types.WebsiteRedirect, proxies []types.WebsiteProxy) error {
	if len(redirects) > maxWebsiteRedirects {
		return fmt.Errorf("重定向规则数量超出限制（最多 %d 条）", maxWebsiteRedirects)
	}
	proxied := map[string]bool{}
	for _, proxy := range proxies {
		proxied[proxy.Path] = true
	}
	seen := map[string]bool{}
	for _, redirect := range redirects {
		if redirect.Path == "/" {
			return errors.New("重定向源路径不能为 /，根路径由代理目标决定")
		}
		if !websiteRedirectPathPattern.MatchString(redirect.Path) {
			return fmt.Errorf("重定向源路径 %q 无效", redirect.Path)
		}
		if seen[redirect.Path] {
			return fmt.Errorf("重定向源路径 %q 重复", redirect.Path)
		}
		seen[redirect.Path] = true
		if proxied[redirect.Path] {
			return fmt.Errorf("重定向源路径 %q 与代理规则冲突，同一路径只能生效一种", redirect.Path)
		}
		if redirect.Code != types.WebsiteRedirectPermanent && redirect.Code != types.WebsiteRedirectTemporary {
			return fmt.Errorf("重定向 %s：状态码仅支持 301 和 302", redirect.Path)
		}
		if err := validateWebsiteRedirectTarget(redirect.Target); err != nil {
			return fmt.Errorf("重定向 %s：%w", redirect.Path, err)
		}
	}
	return nil
}

// validateWebsiteRedirectTarget 校验重定向目标：站内路径以 / 开头，跨站目标必须是
// http/https 绝对地址。两者都不允许携带查询字符串和锚点（原始参数由「保留 URI 参数」
// 选项统一追加），也不允许空白和 Nginx 配置语法字符，生成的 return 指令因此无需转义。
func validateWebsiteRedirectTarget(target string) error {
	if target == "" {
		return errors.New("目标地址不能为空")
	}
	if strings.ContainsAny(target, "?#") {
		return errors.New("目标地址不能携带查询字符串或锚点，需要时勾选「保留 URI 参数」")
	}
	if strings.IndexFunc(target, func(r rune) bool {
		return r <= ' ' || r == 0x7f || strings.ContainsRune(";\"'{}\\$", r)
	}) >= 0 {
		return errors.New("目标地址包含空白或 Nginx 配置非法字符")
	}
	if strings.HasPrefix(target, "/") {
		if !websiteRedirectPathPattern.MatchString(target) {
			return errors.New("站内目标路径无效")
		}
		return nil
	}
	u, err := url.ParseRequestURI(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return errors.New("URL 目标地址无效")
	}
	return nil
}

func validWebsiteServerName(domain string) bool {
	if host, port, found := strings.Cut(domain, ":"); found {
		if port == "" {
			return false
		}
		value, err := strconv.Atoi(port)
		if err != nil || value < 1 || value > 65535 {
			return false
		}
		domain = host
	}
	if strings.HasPrefix(domain, "*.") {
		domain = "wildcard." + strings.TrimPrefix(domain, "*.")
	}
	return websiteDomainPattern.MatchString(domain) && !strings.Contains(domain, "..")
}

// RenderWebsite 渲染单个站点的 server 块；UNIX Socket 目标会转换为 http://unix:... 形式。
// 启用记录日志且未解析日志路径（LogPath 为空）时返回错误；Apply 会先解析默认位置再调用。
// 站点能力（代理配置）先渲染为指令片段：http 上下文指令作为 Prelude 写在 server 块之前，
// server 级与 location 级指令插入模板对应位置。
// 站点设置了自定义配置时原样返回该内容，忽略自动生成的 server 块。
func RenderWebsite(website types.Website) ([]byte, error) {
	if HasCustomConfig(website) {
		content, err := NormalizeWebsiteConfig(website.CustomConfig)
		if err != nil {
			return nil, fmt.Errorf("normalize website config: %w", err)
		}
		if content == "" {
			return nil, errors.New("自定义配置内容为空")
		}
		return []byte(content), nil
	}
	var output bytes.Buffer
	proxyPass := websiteProxyPass(website.TargetType, website.Target)
	accessLog := website.LogPath
	if !website.LogEnabled {
		accessLog = ""
	} else if strings.TrimSpace(accessLog) == "" {
		return nil, errors.New("启用记录日志时必须先解析日志文件路径")
	}
	names := append([]string{website.Domain}, website.Aliases...)
	// 每条路径级代理规则生成一个附加 location 块，排在根路径 location 之后；
	// nginx 按最长前缀匹配，书写顺序不影响生效结果。
	locations := make([]websiteLocation, 0, len(website.Proxies))
	for _, proxy := range website.Proxies {
		locations = append(locations, websiteLocation{Path: proxy.Path, ProxyPass: websiteProxyPass(proxy.TargetType, proxy.Target)})
	}
	// 每条启用的重定向规则生成一个精确匹配的 location（= 前缀），排在代理规则之后；
	// 精确匹配优先于所有前缀 location，停用的规则只保留在网站记录中、不写入配置。
	redirects := make([]websiteRedirect, 0, len(website.Redirects))
	for _, redirect := range website.Redirects {
		if !redirect.Enabled {
			continue
		}
		redirects = append(redirects, websiteRedirect{
			Path:   redirect.Path,
			Code:   redirect.Code,
			Target: websiteRedirectTarget(redirect.Target, redirect.PreserveQuery),
		})
	}
	settings := renderWebsiteSettings(website)
	ssl := website.SSL
	if ssl.Enabled && (strings.TrimSpace(ssl.CertPath) == "" || strings.TrimSpace(ssl.KeyPath) == "") {
		return nil, errors.New("启用 HTTPS 时必须提供证书与私钥路径")
	}
	data := struct {
		Prelude            string
		ServerNames        string
		ProxyHost          string
		ProxyPass          string
		Rewrites           []types.WebsiteRewrite
		AccessLog          string
		SSLEnabled         bool
		SSLCert            string
		SSLKey             string
		ChallengeRoot      string
		ServerDirectives   []string
		LocationDirectives []string
		StaticPattern      string
		StaticExpires      string
		Locations          []websiteLocation
		Redirects          []websiteRedirect
	}{
		Prelude:            settings.Prelude,
		ServerNames:        strings.Join(names, " "),
		ProxyHost:          website.ProxyHost,
		ProxyPass:          proxyPass,
		Rewrites:           website.Rewrites,
		AccessLog:          accessLog,
		SSLEnabled:         ssl.Enabled,
		SSLCert:            ssl.CertPath,
		SSLKey:             ssl.KeyPath,
		ChallengeRoot:      website.ChallengeRoot,
		ServerDirectives:   settings.Server,
		LocationDirectives: settings.Location,
		StaticPattern:      settings.StaticPattern,
		StaticExpires:      settings.StaticExpires,
		Locations:          locations,
		Redirects:          redirects,
	}
	if err := websiteTemplate.Execute(&output, data); err != nil {
		return nil, fmt.Errorf("render nginx config: %w", err)
	}
	return output.Bytes(), nil
}

// websiteLocation 是模板中一个附加 location 块的数据。
type websiteLocation struct {
	Path      string
	ProxyPass string
}

// websiteRedirect 是模板中一条重定向 location 块的数据。
type websiteRedirect struct {
	Path   string
	Code   int
	Target string
}

// websiteRedirectTarget 把重定向目标转换为 return 指令使用的地址：站内路径补全为
// $scheme://$host 前缀的绝对地址（跟随请求协议与访问域名）；保留参数时追加
// $is_args$args，把原始查询字符串原样带到目标地址。
func websiteRedirectTarget(target string, preserveQuery bool) string {
	if strings.HasPrefix(target, "/") {
		target = "$scheme://$host" + target
	}
	if preserveQuery {
		target += "$is_args$args"
	}
	return target
}

// websiteProxyPass 把代理目标转换为 nginx proxy_pass 的写法：
// UNIX Socket 目标写作 http://unix:/path:，URL 目标原样使用。
func websiteProxyPass(targetType, target string) string {
	if targetType == types.WebsiteTargetUNIX {
		return "http://unix:" + target + ":"
	}
	return target
}

func IsValidProxyHost(host string) bool {
	return host != "" && net.ParseIP(host) == nil
}
