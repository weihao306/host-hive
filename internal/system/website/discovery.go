//go:build linux

package website

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"host-hive/internal/system/nginx"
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

// detectWebsiteConfigDir 解析 nginx -V 找到主配置，再从 include 指令中确认网站配置目录；
// 优先选择名为 conf.d 的目录，没有任何被 include 的目录时返回错误而不是写入无效位置。
func (m WebsiteManager) detectWebsiteConfigDir(ctx context.Context) (string, error) {
	output, err := m.run(ctx, "-V")
	if err != nil {
		return "", fmt.Errorf("read nginx build configuration: %w", err)
	}
	confPath, prefix := nginx.BuildConfig(string(output))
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

// WebsiteLogDir 返回该节点 Nginx 的访问日志目录，从 nginx -V 构建参数解析。
func (m WebsiteManager) WebsiteLogDir(ctx context.Context) (string, error) {
	output, err := m.run(ctx, "-V")
	if err != nil {
		return "", fmt.Errorf("read nginx build configuration: %w", err)
	}
	dir := nginx.LogDir(string(output))
	if dir == "" {
		return "", errors.New("nginx -V 输出中未找到 --http-log-path 或 --error-log-path，无法确定日志目录")
	}
	return dir, nil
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
