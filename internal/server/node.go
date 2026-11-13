package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

const localNodeID = "local"

// Metrics 立即采集本机指标并返回本机节点。
//
// @Summary 刷新并返回本机指标
// @Description 立即触发一次本机采集并持久化，然后以单元素 JSON 数组返回本机节点。
// @Description 采集失败时不更新已有快照，返回 500。需要管理员会话。
// @Tags 节点
// @Produce json
// @Success 200 {array} types.Node "单元素数组，内容为本机节点"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法读取主机数据"
// @Router /api/node/metrics [get]
func (s *Server) Metrics(c *gin.Context) {
	ctx := c.Request.Context()
	if err := s.refreshLocalNode(ctx); err != nil {
		c.JSON(http.StatusInternalServerError, "无法读取主机数据")
		return
	}

	node, err := s.store.GetNode(ctx, localNodeID)
	if err != nil {
		s.logger.Error("read local node from database", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	// The dashboard expects a JSON array of nodes and reads the first item.
	c.JSON(http.StatusOK, []system.Node{node})
}

// ListNodes returns all nodes stored by the control center.
//
// @Summary 获取节点列表
// @Description 返回控制中心持久化的全部节点及各自最近一次指标快照。数据库为空且本机采集可用时，
// @Description 会自动补采一次本机节点。需要管理员会话。
// @Tags 节点
// @Produce json
// @Success 200 {array} types.Node "节点列表，本机节点 ID 固定为 local"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 500 {object} apiError "无法读取节点数据"
// @Router /api/nodes [get]
// @Router /api/node/ [get]
func (s *Server) ListNodes(c *gin.Context) {
	ctx := c.Request.Context()
	nodes, err := s.store.ListNodes(ctx)
	if err != nil {
		s.logger.Error("list nodes", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	// 数据库为空通常意味着首次启动时采集失败，尝试补采本机节点。
	if len(nodes) == 0 {
		if refreshErr := s.refreshLocalNode(ctx); refreshErr != nil {
			s.logger.Warn("local node resample failed", "error", refreshErr)
		} else if nodes, err = s.store.ListNodes(ctx); err != nil {
			s.logger.Error("list nodes after local sample", "error", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
			return
		}
	}

	c.JSON(http.StatusOK, nodes)
}

// GetNode returns a single persisted node by ID.
//
// @Summary 获取节点详情
// @Description 返回指定节点及其最近一次指标快照。本机节点在数据库中缺失时会重新采集一次。
// @Description 需要管理员会话。
// @Tags 节点
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.Node
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取节点数据"
// @Router /api/nodes/{id} [get]
func (s *Server) GetNode(c *gin.Context) {
	ctx := c.Request.Context()
	id := c.Param("id")

	node, err := s.store.GetNode(ctx, id)
	if errors.Is(err, storage.ErrNodeNotFound) && id == localNodeID {
		// 本机节点缺失时重新采集一次，避免数据库首次写入失败导致页面不可用。
		if refreshErr := s.refreshLocalNode(ctx); refreshErr == nil {
			node, err = s.store.GetNode(ctx, id)
		}
	}
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("get node", "id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return
	}

	c.JSON(http.StatusOK, node)
}

// SetNodeStatus 停用或启用 Agent 节点。
//
// @Summary 停用/启用节点
// @Description 停用远程节点后拒绝其后续 Agent 上报，并结束该节点的全部终端会话；重新启用后恢复接收。
// @Description 本机节点不受该接口影响。需要管理员会话。
// @Tags 节点
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body nodeStatusRequest true "目标状态"
// @Success 200 {object} apiStatus "status 为 disabled 或 enabled"
// @Failure 400 {object} apiError "请求体格式错误或无法修改节点状态"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/status [put]
func (s *Server) SetNodeStatus(c *gin.Context) {
	var request struct {
		Disabled bool `json:"disabled"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid node status"})
		return
	}
	if err := s.store.SetNodeDisabled(c.Request.Context(), c.Param("id"), request.Disabled); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "无法修改节点状态"})
		return
	}
	if request.Disabled {
		s.closeNodeTerminal(c.Param("id"), "node_disabled")
		s.closeNodeFiles(c.Param("id"))
	}
	c.JSON(http.StatusOK, gin.H{"status": map[bool]string{true: "disabled", false: "enabled"}[request.Disabled]})
}

// DeleteNode 删除远程节点及其指标快照并撤销节点凭证。
//
// @Summary 删除节点
// @Description 删除远程节点、其最近指标快照并撤销节点凭证，同时结束该节点的终端会话。
// @Description 本机节点不可删除，返回 400。该操作不可撤销。需要管理员会话。
// @Tags 节点
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} apiStatus "status 为 deleted"
// @Failure 400 {object} apiError "本机节点不可删除，或数据库删除失败"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id} [delete]
func (s *Server) DeleteNode(c *gin.Context) {
	if err := s.store.DeleteNode(c.Request.Context(), c.Param("id")); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
			return
		}
		c.JSON(http.StatusBadRequest, gin.H{"error": "无法删除节点"})
		return
	}
	s.closeNodeTerminal(c.Param("id"), "node_deleted")
	s.closeNodeFiles(c.Param("id"))
	c.JSON(http.StatusOK, gin.H{"status": "deleted"})
}

type nginxInstallRequest struct {
	Method    string `json:"method"`
	Confirmed bool   `json:"confirmed"`
}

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
func (s *Server) InstallNginx(c *gin.Context) {
	if c.Param("id") != localNodeID {
		// 远程节点只创建任务，由 Agent 拉取执行；本机节点在下方直接安装。
		s.QueueAgentNginxInstall(c)
		return
	}
	if !isLoopbackRequest(c.Request.RemoteAddr) {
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
	if err := s.refreshLocalNode(c.Request.Context()); err != nil {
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
	if !containsString(node.Nginx.InstallMethods, request.Method) {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "当前系统不支持包管理器安装"})
		return
	}

	install := s.installNginx
	if install == nil {
		install = system.InstallNginx
	}
	if err := install(c.Request.Context(), request.Method); err != nil {
		s.logger.Warn("Nginx package installation failed", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("安装失败：%v", err)})
		return
	}

	if err := s.refreshLocalNode(c.Request.Context()); err != nil {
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
func (s *Server) QueueAgentNginxInstall(c *gin.Context) {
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
	s.notifyAgentTask(task)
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
func (s *Server) GetAgentNginxInstall(c *gin.Context) {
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
func (s *Server) StartNginx(c *gin.Context) {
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
func (s *Server) StopNginx(c *gin.Context) {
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
func (s *Server) RestartNginx(c *gin.Context) {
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
func (s *Server) ReloadNginx(c *gin.Context) {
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
func (s *Server) UninstallNginx(c *gin.Context) {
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
		return system.StartNginx(ctx)
	case "nginx.stop":
		return system.StopNginx(ctx)
	case "nginx.restart":
		return system.RestartNginx(ctx)
	case "nginx.reload":
		return system.ReloadNginx(ctx)
	case "nginx.uninstall":
		return system.UninstallNginx(ctx)
	}
	return fmt.Errorf("unsupported Nginx service operation %q", operation)
}

func (s *Server) operateNginxService(c *gin.Context, op nginxServiceOp) {
	var request struct {
		Confirmed bool `json:"confirmed"`
	}
	if c.ShouldBindJSON(&request) != nil || !request.Confirmed {
		c.JSON(http.StatusBadRequest, gin.H{"error": op.confirmError})
		return
	}
	if c.Param("id") == localNodeID {
		if !isLoopbackRequest(c.Request.RemoteAddr) {
			c.JSON(http.StatusForbidden, gin.H{"error": "Nginx 服务操作仅允许通过本机回环地址访问控制台"})
			return
		}
		s.nginxService.Lock()
		defer s.nginxService.Unlock()
		if err := s.refreshLocalNode(c.Request.Context()); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取本机状态"})
			return
		}
		node, err := s.store.GetNode(c.Request.Context(), localNodeID)
		if err != nil || !node.Nginx.Installed {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
			return
		}
		// 卸载通过包管理器执行，只在支持包管理器的系统上提供。
		if op.taskType == "nginx.uninstall" && !containsString(node.Nginx.InstallMethods, types.NginxInstallMethodPackageManager) {
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "当前系统不支持包管理器卸载"})
			return
		}
		run := s.serviceNginx
		if run == nil {
			run = runLocalNginxService
		}
		if err := run(c.Request.Context(), op.taskType); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("%s：%v", op.failurePrefix, err)})
			return
		}
		if err := s.refreshLocalNode(c.Request.Context()); err != nil {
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
	s.notifyAgentTask(task)
	c.JSON(http.StatusAccepted, gin.H{"task": task})
}

// createNginxServiceTask 按操作类型选择对应的固定任务创建方法。
func (s *Server) createNginxServiceTask(ctx context.Context, nodeID, taskType string) (storage.AgentTask, error) {
	if taskType == "nginx.start" {
		return s.store.CreateNginxStartTask(ctx, nodeID)
	}
	return s.store.CreateNginxServiceTask(ctx, nodeID, taskType)
}

type taskSummary struct {
	ID         string     `json:"id"`
	NodeID     string     `json:"node_id"`
	Type       string     `json:"type"`
	Method     string     `json:"method"`
	Status     string     `json:"status"`
	Dispatch   string     `json:"dispatch"`
	RunAt      *time.Time `json:"run_at,omitempty"`
	Error      string     `json:"error,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
}

// failStaleTask 结束开始超过 10 分钟的运行中任务。
//
// @Summary 结束卡住的任务
// @Description 把开始时间超过 10 分钟、仍处于 running 状态的任务标记为 failed，
// @Description 使该节点可以重新接收同类任务。用于 Agent 崩溃后遗留的任务记录。需要管理员会话。
// @Tags 任务
// @Produce json
// @Param id path string true "节点 ID"
// @Param taskID path string true "任务 ID"
// @Success 200 {object} apiStatus "status 为 failed"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "任务不存在"
// @Failure 409 {object} apiError "任务未运行或运行时间不足 10 分钟"
// @Failure 500 {object} apiError "无法结束卡住的任务"
// @Router /api/nodes/{id}/tasks/{taskID}/fail-stale [post]
func (s *Server) failStaleTask(c *gin.Context) {
	const staleTaskAfter = 10 * time.Minute
	err := s.store.FailStaleAgentTask(c.Request.Context(), c.Param("id"), c.Param("taskID"), staleTaskAfter)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if errors.Is(err, storage.ErrTaskConflict) {
		c.JSON(http.StatusConflict, gin.H{"error": "任务未运行或运行时间不足 10 分钟"})
		return
	}
	if err != nil {
		s.logger.Error("mark stale task failed", "task_id", c.Param("taskID"), "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法结束卡住的任务"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "failed"})
}

func summarizeTask(task storage.AgentTask) taskSummary {
	return taskSummary{ID: task.ID, NodeID: task.NodeID, Type: task.Type, Method: task.Method, Status: task.Status, Dispatch: task.Dispatch, RunAt: task.RunAt, Error: task.Error, CreatedAt: task.CreatedAt, StartedAt: task.StartedAt, FinishedAt: task.FinishedAt}
}

// taskListStatuses 是任务列表接口接受的筛选状态，未知状态按不筛选处理。
var taskListStatuses = map[string]bool{"queued": true, "running": true, "succeeded": true, "failed": true, "expired": true}

// ListTasks 分页返回节点的固定任务记录。
//
// @Summary 获取节点任务列表
// @Description 分页返回当前节点的固定任务记录，新的在前；同时返回节点全部任务的状态统计（不受筛选影响）。
// @Description q 匹配任务 ID、类型和 Method，超过 200 字符时截断；status 只接受 queued、running、
// @Description succeeded、failed、expired，其他值按不筛选处理。需要管理员会话。
// @Tags 任务
// @Produce json
// @Param id path string true "节点 ID"
// @Param page query int false "页码，从 1 开始" default(1)
// @Param page_size query int false "每页数量，默认 10，最大 200" default(10)
// @Param status query string false "状态筛选" Enums(queued,running,succeeded,failed,expired)
// @Param q query string false "关键词，匹配任务 ID、类型和 Method"
// @Success 200 {object} taskListResponse
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取任务记录"
// @Router /api/nodes/{id}/tasks [get]
func (s *Server) ListTasks(c *gin.Context) {
	// 任务记录由服务端分页，避免节点任务较多时一次返回过长列表。
	page := 1
	if raw := c.Query("page"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed > 0 {
			page = parsed
		}
	}
	pageSize := 10
	if raw := c.Query("page_size"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil {
			pageSize = parsed
		}
	}
	pageSize = max(1, min(pageSize, 200))
	status := c.Query("status")
	if !taskListStatuses[status] {
		status = ""
	}
	query := strings.TrimSpace(c.Query("q"))
	if len(query) > 200 {
		query = query[:200]
	}
	result, err := s.store.ListAgentTasksPage(c.Request.Context(), c.Param("id"), storage.AgentTaskListFilter{
		Status: status,
		Query:  query,
		Offset: (page - 1) * pageSize,
		Limit:  pageSize,
	})
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("list agent tasks", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取任务记录"})
		return
	}
	tasks := make([]taskSummary, 0, len(result.Tasks))
	for _, task := range result.Tasks {
		tasks = append(tasks, summarizeTask(task))
	}
	c.JSON(http.StatusOK, gin.H{
		"tasks":     tasks,
		"total":     result.Total,
		"page":      page,
		"page_size": pageSize,
		"stats": gin.H{
			"total":     result.Stats.Total,
			"succeeded": result.Stats.Succeeded,
			"failed":    result.Stats.Failed,
			"running":   result.Stats.Running,
		},
	})
}

// GetTask 返回单个任务的状态与增量日志。
//
// @Summary 获取任务详情与日志
// @Description 返回任务状态和从 offset 起的新增日志；log_offset 是下一次轮询应传入的偏移量，
// @Description 避免日志增长时重复传输全文。offset 超过日志长度时返回剩余全部。需要管理员会话。
// @Tags 任务
// @Produce json
// @Param id path string true "节点 ID"
// @Param taskID path string true "任务 ID"
// @Param offset query int false "从第几个字节开始读取日志" default(0)
// @Success 200 {object} taskDetailResponse
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "任务不存在"
// @Failure 500 {object} apiError "无法读取任务记录"
// @Router /api/nodes/{id}/tasks/{taskID} [get]
func (s *Server) GetTask(c *gin.Context) {
	task, err := s.store.GetAgentTask(c.Request.Context(), c.Param("id"), c.Param("taskID"))
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "任务不存在"})
		return
	}
	if err != nil {
		s.logger.Error("get agent task", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取任务记录"})
		return
	}
	// 管理页面以 offset 轮询日志，只返回尚未读取的字节，避免任务日志增长时重复传输全文。
	offset := 0
	if raw := c.Query("offset"); raw != "" {
		if parsed, parseErr := strconv.Atoi(raw); parseErr == nil && parsed >= 0 {
			offset = parsed
		}
	}
	if offset > len(task.Log) {
		offset = len(task.Log)
	}
	c.JSON(http.StatusOK, gin.H{
		"id": task.ID, "node_id": task.NodeID, "type": task.Type, "method": task.Method,
		"status": task.Status, "dispatch": task.Dispatch, "run_at": task.RunAt,
		"error": task.Error, "created_at": task.CreatedAt,
		"started_at": task.StartedAt, "finished_at": task.FinishedAt,
		"log": task.Log[offset:], "log_offset": len(task.Log),
	})
}

// ListTerminalSessions 返回节点最近的终端会话元数据。
//
// @Summary 获取终端会话记录
// @Description 返回节点最近 200 条终端会话的元数据（所有者、系统用户、起止时间、结束原因和字节数），
// @Description 不包含终端输入输出内容——终端数据只在内存中转发，不落盘。需要管理员会话。
// @Tags 终端
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {array} storage.TerminalSession "会话元数据列表"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取终端会话记录"
// @Router /api/nodes/{id}/terminal/sessions [get]
func (s *Server) ListTerminalSessions(c *gin.Context) {
	sessions, err := s.store.ListTerminalSessions(c.Request.Context(), c.Param("id"), 200)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return
	}
	if err != nil {
		s.logger.Error("list terminal sessions", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取终端会话记录"})
		return
	}
	c.JSON(http.StatusOK, sessions)
}

// isLoopbackRequest 只检查 TCP 连接来源，不信任 X-Forwarded-For 等请求头。
// 经本机反向代理转发时请求都会表现为回环，访问控制需由代理负责。
func isLoopbackRequest(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// refreshLocalNode 采集本机信息并写入数据库。
func (s *Server) refreshLocalNode(ctx context.Context) error {
	collect := s.localNode
	if collect == nil {
		collect = system.LocalNode
	}
	node, err := collect()
	if err != nil {
		return err
	}
	return s.store.SaveNode(ctx, node)
}
