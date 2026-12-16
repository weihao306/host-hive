package storage

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"host-hive/pkg/types"
)

// nginxTaskTypes 是互斥排队的 Nginx 固定任务类型，同一节点同时只允许一个未完成任务。
var nginxTaskTypes = []string{"nginx.install", "nginx.start", "nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall"}

// CreateNginxInstallTask 在事务内复核节点状态和未完成任务，避免重复排队。
func (s *Store) CreateNginxInstallTask(ctx context.Context, nodeID string) (AgentTask, error) {
	return s.createNginxTask(ctx, nodeID, "nginx.install", types.NginxInstallMethodPackageManager, true)
}

func (s *Store) CreateNginxStartTask(ctx context.Context, nodeID string) (AgentTask, error) {
	return s.createNginxTask(ctx, nodeID, "nginx.start", "", false)
}

// CreateNginxServiceTask 创建停止、重启、重载或卸载 Nginx 的固定任务。
func (s *Store) CreateNginxServiceTask(ctx context.Context, nodeID, taskType string) (AgentTask, error) {
	switch taskType {
	case "nginx.stop", "nginx.restart", "nginx.reload", "nginx.uninstall":
	default:
		return AgentTask{}, ErrTaskConflict
	}
	return s.createNginxTask(ctx, nodeID, taskType, "", false)
}

func (s *Store) createNginxTask(ctx context.Context, nodeID, taskType, method string, requireMissing bool) (AgentTask, error) {
	task, err := newAgentTask(AgentTaskParams{NodeID: nodeID, Type: taskType, Method: method})
	if err != nil {
		return AgentTask{}, err
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var node Node
		if err := tx.Where("id = ? AND connection_type = ? AND status NOT IN ?", nodeID, types.NodeConnectionAgent, []string{types.NodeStatusPending, types.NodeStatusDisabled}).Take(&node).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNodeNotFound
			}
			return err
		}
		if requireMissing {
			if node.NginxInstalled || !hasString(node.NginxInstallMethods, types.NginxInstallMethodPackageManager) {
				return ErrTaskConflict
			}
		} else if !node.NginxInstalled {
			return ErrTaskConflict
		}
		// 卸载通过包管理器执行，只在支持包管理器的系统上排队。
		if taskType == "nginx.uninstall" && !hasString(node.NginxInstallMethods, types.NginxInstallMethodPackageManager) {
			return ErrTaskConflict
		}
		var count int64
		if err := tx.Model(&AgentTask{}).Where("node_id = ? AND type IN ? AND status IN ?", nodeID, nginxTaskTypes, []string{"queued", "running"}).Count(&count).Error; err != nil {
			return err
		}
		if count > 0 {
			return ErrTaskConflict
		}
		return tx.Create(&task).Error
	})
	if err != nil {
		return AgentTask{}, err
	}
	return task, err
}

func hasString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}
