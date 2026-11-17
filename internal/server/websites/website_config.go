package websites

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// maxWebsiteCustomConfigKB 与 system 层的大小限制保持一致，只用于错误提示。
const maxWebsiteCustomConfigKB = 64

// GetWebsiteConfig 返回站点当前的 Nginx 配置内容与配置文件路径。
// 本机节点直接读取配置文件，内容就是节点上生效的配置；Agent 节点的配置文件在远端主机上，
// 控制中心返回保存的期望内容（自定义配置，或按网站字段渲染出的 server 块）。
//
// @Summary 获取站点 Nginx 配置文件
// @Description 返回站点 Nginx 配置内容与文件路径。source 说明内容来源：本机节点读取磁盘上的
// @Description 配置文件（file）；站点停用或尚未应用时返回按当前配置渲染的预览（preview）；
// @Description Agent 节点返回控制中心保存的期望内容（saved，path 只有文件名，目录由 Agent 解析）。
// @Description custom 表示当前保存的是自定义配置而非自动生成内容。需要管理员会话。
// @Tags 网站
// @Produce json
// @Param id path string true "节点 ID"
// @Param websiteID path string true "网站 ID"
// @Success 200 {object} types.WebsiteConfig
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或网站不存在"
// @Failure 422 {object} apiError "节点未安装 Nginx"
// @Failure 500 {object} apiError "无法读取配置文件"
// @Router /api/nodes/{id}/websites/{websiteID}/config [get]
func (s *Handler) GetWebsiteConfig(c *gin.Context) {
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
	view, err := s.websiteConfigView(c, node, website)
	if err != nil {
		s.logger.Error("read website config", "node_id", nodeID, "website_id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("无法读取配置文件：%v", err)})
		return
	}
	c.JSON(http.StatusOK, view)
}

// SaveWebsiteConfig 保存站点的自定义 Nginx 配置并提交空内容时恢复自动生成。
// 本机节点先应用配置（nginx -t 通过后 reload），成功后才写库；校验失败时数据库和配置文件
// 都保持原状，响应携带 nginx 报出的行号供页面定位错误。Agent 节点排队 website.apply 任务并返回 202。
//
// @Summary 保存站点自定义 Nginx 配置
// @Description 保存站点自定义配置，空内容表示恢复按网站字段自动生成。非空时原样写入
// @Description host-hive-<域名>.conf，跳过 server 块自动生成；内容统一 LF、去首尾空白并补尾换行，
// @Description 上限 64 KiB，包含 NUL 字节返回 400。本机节点先 nginx -t，通过后 reload 并返回 200
// @Description 与最新配置（含新的 effective_target）；校验失败返回 422 和出错行号，数据库和配置文件回滚。
// @Description Agent 节点排队 website.apply 任务并返回 202、task_id 和 effective_target。
// @Description 需要管理员会话。
// @Tags 网站
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param websiteID path string true "网站 ID"
// @Param body body types.WebsiteConfigInput true "配置文件内容；空字符串表示恢复自动生成"
// @Success 200 {object} types.WebsiteConfig "本机节点已校验、应用并返回最新配置"
// @Success 202 {object} types.WebsiteConfig "Agent 节点已排队配置任务"
// @Failure 400 {object} apiError "请求体格式错误或内容包含 NUL 字节"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或网站不存在"
// @Failure 413 {object} apiError "配置文件内容超出 64 KiB 限制"
// @Failure 422 {object} apiErrorLine "nginx -t 校验失败，line 为出错行号（无法解析时为 0）"
// @Failure 500 {object} apiError "reload 等非校验失败"
// @Router /api/nodes/{id}/websites/{websiteID}/config [put]
func (s *Handler) SaveWebsiteConfig(c *gin.Context) {
	nodeID, id := c.Param("id"), c.Param("websiteID")
	node, ok := s.websiteNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Nginx.Installed {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
		return
	}
	current, err := s.store.GetWebsite(c.Request.Context(), nodeID, id)
	if errors.Is(err, storage.ErrWebsiteNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "网站不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站"})
		return
	}
	var input types.WebsiteConfigInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	content, err := websiteops.NormalizeWebsiteConfig(input.Content)
	if errors.Is(err, websiteops.ErrWebsiteConfigTooLarge) {
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": fmt.Sprintf("配置文件内容超出 %d KiB 限制", maxWebsiteCustomConfigKB)})
		return
	}
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	website := current
	website.CustomConfig = content
	if node.ConnectionType == "agent" {
		// 远程节点：事务内保存并排队 website.apply，由 Agent 在自己的主机上校验并应用。
		stored, task, err := s.store.QueueWebsiteUpdate(c.Request.Context(), nodeID, website, types.WebsiteOpConfig)
		if !s.writeWebsiteTaskError(c, err) {
			return
		}
		s.notify(task)
		// 自定义配置可能改写了转发地址，返回实际生效的目标供页面同步展示。
		effectiveType, effectiveTarget := websiteops.EffectiveWebsiteTarget(stored)
		c.JSON(http.StatusAccepted, types.WebsiteConfig{
			Path: websiteops.WebsiteConfigName(stored.Domain), Content: content, Custom: content != "",
			Source: types.WebsiteConfigSourceSaved, State: stored.State, UpdatedAt: stored.UpdatedAt, TaskID: task.ID,
			EffectiveTargetType: effectiveType, EffectiveTarget: effectiveTarget,
		})
		return
	}
	if err := s.applyWebsiteConfig(c, node, website); err != nil {
		s.logger.Warn("apply website config", "node_id", nodeID, "website_id", id, "error", err)
	}
}

// applyWebsiteConfig 在本机重新生成全部站点配置并应用，成功后写入数据库、补写任务记录，
// 最后返回节点上的最新配置。失败时函数已写入错误响应。
func (s *Handler) applyWebsiteConfig(c *gin.Context, node types.Node, website types.Website) error {
	ctx := c.Request.Context()
	websites, err := s.store.ListWebsites(ctx, website.NodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站数据"})
		return err
	}
	found := false
	for index, item := range websites {
		if item.ID == website.ID {
			websites[index], found = website, true
		}
	}
	if !found {
		c.JSON(http.StatusNotFound, gin.H{"error": "网站不存在"})
		return storage.ErrWebsiteNotFound
	}
	method := types.WebsiteTaskMethod(types.WebsiteOpConfig, website.Domain)
	if applyErr := s.Manager.Apply(ctx, websites); applyErr != nil {
		s.recordLocalWebsiteTask(c, website.NodeID, method, applyErr)
		var testErr *websiteops.ConfigTestError
		if errors.As(applyErr, &testErr) {
			// 语法校验失败：返回 422 和出错行号，站点配置保持原状。
			c.JSON(http.StatusUnprocessableEntity, gin.H{"error": applyErr.Error(), "line": s.configErrorLine(ctx, website.Domain, testErr.Output)})
			return applyErr
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("应用 Nginx 配置失败：%v", applyErr)})
		return applyErr
	}
	website.State, website.Error, website.UpdatedAt = types.WebsiteStateApplied, "", time.Now().UTC()
	if err := s.store.UpdateWebsite(ctx, website); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存网站失败"})
		return err
	}
	s.recordLocalWebsiteTask(c, website.NodeID, method, nil)
	// 自定义配置可能改写了代理目标，立即重新探测连通性。
	s.RefreshNode(ctx, website.NodeID)
	stored, err := s.store.GetWebsite(ctx, website.NodeID, website.ID)
	if err != nil {
		stored = website
	}
	view, err := s.websiteConfigView(c, node, stored)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("无法读取配置文件：%v", err)})
		return err
	}
	c.JSON(http.StatusOK, view)
	return nil
}

// configErrorLine 从 nginx -t 输出中解析该站点配置文件的出错行号；无法确定时返回 0。
func (s *Handler) configErrorLine(ctx context.Context, domain, output string) int {
	path := websiteops.WebsiteConfigName(domain)
	if absolute, err := s.Manager.WebsiteConfigPath(ctx, domain); err == nil {
		path = absolute
	}
	return websiteops.ParseNginxErrorLine(output, path)
}

// websiteConfigView 组装站点配置的响应：本机节点优先读取配置文件，Agent 节点和文件缺失时
// 返回控制中心保存的期望内容。
func (s *Handler) websiteConfigView(c *gin.Context, node types.Node, website types.Website) (types.WebsiteConfig, error) {
	view := types.WebsiteConfig{
		Path: websiteops.WebsiteConfigName(website.Domain), Content: website.CustomConfig,
		Custom: websiteops.HasCustomConfig(website), Source: types.WebsiteConfigSourceSaved,
		State: website.State, Error: website.Error, UpdatedAt: website.UpdatedAt,
	}
	// 自定义配置可能改写了转发地址，一并返回实际生效的目标供页面同步展示。
	view.EffectiveTargetType, view.EffectiveTarget = websiteops.EffectiveWebsiteTarget(website)
	ctx := c.Request.Context()
	if node.ConnectionType != "agent" {
		path, content, err := s.Manager.ReadWebsiteConfig(ctx, website.Domain)
		if err == nil {
			view.Path, view.Content, view.Source = path, content, types.WebsiteConfigSourceFile
			return view, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return view, err
		}
		// 站点停用或尚未应用时配置文件不存在，返回按当前配置渲染的预览。
		view.Path, view.Source = path, types.WebsiteConfigSourcePreview
	}
	preview, err := s.websitePreview(ctx, node, website)
	if err != nil {
		return view, err
	}
	view.Content = preview
	return view, nil
}

// websitePreview 渲染站点的期望配置内容。日志目录优先使用节点上报值；本机节点未上报时
// 在同一台主机上解析 nginx -V，Agent 节点无法远程解析，只能依赖上报值。
// 启用 HTTP 认证时还需要配置目录来展示认证密码文件的绝对路径：本机节点在本机解析，
// Agent 节点不解析（预览中显示文件名，密码文件由 Agent 应用配置时写入自己的配置目录）。
func (s *Handler) websitePreview(ctx context.Context, node types.Node, website types.Website) (string, error) {
	logDir := node.Nginx.LogDir
	if logDir == "" && node.ConnectionType != "agent" {
		resolved, err := s.Manager.WebsiteLogDir(ctx)
		if err != nil {
			return "", err
		}
		logDir = resolved
	}
	configDir := ""
	if website.Settings.Auth.Enabled && node.ConnectionType != "agent" {
		resolved, err := s.Manager.WebsiteConfigDir(ctx)
		if err != nil {
			return "", err
		}
		configDir = resolved
	}
	return websiteops.PreviewWebsite(website, logDir, configDir)
}
