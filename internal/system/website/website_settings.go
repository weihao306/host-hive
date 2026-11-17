//go:build linux

package website

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"host-hive/internal/system/nginx"
	"host-hive/pkg/types"
)

// 「代理配置」分区各能力的数量上限：限制渲染出的指令规模，也约束任务载荷大小。
const (
	maxWebsiteIgnoreHeaders    = 16
	maxWebsiteStaticExtensions = 32
	maxWebsiteGzipTypes        = 64
	maxWebsiteAccessEntries    = 128
	maxWebsiteAuthUsers        = 32
	// websiteDirectiveNameLen 是站点派生的 http 上下文名字（缓存区、map 变量）中域名部分的最大长度。
	websiteDirectiveNameLen = 24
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

// websiteSafeName 把域名转换为可用于文件名、目录名和 Nginx 标识的形式：
// 统一小写，非 [a-z0-9._-] 字符替换为 _，为空时回落到 site。
func websiteSafeName(domain string) string {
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
		return "site"
	}
	return name.String()
}

// websiteDirectiveName 把域名转换为可用于 Nginx 标识符的形式：统一小写，
// 非 [a-z0-9] 字符替换为 _，为空时回落到 site。
// Nginx 在引用处只把字母、数字和下划线当作变量名的一部分：map 定义的变量名带 . 或 - 时，
// 引用它的指令会在分隔符处截断，nginx -t 直接以 unknown "前缀" variable 失败，
// 因此域名里的分隔符必须替换掉。
func websiteDirectiveName(domain string) string {
	var name strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(domain)) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			name.WriteRune(r)
			continue
		}
		name.WriteByte('_')
	}
	if name.Len() == 0 {
		return "site"
	}
	return name.String()
}

// WebsiteCacheZone 返回站点的缓存区名（proxy_cache_path 的 keys_zone 名，同时用作
// proxy_cache 的值）。名字由域名派生并附加域名哈希：同一节点内多个站点不会重名，
// 域名中的非字母数字字符被替换为 _ 后可能出现的碰撞也由哈希区分。
func WebsiteCacheZone(domain string) string {
	name := websiteDirectiveName(domain)
	if len(name) > websiteDirectiveNameLen {
		name = name[:websiteDirectiveNameLen]
	}
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(domain))))
	return "hh_" + name + "_" + hex.EncodeToString(sum[:4])
}

// WebsiteWebSocketVar 返回站点 WebSocket 升级用的 map 变量名（不含 $ 前缀，渲染时补上）；
// 与缓存区同源派生，保证同一 http 上下文内不与其他站点或管理员手写的 map 冲突。
func WebsiteWebSocketVar(domain string) string {
	return WebsiteCacheZone(domain) + "_upgrade"
}

// WebsiteAuthFileName 返回站点 HTTP 认证密码文件的文件名，与站点配置文件放在同一目录，
// 由 Apply 一起写入、清理和回滚。
func WebsiteAuthFileName(domain string) string {
	return websiteConfigPrefix + websiteSafeName(domain) + websiteAuthFileSuffix
}

// WebsiteAuthFileContent 渲染 htpasswd 文件内容：每行「用户名:$apr1$ 哈希」。
// 用户名与哈希都已在校验阶段限制字符集，不含换行和冒号以外的分隔符。
func WebsiteAuthFileContent(users []types.WebsiteAuthUser) string {
	var content strings.Builder
	for _, user := range users {
		content.WriteString(user.Username)
		content.WriteByte(':')
		content.WriteString(user.Hash)
		content.WriteByte('\n')
	}
	return content.String()
}

// WebsiteCachePath 返回站点的缓存目录：显式配置的绝对路径原样使用，
// 否则使用 Nginx prefix 下按域名派生的相对路径（由 Nginx 自行解析为绝对路径）。
func WebsiteCachePath(cache types.WebsiteCacheSettings, domain string) string {
	if path := strings.TrimSpace(cache.Path); path != "" {
		return path
	}
	return types.WebsiteCacheDefaultDir + "/" + websiteSafeName(domain)
}

// WebsitePrefix 返回 Nginx 的 prefix 目录，从 nginx -V 的 --prefix 解析。
// 构建参数中没有 --prefix 时无法确定相对路径的落点，返回错误，调用方据此提示填写绝对缓存目录。
func (m WebsiteManager) WebsitePrefix(ctx context.Context) (string, error) {
	output, err := m.run(ctx, "-V")
	if err != nil {
		return "", fmt.Errorf("read nginx build configuration: %w", err)
	}
	_, prefix := nginx.BuildConfig(string(output))
	if prefix == "" || !filepath.IsAbs(prefix) {
		return "", errors.New("nginx -V 输出中未找到绝对路径的 --prefix，请填写绝对的缓存目录")
	}
	return prefix, nil
}

// websiteCacheParentDir 返回应用配置前需要确保存在的缓存父目录：Nginx 只创建缓存目录本身，
// 父目录缺失时 nginx -t 会以 mkdir() failed 结束。相对路径按 prefix 解析。
func websiteCacheParentDir(prefix string, cache types.WebsiteCacheSettings, domain string) (string, error) {
	path := WebsiteCachePath(cache, domain)
	if !filepath.IsAbs(path) {
		if prefix == "" {
			return "", errors.New("节点未提供 Nginx prefix，无法创建默认缓存目录")
		}
		path = filepath.Join(prefix, path)
	}
	return filepath.Dir(path), nil
}

// PurgeWebsiteCache 删除站点缓存目录下的全部内容并返回删除的文件数；目录不存在时返回 0。
// path 为空表示使用默认缓存目录（相对 Nginx prefix）。只清空目录内容、保留目录本身，
// Nginx 的缓存管理进程持有该目录，删除目录会让运行中的站点无法继续写入缓存。
func (m WebsiteManager) PurgeWebsiteCache(ctx context.Context, domain, path string) (int, error) {
	dir := strings.TrimSpace(path)
	if dir == "" {
		prefix, err := m.WebsitePrefix(ctx)
		if err != nil {
			return 0, err
		}
		dir = filepath.Join(prefix, WebsiteCachePath(types.WebsiteCacheSettings{}, domain))
	}
	absolute, err := filepath.Abs(dir)
	if err != nil {
		return 0, fmt.Errorf("resolve cache directory: %w", err)
	}
	// 缓存目录至少要有两层（如 <prefix>/cache/host-hive/<域名>）：拒绝把根目录或
	// /var、/etc 这类一级目录当作缓存目录清空。
	if depth := len(strings.Split(strings.Trim(absolute, "/"), "/")); depth < 3 {
		return 0, fmt.Errorf("缓存目录 %s 过浅，拒绝清除", absolute)
	}
	entries, err := os.ReadDir(absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read cache directory: %w", err)
	}
	removed := 0
	_ = filepath.WalkDir(absolute, func(_ string, entry fs.DirEntry, err error) error {
		if err == nil && entry != nil && !entry.IsDir() {
			removed++
		}
		return nil
	})
	for _, entry := range entries {
		if err := os.RemoveAll(filepath.Join(absolute, entry.Name())); err != nil {
			return removed, fmt.Errorf("remove cache entry: %w", err)
		}
	}
	return removed, nil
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

// websiteSettingsRender 是站点能力渲染到 Nginx 配置的中间结果。
type websiteSettingsRender struct {
	// Prelude 是写在 server 块之外的 http 上下文指令：proxy_cache_path 与 WebSocket 用的 map。
	Prelude string
	// Server 是 server 块内、location 之外的指令，按缓存、压缩、访问控制、认证的顺序排列。
	Server []string
	// Location 是每个代理 location 内的附加指令。
	Location []string
	// StaticPattern 非空时生成一个按扩展名匹配的静态资源 location；StaticExpires 是其 expires 值。
	StaticPattern string
	StaticExpires string
}

// renderWebsiteSettings 把站点能力渲染为 Nginx 指令；调用前必须已通过 validateWebsiteSettings。
// 关闭的能力不产生任何指令，因此默认设置渲染出的配置与未启用该分区时完全一致。
func renderWebsiteSettings(website types.Website) websiteSettingsRender {
	settings := website.Settings
	result := websiteSettingsRender{}
	var prelude strings.Builder

	if cache := settings.Cache; cache.Enabled {
		zone := WebsiteCacheZone(website.Domain)
		key := valueOrDefault(cache.Key, types.WebsiteCacheDefaultKey)
		prelude.WriteString(fmt.Sprintf("proxy_cache_path %s levels=1:2 keys_zone=%s:%s max_size=%s inactive=%s use_temp_path=off;\n",
			WebsiteCachePath(cache, website.Domain), zone,
			valueOrDefault(cache.ZoneSize, types.WebsiteCacheDefaultZoneSize),
			valueOrDefault(cache.MaxSize, types.WebsiteCacheDefaultMaxSize),
			valueOrDefault(cache.Inactive, types.WebsiteCacheDefaultInactive)))
		result.Server = append(result.Server, "proxy_cache "+zone+";", "proxy_cache_key "+key+";")
		if len(cache.IgnoreHeaders) > 0 {
			result.Server = append(result.Server, "proxy_ignore_headers "+strings.Join(cache.IgnoreHeaders, " ")+";")
		}
		// 未设置缓存时长时不写 proxy_cache_valid：只有上游用 Cache-Control/Expires
		// 明确允许缓存的响应才会被缓存，登录态和个性化内容不会意外落盘。
		if valid := strings.TrimSpace(cache.Valid); valid != "" {
			result.Server = append(result.Server, "proxy_cache_valid 200 301 302 "+valid+";")
		}
		result.Server = append(result.Server, "add_header X-Cache-Status $upstream_cache_status;")
		if len(cache.StaticExtensions) > 0 {
			result.StaticPattern = strings.Join(cache.StaticExtensions, "|")
			result.StaticExpires = valueOrDefault(cache.StaticExpires, types.WebsiteCacheDefaultStaticExpires)
		}
	}

	if gzip := settings.Gzip; gzip.Enabled {
		level := gzip.Level
		if level == 0 {
			level = types.WebsiteGzipDefaultLevel
		}
		result.Server = append(result.Server,
			"gzip on;",
			"gzip_vary on;",
			// 反向代理的响应必须显式允许压缩：gzip_proxied 默认 off，代理响应不会被压缩。
			"gzip_proxied any;",
			"gzip_comp_level "+strconv.Itoa(level)+";",
			"gzip_min_length "+valueOrDefault(gzip.MinLength, types.WebsiteGzipDefaultMinLength)+";",
			"gzip_types "+strings.Join(websiteGzipTypes(gzip.Types), " ")+";",
		)
	}

	// 黑名单先于白名单渲染：Nginx 按出现顺序匹配，同时出现在两个列表中的地址仍被拒绝。
	for _, entry := range settings.Access.Deny {
		result.Server = append(result.Server, "deny "+entry+";")
	}
	for _, entry := range settings.Access.Allow {
		result.Server = append(result.Server, "allow "+entry+";")
	}
	if len(settings.Access.Allow) > 0 {
		result.Server = append(result.Server, "deny all;")
	}

	if auth := settings.Auth; auth.Enabled {
		file := strings.TrimSpace(auth.FilePath)
		if file == "" {
			// 目录未知时（Agent 节点的配置预览）退回文件名，Nginx 按 prefix 解析相对路径。
			file = WebsiteAuthFileName(website.Domain)
		}
		result.Server = append(result.Server,
			`auth_basic "`+valueOrDefault(auth.Realm, types.WebsiteAuthDefaultRealm)+`";`,
			"auth_basic_user_file "+file+";",
		)
	}

	if webSocket := settings.WebSocket; webSocket.Enabled {
		// map 的目标变量在定义处和引用处都必须带 $ 前缀：缺了 $ 时 nginx -t
		// 以 invalid variable name 失败。变量名本身只含字母、数字和下划线，
		// 见 websiteDirectiveName。
		variable := "$" + WebsiteWebSocketVar(website.Domain)
		// map 在 http 上下文定义：普通请求的 Upgrade 头为空时 Connection 取 close，
		// 不会破坏上游的 keepalive；只有带升级头的请求才切换为 upgrade。
		if prelude.Len() > 0 {
			prelude.WriteString("\n")
		}
		prelude.WriteString("map $http_upgrade " + variable + " {\n    default upgrade;\n    ''      close;\n}\n")
		readTimeout := webSocket.ReadTimeout
		if readTimeout == 0 {
			readTimeout = types.WebsiteWebSocketDefaultTimeout
		}
		sendTimeout := webSocket.SendTimeout
		if sendTimeout == 0 {
			sendTimeout = types.WebsiteWebSocketDefaultTimeout
		}
		result.Location = append(result.Location,
			"proxy_http_version 1.1;",
			"proxy_set_header Upgrade $http_upgrade;",
			"proxy_set_header Connection "+variable+";",
			"proxy_read_timeout "+strconv.Itoa(readTimeout)+"s;",
			"proxy_send_timeout "+strconv.Itoa(sendTimeout)+"s;",
		)
	}

	if prelude.Len() > 0 {
		// server 块与 http 上下文指令之间空一行，与文件内其余分块保持一致。
		prelude.WriteString("\n")
		result.Prelude = prelude.String()
	}
	return result
}

// websiteGzipTypes 返回参与压缩的 MIME 类型：去掉 text/html（Nginx 始终压缩该类型，
// 重复声明会触发 nginx -t 告警）与重复项；列表为空时使用默认类型。
func websiteGzipTypes(values []string) []string {
	result := make([]string, 0, len(values))
	seen := map[string]bool{}
	for _, value := range values {
		value = strings.TrimSpace(strings.ToLower(value))
		if value == "" || value == "text/html" || seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	if len(result) == 0 {
		return types.WebsiteGzipDefaultTypes()
	}
	return result
}

// valueOrDefault 返回去掉首尾空白后的取值；为空时使用默认值。
func valueOrDefault(value, fallback string) string {
	if trimmed := strings.TrimSpace(value); trimmed != "" {
		return trimmed
	}
	return fallback
}
