//go:build linux

// 本文件拥有站点缓存目录的运行时操作：读取 Nginx prefix、确保缓存父目录存在、
// 以及清空站点缓存目录。目录名的派生见 website_names.go。
package website

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"host-hive/internal/system/nginx"
	"host-hive/pkg/types"
)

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
