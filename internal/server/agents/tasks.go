package agents

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/storage"
)

// updateAgentTask 接收 Agent 上报的任务状态变更。
//
// @Summary Agent 上报任务结果
// @Description Agent 在开始执行和执行结束时上报任务状态；status 为 running、succeeded 或 failed，
// @Description 失败时在 error 中说明原因。只能更新凭据所属节点自己的任务。
// @Description website.apply 任务结束后控制中心会回写对应网站的状态。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param taskID path string true "任务 ID"
// @Param body body agentTaskResultRequest true "任务状态与错误信息"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的任务结果"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 404 {object} apiError "任务不存在或不属于该节点"
// @Failure 409 {object} apiError "任务状态流转非法，例如已结束的任务再次上报"
// @Failure 500 {object} apiError "无法更新任务"
// @Security AgentBearer
// @Router /api/agent/tasks/{taskID} [put]
func (s *Handler) updateAgentTask(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid task result"})
		return
	}
	if err := s.store.UpdateAgentTask(c.Request.Context(), nodeID, c.Param("taskID"), request.Status, request.Error); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
			return
		}
		if errors.Is(err, storage.ErrTaskConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "invalid task state transition"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not update task"})
		return
	}
	// website.apply 任务结束后回写网站状态；失败不影响任务上报本身。
	if err := s.store.CompleteWebsiteApply(c.Request.Context(), nodeID, c.Param("taskID")); err != nil {
		s.logger.Error("complete website apply task", "node_id", nodeID, "task_id", c.Param("taskID"), "error", err)
	}
	// ssl.*/acme.* 任务结束后回写证书与部署状态；失败不影响任务上报本身。
	if err := s.store.CompleteSSLTask(c.Request.Context(), nodeID, c.Param("taskID")); err != nil {
		s.logger.Error("complete ssl task", "node_id", nodeID, "task_id", c.Param("taskID"), "error", err)
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// claimAgentTask 让 Agent 领取下一个待执行任务。
// 带 ?wait=<秒> 时为长轮询：没有任务就挂起，直到该节点有新任务入队或等待超时才返回 {"task": null}，
// 使网站编辑等操作的等待时间取决于 Agent 的执行耗时，而不是心跳周期。
// 不带 wait 参数时保持原有一次性查询行为。
// 唤醒也可能来自非任务事件（证书文件读取请求）：被唤醒后重新查询仍无任务时立即返回
// {"task": null, "wake": true}，Agent 在每轮领取返回后会拉取文件读取请求，
// 不必等到长轮询超时；wake 标记同时让 Agent 知晓服务端支持长轮询，跳过回退轮询间隔。
//
// @Summary Agent 领取下一个任务
// @Description 领取凭据所属节点的下一个待执行任务并置为 running；即时任务优先于后台任务，
// @Description 到期的定时任务也可被领取（目前没有创建入口）。没有任务时 task 为 null。
// @Description 带 wait 参数时为长轮询：没有可领取任务则挂起，直到即时任务入队、发生非任务唤醒
// @Description （如证书文件读取请求）或等待超时；因非任务唤醒而返回空结果时携带 wake 为 true，
// @Description Agent 据此立即拉取证书文件读取请求并跳过回退轮询间隔。
// @Description wait 上限 55 秒，缺省和非法值按不等待处理。反向代理的读超时必须大于该等待时间
// @Description （Nginx 默认 proxy_read_timeout 为 60 秒）。Agent 执行完一个即时任务后会连续清空可领取队列。
// @Tags Agent 上报
// @Produce json
// @Param wait query int false "长轮询等待秒数，上限 55；不带该参数时立即返回" example(30)
// @Success 200 {object} agentTaskResponse "领取到的任务，或 task 为 null"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 500 {object} apiError "无法领取任务"
// @Security AgentBearer
// @Router /api/agent/tasks/next [get]
func (s *Handler) claimAgentTask(c *gin.Context) {
	ctx := c.Request.Context()
	nodeID, err := s.store.AgentNode(ctx, httpguard.Bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	wakes := s.taskWake
	deadline := time.Now().Add(agentTaskWait(c.Query("wait")))
	// woken 记录本次请求曾被唤醒：唤醒来自即时任务入队或证书文件读取等事件。
	// 被唤醒后重新查询仍无任务时立即返回空结果（带 wake 标记），让 Agent 有机会
	// 拉取文件读取请求；否则唤醒信号会被吞掉，文件请求只能等到长轮询超时才被处理。
	woken := false
	for {
		if ctx.Err() != nil {
			return
		}
		// 先登记等待再查询：任务恰好在查询与登记之间入队时，唤醒信号不会丢失。
		wake := wakes.subscribe(nodeID)
		task, err := s.store.ClaimAgentTask(ctx, nodeID)
		if err != nil {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not claim agent task"})
			return
		}
		if task != nil {
			wakes.unsubscribe(nodeID, wake)
			// ssl.*/acme.* 载荷中的敏感值（DNS 凭据、EAB）不落库，领取时注入。
			s.injectSecrets(ctx, nodeID, task)
			c.JSON(http.StatusOK, gin.H{"task": task})
			return
		}
		if woken {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusOK, gin.H{"task": nil, "wake": true})
			return
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			wakes.unsubscribe(nodeID, wake)
			c.JSON(http.StatusOK, gin.H{"task": nil})
			return
		}
		select {
		case <-ctx.Done():
			// Agent 断开或请求被取消：不写响应，只清理登记。
			wakes.unsubscribe(nodeID, wake)
			return
		case <-wake:
			woken = true
		case <-time.After(remaining):
		}
		wakes.unsubscribe(nodeID, wake)
	}
}

// 单次日志块上限 64 KiB，数据库侧还会限制任务日志总量。
//
// @Summary Agent 追加任务日志
// @Description Agent 在执行过程中增量追加输出日志；单次日志块上限 64 KiB，任务日志总量另有数据库侧上限。
// @Description 只有处于 running 状态、且属于凭据所属节点的任务可以追加日志。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param taskID path string true "任务 ID"
// @Param body body agentTaskLogRequest true "本次追加的日志内容"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体格式错误，或日志块超过 64 KiB"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Failure 404 {object} apiError "任务不存在或不属于该节点"
// @Failure 409 {object} apiError "任务未处于运行中"
// @Failure 500 {object} apiError "无法追加任务日志"
// @Security AgentBearer
// @Router /api/agent/tasks/{taskID}/log [put]
func (s *Handler) appendAgentTaskLog(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Chunk string `json:"chunk"`
	}
	if c.ShouldBindJSON(&request) != nil || len(request.Chunk) > 64*1024 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid task log chunk"})
		return
	}
	if err := s.store.AppendAgentTaskLog(c.Request.Context(), nodeID, c.Param("taskID"), request.Chunk); err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "task not found"})
			return
		}
		if errors.Is(err, storage.ErrTaskConflict) {
			c.JSON(http.StatusConflict, gin.H{"error": "task is not running"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not append task log"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
