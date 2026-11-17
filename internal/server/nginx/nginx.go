package nginx

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/storage"
	nginxops "host-hive/internal/system/nginx"
	"host-hive/pkg/types"
)

type nginxInstallRequest struct {
	Method    string `json:"method"`
	Confirmed bool   `json:"confirmed"`
} // @name server.nginxInstallRequest

// InstallNginx runs an explicitly confirmed package-manager install on the local host only.
//
// @Summary 安装 Nginx
// @Description 在 RedHat 系系统上通过 dnf/yum 安装 Nginx。本机节点（id 为 local）同步执行，
// @Description 仅接受来自本机回环地址的请求，安装需要 root 或免密 sudo，Host Hive 不会主动启动服务；
// @Description Agent 节点只创建异步安装任务并返回 202，由 Agent 以 root 拉取执行。
// @Description method 目前只支持 package_manager，且必须显式确认。需要管理员会话。
// @Tags Nginx
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body nginxInstallRequest true "安装方式与确认"
// @Success 200 {object} nginxOperationResponse "本机安装成功，Host Hive 未主动启用或启动服务"
// @Success 202 {object} taskAcceptedResponse "Agent 节点已创建安装任务，由 Agent 异步执行"
// @Failure 400 {object} apiError "请求体格式错误、未确认或安装方式非法"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "本机操作仅允许通过本机回环地址访问控制台"
// @Failure 404 {object} apiError "Agent 节点不存在或不可用"
// @Failure 409 {object} apiError "Nginx 已安装，或已有未完成的安装任务"
// @Failure 422 {object} apiError "当前系统不支持包管理器安装"
// @Failure 500 {object} apiError "安装或读取本机状态失败"
// @Router /api/nodes/{id}/nginx/install [post]
func (s *Handler) InstallNginx(c *gin.Context) {
	if c.Param("id") != localNodeID {
		// 远程节点只创建任务，由 Agent 拉取执行；本机节点在下方直接安装。
		s.QueueAgentNginxInstall(c)
		return
	}
	if !httpguard.Loopback(c.Request.RemoteAddr) {
		c.JSON(http.StatusForbidden, gin.H{"error": "Nginx 安装仅允许通过本机回环地址访问控制台"})
		return
	}

	var request nginxInstallRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if !request.Confirmed {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请先确认安装操作"})
		return
	}
	if request.Method != types.NginxInstallMethodPackageManager {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "此安装方式暂未开放"})
		return
	}

	s.nginxInstall.Lock()
	defer s.nginxInstall.Unlock()

	// Refresh before checking capability and installation state to avoid acting on a stale snapshot.
	if err := s.refreshNode(c.Request.Context()); err != nil {
		s.logger.Error("refresh local node before Nginx install", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
		return
	}
	node, err := s.store.GetNode(c.Request.Context(), localNodeID)
	if err != nil {
		s.logger.Error("read local node before Nginx install", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
		return
	}
	if node.Nginx.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "Nginx 已安装"})
		return
	}
	if !slices.Contains(node.Nginx.InstallMethods, request.Method) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "当前系统不支持包管理器安装"})
		return
	}

	install := s.Install
	if install == nil {
		install = nginxops.InstallNginx
	}
	if err := install(c.Request.Context(), request.Method); err != nil {
		s.logger.Warn("Nginx package installation failed", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("安装失败：%v", err)})
		return
	}

	if err := s.refreshNode(c.Request.Context()); err != nil {
		s.logger.Error("refresh local node after Nginx install", "error", err)
		c.JSON(http.StatusOK, gin.H{
			"message": "安装命令已成功执行，但无法刷新本机状态，请重新加载页面确认。Host Hive 未主动启动服务。",
			"nginx":   types.Nginx{Installed: true, InstallMethods: node.Nginx.InstallMethods},
		})
		return
	}
	node, err = s.store.GetNode(c.Request.Context(), localNodeID)
	if err != nil {
		s.logger.Error("read local node after Nginx install", "error", err)
		c.JSON(http.StatusOK, gin.H{"message": "安装命令已成功执行，请重新加载页面确认 Nginx 状态。Host Hive 未主动启动服务。"})
		return
	}
	message := "Nginx 安装命令已成功执行，但未检测到 nginx 可执行文件，请检查 PATH。Host Hive 未主动启动服务。"
	if node.Nginx.Installed {
		message = "Nginx 安装完成。Host Hive 未主动启用或启动服务。"
	}
	c.JSON(http.StatusOK, gin.H{"message": message, "nginx": node.Nginx})
}

// QueueAgentNginxInstall 为 Agent 节点排队异步安装任务；路由和文档见 InstallNginx。
func (s *Handler) QueueAgentNginxInstall(c *gin.Context) {
	var request nginxInstallRequest
	if c.ShouldBindJSON(&request) != nil || !request.Confirmed || request.Method != types.NginxInstallMethodPackageManager {
		c.JSON(http.StatusBadRequest, gin.H{"error": "确认安装并选择 package_manager 是必需的"})
		return
	}
	task, err := s.store.CreateNginxInstallTask(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 节点不存在或不可用"})
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": "节点已安装 Nginx、不支持该方式或已有未完成任务"})
		return
	}
	if err != nil {
		s.logger.Error("queue agent Nginx install", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建安装任务"})
		return
	}
	s.notifyTask(task)
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

// GetAgentNginxInstall 返回节点最近一次 Nginx 安装任务的状态。
//
// @Summary 查询 Nginx 安装任务状态
// @Description 返回节点最近一次 Nginx 安装任务；本机节点由控制中心直接执行，返回的是已结束的任务记录。
// @Description 没有任何安装任务时返回 404。需要管理员会话。
// @Tags Nginx
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} storage.AgentTask "最近一次安装任务"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "没有安装任务"
// @Failure 500 {object} apiError "无法读取安装任务"
// @Router /api/nodes/{id}/nginx/install [get]
func (s *Handler) GetAgentNginxInstall(c *gin.Context) {
	task, err := s.store.LatestAgentTask(c.Request.Context(), c.Param("id"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有安装任务"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取安装任务"})
		return
	}
	c.JSON(http.StatusOK, task)
}

// nginxServiceOp 描述一个 Nginx 服务操作：本机节点同步执行，Agent 节点排队同名固定任务。
type nginxServiceOp struct {
	taskType       string // 固定任务类型，如 nginx.stop
	confirmError   string // 未确认时的错误提示
	conflictError  string // Agent 节点任务冲突时的错误提示
	successMessage string
	failurePrefix  string
}

// StartNginx starts Nginx now and enables its systemd unit at boot.
//
// @Summary 启动 Nginx
// @Description 通过 systemd 启动 Nginx 并设置开机自启。本机节点同步执行且仅接受回环请求；
// @Description Agent 节点排队固定任务 nginx.start 并返回 202。必须显式确认。需要管理员会话。
// @Tags Nginx
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body nginxConfirmedRequest true "确认执行"
// @Success 200 {object} nginxOperationResponse "本机启动成功"
// @Success 202 {object} taskAcceptedResponse "Agent 节点已创建服务任务"
// @Failure 400 {object} apiError "请求体格式错误或未确认"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "本机操作仅允许通过本机回环地址访问控制台"
// @Failure 404 {object} apiError "Agent 节点不存在或不可用"
// @Failure 409 {object} apiError "Nginx 未安装或已有未完成任务"
// @Failure 422 {object} apiError "请先安装 Nginx"
// @Failure 500 {object} apiError "启动失败或无法读取本机状态"
// @Router /api/nodes/{id}/nginx/start [post]
func (s *Handler) StartNginx(c *gin.Context) {
	s.operateNginxService(c, nginxServiceOp{
		taskType:       "nginx.start",
		confirmError:   "请先确认启动并设置开机自启",
		conflictError:  "Nginx 未安装或已有未完成任务",
		successMessage: "Nginx 已启动并设置为开机自启",
		failurePrefix:  "启动 Nginx 失败",
	})
}

// StopNginx 停止 Nginx 服务，保留开机自启设置。
//
// @Summary 停止 Nginx
// @Description 通过 systemd 停止 Nginx 服务，保留开机自启设置。本机节点同步执行且仅接受回环请求；
// @Description Agent 节点排队固定任务 nginx.stop 并返回 202。必须显式确认。需要管理员会话。
// @Tags Nginx
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body nginxConfirmedRequest true "确认执行"
// @Success 200 {object} nginxOperationResponse "本机已停止"
// @Success 202 {object} taskAcceptedResponse "Agent 节点已创建服务任务"
// @Failure 400 {object} apiError "请求体格式错误或未确认"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "本机操作仅允许通过本机回环地址访问控制台"
// @Failure 404 {object} apiError "Agent 节点不存在或不可用"
// @Failure 409 {object} apiError "Nginx 未安装或已有未完成任务"
// @Failure 422 {object} apiError "请先安装 Nginx"
// @Failure 500 {object} apiError "停止失败或无法读取本机状态"
// @Router /api/nodes/{id}/nginx/stop [post]
func (s *Handler) StopNginx(c *gin.Context) {
	s.operateNginxService(c, nginxServiceOp{
		taskType:       "nginx.stop",
		confirmError:   "请先确认停止 Nginx",
		conflictError:  "Nginx 未安装或已有未完成任务",
		successMessage: "Nginx 已停止",
		failurePrefix:  "停止 Nginx 失败",
	})
}

// RestartNginx 重启 Nginx 服务。
//
// @Summary 重启 Nginx
// @Description 通过 systemd 重启 Nginx 服务。本机节点同步执行且仅接受回环请求；
// @Description Agent 节点排队固定任务 nginx.restart 并返回 202。必须显式确认。需要管理员会话。
// @Tags Nginx
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body nginxConfirmedRequest true "确认执行"
// @Success 200 {object} nginxOperationResponse "本机已重启"
// @Success 202 {object} taskAcceptedResponse "Agent 节点已创建服务任务"
// @Failure 400 {object} apiError "请求体格式错误或未确认"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "本机操作仅允许通过本机回环地址访问控制台"
// @Failure 404 {object} apiError "Agent 节点不存在或不可用"
// @Failure 409 {object} apiError "Nginx 未安装或已有未完成任务"
// @Failure 422 {object} apiError "请先安装 Nginx"
// @Failure 500 {object} apiError "重启失败或无法读取本机状态"
// @Router /api/nodes/{id}/nginx/restart [post]
func (s *Handler) RestartNginx(c *gin.Context) {
	s.operateNginxService(c, nginxServiceOp{
		taskType:       "nginx.restart",
		confirmError:   "请先确认重启 Nginx",
		conflictError:  "Nginx 未安装或已有未完成任务",
		successMessage: "Nginx 已重启",
		failurePrefix:  "重启 Nginx 失败",
	})
}

// ReloadNginx 重载 Nginx 配置，不中断服务。
//
// @Summary 重载 Nginx 配置
// @Description 通过 systemd 重载 Nginx 配置，不中断已有连接。本机节点同步执行且仅接受回环请求；
// @Description Agent 节点排队固定任务 nginx.reload 并返回 202。必须显式确认。需要管理员会话。
// @Tags Nginx
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body nginxConfirmedRequest true "确认执行"
// @Success 200 {object} nginxOperationResponse "本机配置已重载"
// @Success 202 {object} taskAcceptedResponse "Agent 节点已创建服务任务"
// @Failure 400 {object} apiError "请求体格式错误或未确认"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "本机操作仅允许通过本机回环地址访问控制台"
// @Failure 404 {object} apiError "Agent 节点不存在或不可用"
// @Failure 409 {object} apiError "Nginx 未安装或已有未完成任务"
// @Failure 422 {object} apiError "请先安装 Nginx"
// @Failure 500 {object} apiError "重载失败或无法读取本机状态"
// @Router /api/nodes/{id}/nginx/reload [post]
func (s *Handler) ReloadNginx(c *gin.Context) {
	s.operateNginxService(c, nginxServiceOp{
		taskType:       "nginx.reload",
		confirmError:   "请先确认重载 Nginx 配置",
		conflictError:  "Nginx 未安装或已有未完成任务",
		successMessage: "Nginx 配置已重载",
		failurePrefix:  "重载 Nginx 失败",
	})
}

// UninstallNginx 通过包管理器卸载 Nginx，软件包脚本会同时停止服务并取消开机自启。
//
// @Summary 卸载 Nginx
// @Description 在 RedHat 系系统上通过 dnf/yum 卸载 Nginx 软件包，软件包脚本会同时停止服务并取消开机自启。
// @Description 本机节点同步执行且仅接受回环请求；Agent 节点排队固定任务 nginx.uninstall 并返回 202。
// @Description 卸载后站点配置文件保留在磁盘上。必须显式确认。需要管理员会话。
// @Tags Nginx
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body nginxConfirmedRequest true "确认执行"
// @Success 200 {object} nginxOperationResponse "本机已卸载"
// @Success 202 {object} taskAcceptedResponse "Agent 节点已创建服务任务"
// @Failure 400 {object} apiError "请求体格式错误或未确认"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 403 {object} apiError "本机操作仅允许通过本机回环地址访问控制台"
// @Failure 404 {object} apiError "Agent 节点不存在或不可用"
// @Failure 409 {object} apiError "Nginx 未安装或已有未完成任务"
// @Failure 422 {object} apiError "请先安装 Nginx，或当前系统不支持包管理器卸载"
// @Failure 500 {object} apiError "卸载失败或无法读取本机状态"
// @Router /api/nodes/{id}/nginx/uninstall [post]
func (s *Handler) UninstallNginx(c *gin.Context) {
	s.operateNginxService(c, nginxServiceOp{
		taskType:       "nginx.uninstall",
		confirmError:   "请先确认卸载 Nginx",
		conflictError:  "Nginx 未安装、系统不支持包管理器卸载或已有未完成任务",
		successMessage: "Nginx 已卸载",
		failurePrefix:  "卸载 Nginx 失败",
	})
}

// runLocalNginxService 在本机执行 Nginx 服务操作；operation 为固定任务类型。
func runLocalNginxService(ctx context.Context, operation string) error {
	switch operation {
	case "nginx.start":
		return nginxops.StartNginx(ctx)
	case "nginx.stop":
		return nginxops.StopNginx(ctx)
	case "nginx.restart":
		return nginxops.RestartNginx(ctx)
	case "nginx.reload":
		return nginxops.ReloadNginx(ctx)
	case "nginx.uninstall":
		return nginxops.UninstallNginx(ctx)
	}
	return fmt.Errorf("unsupported Nginx service operation %q", operation)
}

func (s *Handler) operateNginxService(c *gin.Context, op nginxServiceOp) {
	var request struct {
		Confirmed bool `json:"confirmed"`
	}
	if c.ShouldBindJSON(&request) != nil || !request.Confirmed {
		c.JSON(http.StatusBadRequest, gin.H{"error": op.confirmError})
		return
	}
	if c.Param("id") == localNodeID {
		if !httpguard.Loopback(c.Request.RemoteAddr) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Nginx 服务操作仅允许通过本机回环地址访问控制台"})
			return
		}
		s.nginxService.Lock()
		defer s.nginxService.Unlock()
		if err := s.refreshNode(c.Request.Context()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
			return
		}
		node, err := s.store.GetNode(c.Request.Context(), localNodeID)
		if err != nil || !node.Nginx.Installed {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
			return
		}
		// 卸载通过包管理器执行，只在支持包管理器的系统上提供。
		if op.taskType == "nginx.uninstall" && !slices.Contains(node.Nginx.InstallMethods, types.NginxInstallMethodPackageManager) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "当前系统不支持包管理器卸载"})
			return
		}
		run := s.Service
		if run == nil {
			run = runLocalNginxService
		}
		if err := run(c.Request.Context(), op.taskType); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("%s：%v", op.failurePrefix, err)})
			return
		}
		if err := s.refreshNode(c.Request.Context()); err != nil {
			c.JSON(http.StatusOK, gin.H{"message": op.successMessage + "，但无法刷新状态，请重新加载页面。", "nginx": node.Nginx})
			return
		}
		node, err = s.store.GetNode(c.Request.Context(), localNodeID)
		if err != nil {
			c.JSON(http.StatusOK, gin.H{"message": op.successMessage + "，请重新加载页面确认状态。"})
			return
		}
		c.JSON(http.StatusOK, gin.H{"message": op.successMessage, "nginx": node.Nginx})
		return
	}
	if c.Param("id") == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	task, err := s.createNginxServiceTask(c.Request.Context(), c.Param("id"), op.taskType)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 节点不存在或不可用"})
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": op.conflictError})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建服务操作任务"})
		return
	}
	s.notifyTask(task)
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

// createNginxServiceTask 按操作类型选择对应的固定任务创建方法。
func (s *Handler) createNginxServiceTask(ctx context.Context, nodeID, taskType string) (storage.AgentTask, error) {
	if taskType == "nginx.start" {
		return s.store.CreateNginxStartTask(ctx, nodeID)
	}
	return s.store.CreateNginxServiceTask(ctx, nodeID, taskType)
}
