package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"host-hive/pkg/types"
)

type AgentEnrollment struct {
	ID              string    `gorm:"primaryKey;size:64"`
	TokenHash       string    `gorm:"uniqueIndex;not null"`
	Mode            string    `gorm:"not null;default:'single'"`
	CreatedAt       time.Time `gorm:"not null;default:CURRENT_TIMESTAMP"`
	ExpiresAt       time.Time `gorm:"index;not null"`
	UsedAt          *time.Time
	RevokedAt       *time.Time
	RequireApproval bool `gorm:"not null;default:false"`
}

type AgentCredential struct {
	NodeID    string `gorm:"primaryKey;size:64"`
	TokenHash string `gorm:"uniqueIndex;not null"`
	RevokedAt *time.Time
}

func hashAgentToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// EnrollmentID 返回令牌对应的持久化 ID，控制台可据此引用令牌而不暴露明文。
func EnrollmentID(token string) string { return hashAgentToken(token) }

var ErrInvalidAgentToken = errors.New("invalid agent token")

func (s *Store) CreateEnrollment(ctx context.Context, token, mode string, expires time.Time) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Create(&AgentEnrollment{ID: hashAgentToken(token), TokenHash: hashAgentToken(token), Mode: mode, CreatedAt: now, ExpiresAt: expires}).Error
}

// CreateApprovalEnrollment creates a credential whose first node must be approved in the console.
func (s *Store) CreateApprovalEnrollment(ctx context.Context, token, mode string, expires time.Time) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Create(&AgentEnrollment{ID: hashAgentToken(token), TokenHash: hashAgentToken(token), Mode: mode, CreatedAt: now, ExpiresAt: expires, RequireApproval: true}).Error
}

// EnrollAgent 校验注册令牌并签发节点凭据；单次令牌在事务内标记已用，节点和凭据同时创建。
func (s *Store) EnrollAgent(ctx context.Context, token string, node types.Node) (string, string, error) {
	credential, err := randomCredential(64)
	if err != nil {
		return "", "", err
	}
	nodeID, err := randomCredential(32)
	if err != nil {
		return "", "", err
	}
	node.ID = "agent_" + nodeID
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var enrollment AgentEnrollment
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ? AND revoked_at IS NULL AND expires_at > ? AND (mode = ? OR used_at IS NULL)", hashAgentToken(token), time.Now().UTC(), types.AgentEnrollmentModeBatch).Take(&enrollment).Error; err != nil {
			return ErrInvalidAgentToken
		}
		node.ConnectionType = types.NodeConnectionAgent
		if enrollment.RequireApproval {
			node.Status = types.NodeStatusPending
			if err := savePendingNodeTx(ctx, tx, node); err != nil {
				return err
			}
		} else {
			node.Status = types.NodeStatusOnline
			if err := saveNodeTx(ctx, tx, node); err != nil {
				return err
			}
		}
		if err := tx.Create(&AgentCredential{NodeID: node.ID, TokenHash: hashAgentToken(credential)}).Error; err != nil {
			return err
		}
		if enrollment.Mode != types.AgentEnrollmentModeBatch {
			now := time.Now().UTC()
			if err := tx.Model(&enrollment).Update("used_at", now).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return node.ID, credential, nil
}

type EnrollmentInfo struct {
	ID        string     `json:"id"`
	Mode      string     `json:"mode"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt time.Time  `json:"expires_at"`
	UsedAt    *time.Time `json:"used_at,omitempty"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func (s *Store) ListEnrollments(ctx context.Context) ([]EnrollmentInfo, error) {
	var rows []AgentEnrollment
	if err := s.db.WithContext(ctx).Order("created_at DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]EnrollmentInfo, 0, len(rows))
	for _, row := range rows {
		out = append(out, EnrollmentInfo{ID: row.ID, Mode: row.Mode, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, UsedAt: row.UsedAt, RevokedAt: row.RevokedAt})
	}
	return out, nil
}

func (s *Store) RevokeEnrollment(ctx context.Context, id string) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Model(&AgentEnrollment{}).Where("id = ? AND revoked_at IS NULL", id).Update("revoked_at", now).Error
}

// AgentNode 解析 Agent 凭据；已撤销凭据、待审批或已禁用的节点都视为无效。
func (s *Store) AgentNode(ctx context.Context, token string) (string, error) {
	var credential AgentCredential
	err := s.db.WithContext(ctx).Where("token_hash = ? AND revoked_at IS NULL", hashAgentToken(token)).Take(&credential).Error
	if err != nil {
		return "", ErrInvalidAgentToken
	}
	var node Node
	if err := s.db.WithContext(ctx).Select("status").Where("id = ?", credential.NodeID).Take(&node).Error; err != nil || node.Status == types.NodeStatusPending || node.Status == types.NodeStatusDisabled {
		return "", ErrInvalidAgentToken
	}
	return credential.NodeID, nil
}

type PendingNodeInfo struct {
	types.Node
	FirstSeenAt string `json:"first_seen_at,omitempty"`
}

func (s *Store) ListPendingNodes(ctx context.Context) ([]PendingNodeInfo, error) {
	var rows []Node
	if err := s.db.WithContext(ctx).Where("connection_type = ? AND status = ?", types.NodeConnectionAgent, types.NodeStatusPending).Order("created_at ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]PendingNodeInfo, 0, len(rows))
	for _, row := range rows {
		node := row.toTypes()
		out = append(out, PendingNodeInfo{Node: node, FirstSeenAt: row.CreatedAt.UTC().Format(time.RFC3339)})
	}
	return out, nil
}

// ApprovePendingNode 把待审批节点置为 offline，等待下一次心跳再转为 online。
func (s *Store) ApprovePendingNode(ctx context.Context, id string) error {
	result := s.db.WithContext(ctx).Model(&Node{}).Where("id = ? AND connection_type = ? AND status = ?", id, types.NodeConnectionAgent, types.NodeStatusPending).Update("status", types.NodeStatusOffline)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return ErrNodeNotFound
	}
	return nil
}

func (s *Store) RejectPendingNode(ctx context.Context, id string) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Where("id = ? AND connection_type = ? AND status = ?", id, types.NodeConnectionAgent, types.NodeStatusPending).Delete(&Node{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return ErrNodeNotFound
		}
		return tx.Model(&AgentCredential{}).Where("node_id = ?", id).Update("revoked_at", time.Now().UTC()).Error
	})
}

func (s *Store) RevokeAgent(ctx context.Context, nodeID string) error {
	now := time.Now().UTC()
	return s.db.WithContext(ctx).Model(&AgentCredential{}).Where("node_id = ? AND revoked_at IS NULL", nodeID).Update("revoked_at", now).Error
}

// SaveAgentNode 保存心跳上报；已禁用的节点不能通过心跳自行恢复。
func (s *Store) SaveAgentNode(ctx context.Context, node types.Node) error {
	node.ConnectionType = types.NodeConnectionAgent
	node.Status = types.NodeStatusOnline
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing Node
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("status").Where("id = ?", node.ID).Take(&existing).Error
		if err == nil && existing.Status == types.NodeStatusDisabled {
			return ErrNodeInactive
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return saveNodeTx(ctx, tx, node)
	})
}

// savePendingNodeTx 只保存待审批节点的基本信息，审批通过后由心跳补齐指标。
func savePendingNodeTx(ctx context.Context, tx *gorm.DB, node types.Node) error {
	now := Timestamp{Time: time.Now().UTC()}
	record := Node{ID: node.ID, Name: node.Name, Hostname: node.Hostname, IP: node.IP, ConnectionType: types.NodeConnectionAgent, Status: types.NodeStatusPending, OS: node.OS, Arch: node.Arch, Capabilities: nonNilStrings(node.Capabilities), CreatedAt: now, UpdatedAt: now}
	return tx.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "id"}}, DoUpdates: clause.AssignmentColumns([]string{"name", "hostname", "ip", "os", "arch", "capabilities", "updated_at"})}).Create(&record).Error
}
