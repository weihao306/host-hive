//go:build linux

package website

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"host-hive/internal/platform/commandutil"
	"host-hive/pkg/types"
)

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
		return commandutil.Error("nginx reload failed", err, output)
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
