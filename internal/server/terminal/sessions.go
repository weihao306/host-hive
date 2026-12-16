package terminal

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
)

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
func (s *Handler) ListTerminalSessions(c *gin.Context) {
	sessions, err := s.store.ListTerminalSessions(c.Request.Context(), c.Param("id"), 200)
	if errors.Is(err, storage.ErrNodeNotFound) {
		respond.Error(c, http.StatusNotFound, "节点不存在")
		return
	}
	if err != nil {
		s.logger.Error("list terminal sessions", "error", err)
		respond.Error(c, http.StatusInternalServerError, "无法读取终端会话记录")
		return
	}
	c.JSON(http.StatusOK, sessions)
}

// isLoopbackRequest 只检查 TCP 连接来源，不信任 X-Forwarded-For 等请求头。
// 经本机反向代理转发时请求都会表现为回环，访问控制需由代理负责。
