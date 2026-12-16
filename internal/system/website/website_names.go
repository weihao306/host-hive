//go:build linux

// 本文件拥有由域名派生的名字与路径：配置文件与认证密码文件的名称、Nginx 标识
// （缓存区名、WebSocket map 变量名）与缓存目录。校验与渲染分别见 validate.go
// 与 render.go。
package website

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"

	"host-hive/pkg/types"
)

// websiteDirectiveNameLen 是站点派生的 http 上下文名字（缓存区、map 变量）中域名部分的最大长度。
const websiteDirectiveNameLen = 24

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
