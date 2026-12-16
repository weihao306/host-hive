//go:build linux

package website

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"text/template"

	"host-hive/pkg/types"
)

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
