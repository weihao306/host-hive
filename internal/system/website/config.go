//go:build linux

package website

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"host-hive/pkg/types"
)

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
