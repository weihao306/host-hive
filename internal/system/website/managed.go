//go:build linux

package website

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// snapshotManaged 读取配置目录中全部 host-hive-*.conf 及历史共用配置的内容。
func (m WebsiteManager) snapshotManaged(dir string) (map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read nginx config directory: %w", err)
	}
	snapshot := map[string][]byte{}
	for _, entry := range entries {
		if entry.IsDir() || !managedWebsiteConfig(entry.Name()) {
			continue
		}
		content, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			return nil, fmt.Errorf("read existing nginx config: %w", err)
		}
		snapshot[entry.Name()] = content
	}
	return snapshot, nil
}

func managedWebsiteConfig(name string) bool {
	if name == legacyWebsiteConfig {
		return true
	}
	if !strings.HasPrefix(name, websiteConfigPrefix) {
		return false
	}
	return strings.HasSuffix(name, ".conf") || strings.HasSuffix(name, websiteAuthFileSuffix)
}

// writeManaged 写入内容有变化的站点文件，并移除不再需要的托管文件。
func (m WebsiteManager) writeManaged(dir string, desired map[string][]byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read nginx config directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !managedWebsiteConfig(name) {
			continue
		}
		if content, ok := desired[name]; ok {
			if existing, readErr := os.ReadFile(filepath.Join(dir, name)); readErr == nil && string(existing) == string(content) {
				delete(desired, name)
			}
			continue
		}
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			return fmt.Errorf("remove stale nginx config %s: %w", name, err)
		}
	}
	for name, content := range desired {
		if err := m.writeConfig(dir, name, content, websiteFileMode(name)); err != nil {
			return err
		}
	}
	return nil
}

// websiteFileMode 返回托管文件的权限：配置文件保持 0640，认证密码文件放宽到 0644，
// 因为 Nginx worker 进程（通常是 nginx 用户）需要读取它。
func websiteFileMode(name string) os.FileMode {
	if strings.HasSuffix(name, websiteAuthFileSuffix) {
		return 0o644
	}
	return 0o640
}

func (m WebsiteManager) writeConfig(dir, name string, content []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(dir, ".host-hive-site-*.conf")
	if err != nil {
		return fmt.Errorf("create temporary nginx config: %w", err)
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)
	if _, err := temporary.Write(content); err != nil {
		temporary.Close()
		return fmt.Errorf("write nginx config: %w", err)
	}
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return fmt.Errorf("set nginx config permissions: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close nginx config: %w", err)
	}
	if err := os.Rename(temporaryName, filepath.Join(dir, name)); err != nil {
		return fmt.Errorf("activate nginx config: %w", err)
	}
	return nil
}

// restoreManaged 把配置目录恢复到快照状态：删除快照之外的托管文件，重写快照内容。
func (m WebsiteManager) restoreManaged(dir string, snapshot map[string][]byte) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read nginx config directory: %w", err)
	}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !managedWebsiteConfig(name) {
			continue
		}
		if _, ok := snapshot[name]; !ok {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
	for name, content := range snapshot {
		if err := m.writeConfig(dir, name, content, websiteFileMode(name)); err != nil {
			return err
		}
	}
	return nil
}
