//go:build linux

package website

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"host-hive/pkg/types"
)

var websiteDomainPattern = regexp.MustCompile(`^[a-zA-Z0-9](?:[a-zA-Z0-9.-]{0,251}[a-zA-Z0-9])?$`)

var websitePathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!$&'()*+,;=:@/%-]*$`)

var websiteLogPathPattern = regexp.MustCompile(`^/([A-Za-z0-9._+@:-]+/?)+$`)

// websiteRedirectPathPattern 限制重定向源路径和站内目标路径的字符集：在通用 URI 路径字符
// 基础上排除对 Nginx 配置有语法含义的字符（$ 变量、; 分隔符和引号），
// 生成的 location 与 return 指令因此不需要任何转义。
var websiteRedirectPathPattern = regexp.MustCompile(`^/[A-Za-z0-9._~!&()*+,=:@/%-]*$`)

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

func IsValidProxyHost(host string) bool {
	return host != "" && net.ParseIP(host) == nil
}

// 「代理配置」分区各能力的数量上限：限制渲染出的指令规模，也约束任务载荷大小。
const (
	maxWebsiteIgnoreHeaders    = 16
	maxWebsiteStaticExtensions = 32
	maxWebsiteGzipTypes        = 64
	maxWebsiteAccessEntries    = 128
	maxWebsiteAuthUsers        = 32
)

var (
	// websiteSizePattern 匹配 Nginx 的容量写法，如 10m、1g、512k。
	websiteSizePattern = regexp.MustCompile(`^\d{1,8}[kKmMgG]?$`)
	// websiteTimePattern 匹配 Nginx 的时间写法，如 60、10m、1h、30s、500ms、7d。
	websiteTimePattern = regexp.MustCompile(`^\d{1,8}(?:ms|[smhdwyM])?$`)
	// websiteCacheKeyPattern 限制缓存键只能由普通字符和 $name/${name} 变量组成，
	// 空格、分号、引号和裸花括号都被排除，渲染出的 proxy_cache_key 因此不需要转义。
	websiteCacheKeyPattern = regexp.MustCompile(`^(?:[A-Za-z0-9_./:-]|\$(?:\{[A-Za-z_][A-Za-z0-9_]*\}|[A-Za-z_][A-Za-z0-9_]*))*$`)
	// websiteMIMEPattern 匹配 MIME 类型，只允许小写形式。
	websiteMIMEPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/[a-z0-9][a-z0-9!#$&^_.+-]*$`)
	// websiteExtensionPattern 匹配不含点的静态资源后缀。
	websiteExtensionPattern = regexp.MustCompile(`^[a-z0-9]{1,16}$`)
	// websiteUsernamePattern 限制认证用户名：不含冒号（htpasswd 的分隔符）、空白和控制字符。
	websiteUsernamePattern = regexp.MustCompile(`^[A-Za-z0-9._@-]{1,64}$`)
)

// websiteIgnoreHeaders 是 proxy_ignore_headers 接受的响应头白名单，键为小写形式，
// 值为写入配置的规范写法；白名单外的值会被 Nginx 拒绝，因此在保存前就拦下。
var websiteIgnoreHeaders = map[string]string{
	"x-accel-redirect":   "X-Accel-Redirect",
	"x-accel-expires":    "X-Accel-Expires",
	"x-accel-limit-rate": "X-Accel-Limit-Rate",
	"x-accel-buffering":  "X-Accel-Buffering",
	"x-accel-charset":    "X-Accel-Charset",
	"expires":            "Expires",
	"cache-control":      "Cache-Control",
	"set-cookie":         "Set-Cookie",
	"vary":               "Vary",
}

// CanonicalWebsiteIgnoreHeader 返回 proxy_ignore_headers 中该响应头的规范写法（如
// set-cookie -> Set-Cookie）；不在白名单内时返回 ok=false，由调用方报错。
func CanonicalWebsiteIgnoreHeader(name string) (string, bool) {
	canonical, ok := websiteIgnoreHeaders[strings.ToLower(strings.TrimSpace(name))]
	return canonical, ok
}

// validateWebsiteSettings 校验站点能力设置。校验同时承担 Nginx 配置注入防护：
// 所有取值都被限制在明确的字符集或白名单内，渲染出的指令不需要转义。
func validateWebsiteSettings(settings types.WebsiteSettings) error {
	for _, validate := range []func() error{
		func() error { return validateWebsiteCache(settings.Cache) },
		func() error { return validateWebsiteGzip(settings.Gzip) },
		func() error { return validateWebsiteAccess(settings.Access) },
		func() error { return validateWebsiteAuth(settings.Auth) },
		func() error { return validateWebsiteWebSocket(settings.WebSocket) },
	} {
		if err := validate(); err != nil {
			return err
		}
	}
	return nil
}

func validateWebsiteCache(cache types.WebsiteCacheSettings) error {
	if !cache.Enabled {
		return nil
	}
	if key := strings.TrimSpace(cache.Key); key != "" &&
		(len(key) > 200 || !websiteCacheKeyPattern.MatchString(key)) {
		return errors.New("缓存：缓存键只能包含普通字符和 $变量，长度不超过 200")
	}
	for _, field := range []struct{ name, value string }{
		{"共享内存大小", cache.ZoneSize}, {"容量上限", cache.MaxSize},
	} {
		if value := strings.TrimSpace(field.value); value != "" && !websiteSizePattern.MatchString(value) {
			return fmt.Errorf("缓存：%s %q 无效，应形如 10m 或 1g", field.name, value)
		}
	}
	for _, field := range []struct{ name, value string }{
		{"闲置过期时间", cache.Inactive}, {"缓存时长", cache.Valid}, {"浏览器缓存时长", cache.StaticExpires},
	} {
		if value := strings.TrimSpace(field.value); value != "" && !websiteTimePattern.MatchString(value) {
			return fmt.Errorf("缓存：%s %q 无效，应形如 10m、1h 或 7d", field.name, value)
		}
	}
	if len(cache.IgnoreHeaders) > maxWebsiteIgnoreHeaders {
		return fmt.Errorf("缓存：忽略响应头最多 %d 个", maxWebsiteIgnoreHeaders)
	}
	for _, header := range cache.IgnoreHeaders {
		if _, ok := CanonicalWebsiteIgnoreHeader(header); !ok {
			return fmt.Errorf("缓存：不支持忽略响应头 %q", header)
		}
	}
	if len(cache.StaticExtensions) > maxWebsiteStaticExtensions {
		return fmt.Errorf("缓存：静态资源后缀最多 %d 个", maxWebsiteStaticExtensions)
	}
	for _, extension := range cache.StaticExtensions {
		if !websiteExtensionPattern.MatchString(extension) {
			return fmt.Errorf("缓存：静态资源后缀 %q 无效，应为不含点的字母或数字", extension)
		}
	}
	if path := strings.TrimSpace(cache.Path); path != "" {
		if !filepath.IsAbs(path) || len(path) > 1024 || !websiteLogPathPattern.MatchString(path) ||
			strings.Contains(path, "..") || strings.HasSuffix(path, "/") {
			return errors.New("缓存：缓存目录必须是绝对路径")
		}
	}
	return nil
}

func validateWebsiteGzip(gzip types.WebsiteGzipSettings) error {
	if !gzip.Enabled {
		return nil
	}
	if gzip.Level < 0 || gzip.Level > 9 {
		return errors.New("压缩：压缩档位应在 1 到 9 之间")
	}
	if value := strings.TrimSpace(gzip.MinLength); value != "" && !websiteSizePattern.MatchString(value) {
		return fmt.Errorf("压缩：最小压缩长度 %q 无效，应形如 1k", value)
	}
	if len(gzip.Types) > maxWebsiteGzipTypes {
		return fmt.Errorf("压缩：MIME 类型最多 %d 个", maxWebsiteGzipTypes)
	}
	for _, mimeType := range gzip.Types {
		if !websiteMIMEPattern.MatchString(mimeType) {
			return fmt.Errorf("压缩：MIME 类型 %q 无效", mimeType)
		}
	}
	return nil
}

func validateWebsiteAccess(access types.WebsiteAccessSettings) error {
	if len(access.Deny) > maxWebsiteAccessEntries {
		return fmt.Errorf("黑名单：最多 %d 条", maxWebsiteAccessEntries)
	}
	if len(access.Allow) > maxWebsiteAccessEntries {
		return fmt.Errorf("白名单：最多 %d 条", maxWebsiteAccessEntries)
	}
	for _, entry := range append(append([]string{}, access.Deny...), access.Allow...) {
		if !validWebsiteAccessEntry(entry) {
			return fmt.Errorf("访问控制：%q 不是有效的 IP 地址或网段", entry)
		}
	}
	return nil
}

// validWebsiteAccessEntry 判断一条访问控制规则：单个 IP 地址或 CIDR 网段，IPv4 与 IPv6 均可。
// Nginx 还支持 unix: 形式的套接字地址，但本控制台只经 HTTP 访问，不支持该写法。
func validWebsiteAccessEntry(entry string) bool {
	if _, err := netip.ParseAddr(entry); err == nil {
		return true
	}
	prefix, err := netip.ParsePrefix(entry)
	return err == nil && prefix.String() == entry
}

func validateWebsiteAuth(auth types.WebsiteAuthSettings) error {
	if !auth.Enabled {
		return nil
	}
	if realm := strings.TrimSpace(auth.Realm); realm != "" {
		if len([]rune(realm)) > 64 || strings.ContainsAny(realm, "\"\\\r\n") {
			return errors.New("认证：领域名不能包含引号、反斜杠或换行，长度不超过 64")
		}
	}
	if len(auth.Users) == 0 {
		return errors.New("认证：启用 HTTP 认证时至少需要一个账号")
	}
	if len(auth.Users) > maxWebsiteAuthUsers {
		return fmt.Errorf("认证：账号最多 %d 个", maxWebsiteAuthUsers)
	}
	seen := map[string]bool{}
	for _, user := range auth.Users {
		if !websiteUsernamePattern.MatchString(user.Username) {
			return fmt.Errorf("认证：用户名 %q 无效，只能包含字母、数字和 . _ @ -", user.Username)
		}
		if seen[user.Username] {
			return fmt.Errorf("认证：用户名 %q 重复", user.Username)
		}
		seen[user.Username] = true
		if !ValidAPR1Hash(user.Hash) {
			return fmt.Errorf("认证：账号 %s 尚未设置密码", user.Username)
		}
	}
	return nil
}

func validateWebsiteWebSocket(webSocket types.WebsiteWebSocketSettings) error {
	if !webSocket.Enabled {
		return nil
	}
	for _, timeout := range []int{webSocket.ReadTimeout, webSocket.SendTimeout} {
		if timeout < 0 || timeout > 86400 {
			return errors.New("WebSocket：超时应为 1 到 86400 之间的秒数")
		}
	}
	return nil
}
