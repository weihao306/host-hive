//go:build linux

package website

import (
	"bytes"
	"errors"
	"fmt"
	"path/filepath"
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
