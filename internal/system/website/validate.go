//go:build linux

package website

import (
	"errors"
	"fmt"
	"net"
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
