package server

import (
	"errors"
	"fmt"
	"net/http"

	"host-hive/internal/storage"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

// PurgeWebsiteCache 清除站点的代理缓存。
//
// @Summary 清除网站缓存
// @Description 删除站点缓存目录内的全部内容，保留目录本身（Nginx 的缓存管理进程持有该目录）。
// @Description 缓存目录取自站点设置，留空表示默认目录（Nginx prefix 下 cache/host-hive/<域名>）。
// @Description 站点未启用代理缓存返回 422。本机节点同步执行并返回 200 与删除的文件数；
// @Description Agent 节点排队 website.cache_purge 即时任务并返回 202 与 task_id，
// @Description 删除数量写在任务日志中。清除缓存不改变站点配置，不触发 nginx -t 与 reload。
// @Description 需要管理员会话。
// @Tags 网站
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param websiteID path string true "网站 ID"
// @Success 200 {object} types.WebsiteCachePurgeResult "本机节点已删除缓存"
// @Success 202 {object} types.WebsiteCachePurgeResult "Agent 节点已排队清除任务，task_id 为受理的任务"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或网站不存在"
// @Failure 422 {object} apiError "请先安装 Nginx 或该站点未启用代理缓存"
// @Failure 500 {object} apiError "无法清除缓存或创建清除任务"
// @Router /api/nodes/{id}/websites/{websiteID}/cache/purge [post]
func (s *Server) PurgeWebsiteCache(c *gin.Context) {
	nodeID, id := c.Param("id"), c.Param("websiteID")
	node, ok := s.websiteNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Nginx.Installed {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
		return
	}
	website, err := s.store.GetWebsite(c.Request.Context(), nodeID, id)
	if errors.Is(err, storage.ErrWebsiteNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "网站不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站"})
		return
	}
	if !website.Settings.Cache.Enabled {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "该站点未启用代理缓存"})
		return
	}
	method := types.WebsiteTaskMethod(types.WebsiteOpCachePurge, website.Domain)
	if node.ConnectionType == "agent" {
		task, taskErr := s.store.QueueWebsiteCachePurge(c.Request.Context(), nodeID, website.Domain, website.Settings.Cache.Path)
		if !s.writeWebsiteTaskError(c, taskErr) {
			return
		}
		s.notifyAgentTask(task)
		c.JSON(http.StatusAccepted, types.WebsiteCachePurgeResult{TaskID: task.ID})
		return
	}
	removed, err := s.websites.PurgeWebsiteCache(c.Request.Context(), website.Domain, website.Settings.Cache.Path)
	s.recordLocalAgentTask(c, nodeID, types.AgentTaskWebsiteCachePurge, method, err)
	if err != nil {
		s.logger.Error("purge website cache", "node_id", nodeID, "website_id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("清除缓存失败：%v", err)})
		return
	}
	c.JSON(http.StatusOK, types.WebsiteCachePurgeResult{Removed: removed})
}
