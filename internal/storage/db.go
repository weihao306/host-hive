package storage

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Store 封装应用使用的 SQLite 连接。所有持久化操作都通过 GORM 完成，
// 调用方无需关心 SQL 方言或迁移细节。
type Store struct {
	db *gorm.DB
	// databasePath 为文件系统数据库路径（memory/file: DSN时留 leer）；monitoring status uses
	// it to report the history file size, see DatabaseFileSize.
	databasePath string
	// secretKey 用于加密 DNS API 凭据等敏感字段：文件数据库时持久化在
	// <数据库路径>.secret（0600），内存数据库时只在进程内随机生成。
	secretKey []byte
}

// Open 打开（必要时创建）SQLite 数据库，并自动迁移数据表结构。
// 目录不存在时会以仅当前用户可访问的权限创建。
func Open(path string) (*Store, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("database path is empty")
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("create database directory: %w", err)
		}
	}

	dsn := path
	if strings.Contains(dsn, "?") {
		dsn += "&"
	} else {
		dsn += "?"
	}
	// WAL 允许读写并发；busy_timeout 避免采样与 API 查询短暂冲突时立即失败。
	dsn += "_busy_timeout=5000&_foreign_keys=1&_journal_mode=WAL"

	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Warn),
	})
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, fmt.Errorf("get database handle: %w", err)
	}
	if isInMemory(path) {
		// 每个连接都会得到独立的 :memory: 数据库，必须复用同一个连接。
		sqlDB.SetMaxOpenConns(1)
		sqlDB.SetMaxIdleConns(1)
	} else {
		sqlDB.SetMaxOpenConns(4)
		sqlDB.SetMaxIdleConns(4)
	}
	sqlDB.SetConnMaxLifetime(time.Hour)

	if err := db.AutoMigrate(&Node{}, &NodeMetric{}, &Website{}, &AuthCredential{}, &AuthSession{}, &AgentEnrollment{}, &AgentCredential{}, &AgentTask{}, &TerminalSession{}, &SSLCertificate{}, &SSLSetting{}, &SSLDNSCredential{}, &FileSetting{}, &MetricHistory{}, &MetricAggregate{}, &MonitorSetting{}, &AlertEmailSettings{}, &AlertEmail{}, &AlertNotificationLog{}, &FirewallState{}); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	if migrated, err := backfillAlertNotificationLogs(db); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("backfill alert notification logs: %w", err)
	} else if migrated > 0 {
		slog.Info("migrated alert email test logs into the notification log", "rows", migrated)
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := restrictDatabasePermissions(path); err != nil {
			_ = sqlDB.Close()
			return nil, err
		}
	}
	secretKey, err := loadOrCreateSecretKey(path)
	if err != nil {
		_ = sqlDB.Close()
		return nil, err
	}

	recordPath := ""
	if !isInMemory(path) && !strings.HasPrefix(path, "file:") {
		recordPath = path
	}
	return &Store{db: db, databasePath: recordPath, secretKey: secretKey}, nil
}

// DatabaseFileSize returns the on-disk size in bytes of this Store's SQLite file,
// or 0 for :memory: and file: DSNs (内存模式时未统计). Missing file也返回 0: caller must treat it as not counted, never as an error.
func (s *Store) DatabaseFileSize() uint64 {
	if s.databasePath == "" {
		return 0
	}
	info, err := os.Stat(s.databasePath)
	if err != nil || !info.Mode().IsRegular() {
		return 0
	}
	return uint64(info.Size())
}

// loadOrCreateSecretKey 读取（首次运行时创建）敏感字段的加密主密钥。
// 文件数据库的密钥保存在 <数据库路径>.secret，权限与数据库一致（0600）；
// 内存数据库使用进程内随机密钥，进程退出后加密数据即不可恢复。
func loadOrCreateSecretKey(dbPath string) ([]byte, error) {
	if isInMemory(dbPath) || strings.HasPrefix(dbPath, "file:") {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("generate secret key: %w", err)
		}
		return key, nil
	}
	keyPath := dbPath + ".secret"
	if data, err := os.ReadFile(keyPath); err == nil {
		key, err := hex.DecodeString(strings.TrimSpace(string(data)))
		if err == nil && len(key) == 32 {
			return key, nil
		}
		return nil, errors.New("secret key file is corrupted")
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read secret key: %w", err)
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		return nil, fmt.Errorf("write secret key: %w", err)
	}
	if err := os.Chmod(keyPath, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("restrict secret key permissions: %w", err)
	}
	return key, nil
}

// restrictDatabasePermissions limits the database and its SQLite sidecar files
// to the current user. SQLite creates new WAL and shared-memory files with the
// database file's permissions, so future sidecars inherit the same mode.
func restrictDatabasePermissions(path string) error {
	for _, name := range []string{path, path + "-wal", path + "-shm"} {
		if err := os.Chmod(name, 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("restrict database permissions: %w", err)
		}
	}
	return nil
}

func isInMemory(path string) bool {
	return path == ":memory:" || strings.Contains(path, "mode=memory")
}

// retryOnBusy 重试因 SQLite「database is locked」失败的写入。WAL 模式下已经读过数据的事务
// 升级为写事务时，如果另一连接正在写入，busy_timeout 不会生效而是立即返回 busy；
// 本机 SSL 任务在后台协程中写库，与 HTTP 处理器的写入并发时会出现这种冲突，等待后重试即可解除。
func retryOnBusy(fn func() error) error {
	var err error
	for attempt := 0; attempt < 50; attempt++ {
		if err = fn(); err == nil || !strings.Contains(err.Error(), "database is locked") {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
	return err
}

// Close 关闭底层数据库连接。
func (s *Store) Close() error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
