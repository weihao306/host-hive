package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"time"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const credentialAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrAuthNotInitialized = errors.New("authentication is not initialized; start the server first")
)

type AuthCredential struct {
	ID           uint   `gorm:"primaryKey"`
	Username     string `gorm:"uniqueIndex;not null"`
	PasswordHash string `gorm:"not null"`
	UpdatedAt    time.Time
}

type AuthSession struct {
	ID        string    `gorm:"primaryKey;size:64"`
	ExpiresAt time.Time `gorm:"index;not null"`
}

// InitializeAuth creates the first administrator atomically and returns its
// one-time plaintext credentials only to the caller that created it.
func (s *Store) InitializeAuth(ctx context.Context) (string, string, bool, error) {
	username, err := randomCredential(8)
	if err != nil {
		return "", "", false, err
	}
	password, err := randomCredential(16)
	if err != nil {
		return "", "", false, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", "", false, fmt.Errorf("hash initial password: %w", err)
	}
	created := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var count int64
		if err := tx.Model(&AuthCredential{}).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return nil
		}
		if err := tx.Create(&AuthCredential{Username: username, PasswordHash: string(hash)}).Error; err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return "", "", false, fmt.Errorf("initialize authentication: %w", err)
	}
	if !created {
		return "", "", false, nil
	}
	return username, password, true, nil
}

// randomCredential 使用 crypto/rand 从字母数字表生成指定长度的凭据。
func randomCredential(length int) (string, error) {
	result := make([]byte, length)
	for i := range result {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(credentialAlphabet))))
		if err != nil {
			return "", fmt.Errorf("generate credential: %w", err)
		}
		result[i] = credentialAlphabet[n.Int64()]
	}
	return string(result), nil
}

func (s *Store) Authenticate(ctx context.Context, username, password string) error {
	var credential AuthCredential
	if err := s.db.WithContext(ctx).Where("username = ?", username).Take(&credential).Error; err != nil {
		return ErrInvalidCredentials
	}
	if bcrypt.CompareHashAndPassword([]byte(credential.PasswordHash), []byte(password)) != nil {
		return ErrInvalidCredentials
	}
	return nil
}

// ChangeAuth 更新唯一管理员账号，并删除所有会话，强制使用新凭据重新登录。
func (s *Store) ChangeAuth(ctx context.Context, username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&AuthCredential{}).Where("id = (SELECT id FROM auth_credentials LIMIT 1)").Updates(map[string]any{"username": username, "password_hash": string(hash), "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		return tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&AuthSession{}).Error
	})
}

// ResetAuth 重新生成管理员凭据并注销所有会话；仅用于命令行找回访问权限。
func (s *Store) ResetAuth(ctx context.Context) (string, string, error) {
	username, err := randomCredential(8)
	if err != nil {
		return "", "", err
	}
	password, err := randomCredential(16)
	if err != nil {
		return "", "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", "", fmt.Errorf("hash password: %w", err)
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var credential AuthCredential
		if err := tx.Limit(1).Find(&credential).Error; err != nil {
			return err
		}
		if credential.ID == 0 {
			return ErrAuthNotInitialized
		}
		if err := tx.Model(&credential).Updates(map[string]any{"username": username, "password_hash": string(hash), "updated_at": time.Now()}).Error; err != nil {
			return err
		}
		return tx.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&AuthSession{}).Error
	})
	if err != nil {
		if errors.Is(err, ErrAuthNotInitialized) {
			return "", "", err
		}
		return "", "", fmt.Errorf("reset authentication: %w", err)
	}
	return username, password, nil
}

func (s *Store) CreateSession(ctx context.Context, id string, expires time.Time) error {
	return s.db.WithContext(ctx).Create(&AuthSession{ID: id, ExpiresAt: expires}).Error
}

func (s *Store) ValidSession(ctx context.Context, id string) bool {
	var session AuthSession
	return s.db.WithContext(ctx).Where("id = ? AND expires_at > ?", id, time.Now()).Take(&session).Error == nil
}

// SessionUsername 在查询时校验会话有效期，过期会话不会返回用户名。
func (s *Store) SessionUsername(ctx context.Context, id string) (string, bool) {
	var credential AuthCredential
	err := s.db.WithContext(ctx).Table("auth_credentials").Select("auth_credentials.username").Joins("JOIN auth_sessions ON auth_sessions.id = ? AND auth_sessions.expires_at > ?", id, time.Now()).Take(&credential).Error
	return credential.Username, err == nil
}

func (s *Store) DeleteSession(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Delete(&AuthSession{}, "id = ?", id).Error
}
