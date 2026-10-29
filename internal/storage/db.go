package storage

import (
	"errors"
	"fmt"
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

	if err := db.AutoMigrate(&Node{}, &NodeMetric{}, &Website{}, &AuthCredential{}, &AuthSession{}, &AgentEnrollment{}, &AgentCredential{}, &AgentTask{}, &TerminalSession{}); err != nil {
		_ = sqlDB.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if err := restrictDatabasePermissions(path); err != nil {
			_ = sqlDB.Close()
			return nil, err
		}
	}

	return &Store{db: db}, nil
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

// Close 关闭底层数据库连接。
func (s *Store) Close() error {
	sqlDB, err := s.db.DB()
	if err != nil {
		return err
	}
	return sqlDB.Close()
}
