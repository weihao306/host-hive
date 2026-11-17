package websites

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// ListWebsites 返回节点的网站列表。
//
// @Summary 获取网站列表
// @Description 返回节点全部反向代理站点。每个网站附带 log_enabled、log_path（为空表示由节点在应用时
// @Description 解析默认日志位置）、custom_config、实际生效转发地址 effective_target_type/effective_target
// @Description （使用自定义配置时取自配置中的 proxy_pass）和 reachability 连通性探测结果
// @Description （status 为 ok、unreachable 或 unknown）。需要管理员会话。
// @Tags 网站
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {array} types.Website
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取网站数据"
// @Router /api/nodes/{id}/websites [get]
func (s *Handler) ListWebsites(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.websiteNode(c, nodeID); !ok {
		return
	}
	websites, err := s.store.ListWebsites(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站数据"})
		return
	}
	// 列表展示实际生效的转发地址：使用自定义配置的站点取自配置中的 proxy_pass，
	// 而不是网站记录里已经不再写入 Nginx 的 target。
	for index := range websites {
		websites[index] = websiteResponse(websites[index])
	}
	c.JSON(http.StatusOK, websites)
}

// GetWebsite 返回单个网站详情。
//
// @Summary 获取网站详情
// @Description 返回一个反向代理站点的完整配置，包括域名、别名、代理目标、重写、路径级代理规则、
// @Description 路径级重定向规则、代理配置（缓存、压缩、访问控制、认证、WebSocket）、日志设置、
// @Description 自定义配置、实际生效转发地址和连通性探测结果。认证账号只返回 has_password，
// @Description 不返回密码哈希。需要管理员会话。
// @Tags 网站
// @Produce json
// @Param id path string true "节点 ID"
// @Param websiteID path string true "网站 ID，形如 site_ 前缀"
// @Success 200 {object} types.Website
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或网站不存在"
// @Failure 500 {object} apiError "无法读取网站"
// @Router /api/nodes/{id}/websites/{websiteID} [get]
func (s *Handler) GetWebsite(c *gin.Context) {
	nodeID, id := c.Param("id"), c.Param("websiteID")
	if _, ok := s.websiteNode(c, nodeID); !ok {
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
	c.JSON(http.StatusOK, websiteResponse(website))
}

// CreateWebsite 创建反向代理站点。
//
// @Summary 创建网站
// @Description 创建站点并在目标节点上应用 Nginx 配置。本机节点先执行 nginx -t 并 reload，成功后返回 201；
// @Description Agent 节点返回 202 和带 task_id 的待生效网站，由 Agent 拉取 website.apply 任务应用。
// @Description 节点未安装 Nginx 返回 422；域名重复返回 409；proxies 中路径非法、重复，redirects
// @Description 中源路径或目标非法、状态码不是 301/302，log_path 非绝对路径，或 settings 中容量/时长
// @Description 写法非法、忽略响应头不在支持列表、访问控制条目不是 IP 或网段、启用认证但账号缺少密码
// @Description 返回 400。settings 中的明文密码由服务端哈希为 $apr1$ 后保存，响应只返回 has_password。
// @Description 需要管理员会话。
// @Tags 网站
// @Accept json
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Param body body types.WebsiteInput true "站点配置"
// @Success 201 {object} types.Website "本机节点已同步应用"
// @Success 202 {object} types.Website "Agent 节点已排队配置任务，task_id 为受理的任务"
// @Failure 400 {object} apiError "请求体格式错误或字段校验失败"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在或 Agent 节点不可用"
// @Failure 409 {object} apiError "域名已存在"
// @Failure 413 {object} apiError "网站数量或内容超出限制"
// @Failure 422 {object} apiError "请先安装 Nginx"
// @Failure 500 {object} apiError "无法保存网站或应用 Nginx 配置"
// @Router /api/nodes/{id}/websites [post]
func (s *Handler) CreateWebsite(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.websiteNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Nginx.Installed {
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
		return
	}
	var input types.WebsiteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	website, err := websiteFromInput(nodeID, input, nil)
	if err != nil {
		s.logger.Error("normalize website input", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法处理认证账号密码"})
		return
	}
	if err := validateWebsiteInput(website); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if node.ConnectionType == "agent" {
		// 远程节点：事务内保存并排队 website.apply 任务，由 Agent 应用配置。
		stored, task, err := s.store.QueueWebsiteCreate(c.Request.Context(), nodeID, website)
		if !s.writeWebsiteTaskError(c, err) {
			return
		}
		stored.TaskID = task.ID
		// 任务已落库，按下发方式唤醒长轮询中的 Agent，页面不必等待下一个心跳周期。
		s.notify(task)
		c.JSON(http.StatusAccepted, websiteResponse(stored))
		return
	}
	stored, err := s.applyWebsiteChange(c, website, false)
	if err != nil {
		return
	}
	c.JSON(http.StatusCreated, websiteResponse(stored))
}

// UpdateWebsite 更新网站或启停网站。
//
// @Summary 更新网站
// @Description 更新站点配置并重新应用。更新请求中省略 proxies 或 redirects 字段表示保留现有的
// @Description 路径级代理规则和重定向规则，提交空数组表示清空；基础配置表单不修改自定义配置，
// @Description 配置文件接口是唯一的修改入口。
// @Description settings 字段语义相同：省略表示保留「代理配置」分区的现有设置（缓存、压缩、
// @Description 访问控制、认证、WebSocket），提交对象表示整体替换；认证账号未重新输入密码时
// @Description 按用户名沿用已保存的密码哈希。
// @Description 本机节点先 nginx -t 后 reload 并返回 200；Agent 节点返回 202 和 task_id。
// @Description 需要管理员会话。
// @Tags 网站
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param websiteID path string true "网站 ID"
// @Param body body types.WebsiteInput true "站点配置；enabled 省略表示保持现有状态"
// @Success 200 {object} types.Website "本机节点已同步应用"
// @Success 202 {object} types.Website "Agent 节点已排队配置任务"
// @Failure 400 {object} apiError "请求体格式错误或字段校验失败"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或网站不存在"
// @Failure 409 {object} apiError "域名已存在"
// @Failure 413 {object} apiError "网站数量或内容超出限制"
// @Failure 422 {object} apiError "请先安装 Nginx"
// @Failure 500 {object} apiError "无法保存网站或应用 Nginx 配置"
// @Router /api/nodes/{id}/websites/{websiteID} [put]
func (s *Handler) UpdateWebsite(c *gin.Context) {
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
	var input types.WebsiteInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	website, err := websiteFromInput(nodeID, input, &current.Settings)
	if err != nil {
		s.logger.Error("normalize website input", "node_id", nodeID, "website_id", id, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法处理认证账号密码"})
		return
	}
	website.ID = id
	if input.Enabled == nil {
		website.Enabled = current.Enabled
	}
	// 基础配置表单不编辑配置文件内容，保留已保存的自定义配置，
	// 只有配置文件接口能修改或清除它。
	website.CustomConfig = current.CustomConfig
	// 未提交 proxies 字段表示调用方不修改代理规则（例如基础配置和域名管理分区），
	// 提交空数组才表示清空全部规则。
	if input.Proxies == nil {
		website.Proxies = current.Proxies
	}
	// redirects 字段与 proxies 语义一致：省略表示保留现有重定向规则，空数组表示清空。
	if input.Redirects == nil {
		website.Redirects = current.Redirects
	}
	// settings 字段同理：省略表示不修改「代理配置」分区的站点能力，提交对象表示整体替换。
	if input.Settings == nil {
		website.Settings = current.Settings
	}
	if err := validateWebsiteInput(website); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if node.ConnectionType == "agent" {
		stored, task, err := s.store.QueueWebsiteUpdate(c.Request.Context(), nodeID, website, types.WebsiteOpUpdate)
		if !s.writeWebsiteTaskError(c, err) {
			return
		}
		stored.TaskID = task.ID
		s.notify(task)
		c.JSON(http.StatusAccepted, websiteResponse(stored))
		return
	}
	stored, err := s.applyWebsiteChange(c, website, true)
	if err != nil {
		return
	}
	c.JSON(http.StatusOK, websiteResponse(stored))
}

// DeleteWebsite 删除网站并重新应用配置。
//
// @Summary 删除网站
// @Description 删除站点并从 Nginx 配置中移除对应 server 块，然后 reload。本机节点同步执行；
// @Description Agent 节点在 website.apply 任务排队后返回 204，实际删除由 Agent 异步完成。
// @Description 需要管理员会话。
// @Tags 网站
// @Produce json
// @Param id path string true "节点 ID"
// @Param websiteID path string true "网站 ID"
// @Success 204 "已删除或删除任务已排队"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或网站不存在"
// @Failure 500 {object} apiError "无法删除网站或应用 Nginx 配置"
// @Router /api/nodes/{id}/websites/{websiteID} [delete]
func (s *Handler) DeleteWebsite(c *gin.Context) {
	nodeID, id := c.Param("id"), c.Param("websiteID")
	node, ok := s.websiteNode(c, nodeID)
	if !ok {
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
	if node.ConnectionType == "agent" {
		task, taskErr := s.store.QueueWebsiteDelete(c.Request.Context(), nodeID, website.ID)
		if !s.writeWebsiteTaskError(c, taskErr) {
			return
		}
		s.notify(task)
		c.Status(http.StatusNoContent)
		return
	}
	if err := s.applyWebsiteRemoval(c, website); err != nil {
		return
	}
	c.Status(http.StatusNoContent)
}

// writeWebsiteTaskError 把远程网站任务的存储错误映射为 HTTP 响应；返回 false 表示已写入响应。
func (s *Handler) writeWebsiteTaskError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, storage.ErrNodeNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "Agent 节点不存在或不可用"})
	case errors.Is(err, storage.ErrNginxNotInstalled):
		c.JSON(http.StatusUnprocessableEntity, gin.H{"error": "请先安装 Nginx"})
	case errors.Is(err, storage.ErrWebsiteExists):
		c.JSON(http.StatusConflict, gin.H{"error": "域名已存在"})
	case errors.Is(err, storage.ErrWebsiteNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "网站不存在"})
	case errors.Is(err, storage.ErrWebsitePayloadTooLarge):
		c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "网站数量或内容超出限制"})
	default:
		s.logger.Error("queue website apply task", "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法创建网站配置任务"})
	}
	return false
}

// websiteNode 读取目标节点；本机节点直接应用配置，Agent 节点通过 website.apply 任务下发。
func (s *Handler) websiteNode(c *gin.Context, id string) (types.Node, bool) {
	node, err := s.store.GetNode(c.Request.Context(), id)
	if errors.Is(err, storage.ErrNodeNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "节点不存在"})
		return types.Node{}, false
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取节点数据"})
		return types.Node{}, false
	}
	return node, true
}

// websiteFromInput 把请求体转换为待保存的网站记录：字段去空白、列表规范化，
// 「代理配置」分区的设置（含认证账号的密码哈希）由 normalizeWebsiteSettings 处理。
// current 是站点已保存的设置，用于沿用未重新输入密码的账号哈希；新建站点传 nil。
func websiteFromInput(nodeID string, input types.WebsiteInput, current *types.WebsiteSettings) (types.Website, error) {
	var randomID [6]byte
	_, _ = rand.Read(randomID[:])
	proxyHost := strings.TrimSpace(input.ProxyHost)
	if proxyHost == "" {
		// 未指定发送主机时沿用请求的 Host，避免反向代理后丢失原始域名。
		proxyHost = "$host"
	}
	enabled := true
	if input.Enabled != nil {
		enabled = *input.Enabled
	}
	logPath := strings.TrimSpace(input.LogPath)
	if !input.LogEnabled {
		logPath = ""
	}
	settings, err := normalizeWebsiteSettings(input.Settings, current)
	if err != nil {
		return types.Website{}, err
	}
	return types.Website{ID: "site_" + hex.EncodeToString(randomID[:]), NodeID: nodeID,
		Domain: strings.ToLower(strings.TrimSpace(input.Domain)), Aliases: normalizeAliases(input.Aliases), TargetType: strings.TrimSpace(input.TargetType), Target: strings.TrimSpace(input.Target),
		ProxyHost: proxyHost, Rewrites: input.Rewrites, Note: strings.TrimSpace(input.Note),
		Proxies:    normalizeWebsiteProxies(input.Proxies),
		Redirects:  normalizeWebsiteRedirects(input.Redirects),
		Settings:   settingsOrDefault(settings),
		LogEnabled: input.LogEnabled, LogPath: logPath,
		Enabled: enabled, State: types.WebsiteStateApplied, UpdatedAt: time.Now().UTC(),
		// 连通性由探测填充，新网站先返回 unknown，避免响应中出现空状态。
		Reachability: types.WebsiteReachability{Status: types.WebsiteReachUnknown}}, nil
}

// settingsOrDefault 把「未提交设置」的 nil 指针转换为零值：所有能力关闭，
// 渲染出的配置与未启用该分区时完全一致。
func settingsOrDefault(settings *types.WebsiteSettings) types.WebsiteSettings {
	if settings == nil {
		return types.WebsiteSettings{}
	}
	return *settings
}

// websiteResponse 组装返回给管理端的网站视图：填充实际生效的转发地址，并隐藏认证密码哈希。
func websiteResponse(website types.Website) types.Website {
	return websiteops.RedactedWebsite(websiteops.EffectiveWebsite(website))
}

// normalizeWebsiteProxies 清理路径级代理规则：逐字段去掉首尾空白，未指定目标类型时按 URL 处理，
// 完全空白的规则直接丢弃；其余非法内容由 websiteops.ValidateWebsite 报错。
// 入参为 nil 时返回 nil，保留「不修改代理规则」的语义。
func normalizeWebsiteProxies(values []types.WebsiteProxy) []types.WebsiteProxy {
	if values == nil {
		return nil
	}
	result := make([]types.WebsiteProxy, 0, len(values))
	for _, value := range values {
		proxy := types.WebsiteProxy{
			Path:       strings.TrimSpace(value.Path),
			TargetType: strings.TrimSpace(value.TargetType),
			Target:     strings.TrimSpace(value.Target),
			Note:       strings.TrimSpace(value.Note),
		}
		if proxy.TargetType == "" {
			proxy.TargetType = types.WebsiteTargetURL
		}
		if proxy.Path == "" && proxy.Target == "" && proxy.Note == "" {
			continue
		}
		result = append(result, proxy)
	}
	return result
}

// normalizeWebsiteRedirects 清理路径级重定向规则：逐字段去掉首尾空白，未指定状态码时按 301
// 处理，完全空白的规则直接丢弃；其余非法内容由 websiteops.ValidateWebsite 报错。
// 入参为 nil 时返回 nil，保留「不修改重定向规则」的语义。
func normalizeWebsiteRedirects(values []types.WebsiteRedirect) []types.WebsiteRedirect {
	if values == nil {
		return nil
	}
	result := make([]types.WebsiteRedirect, 0, len(values))
	for _, value := range values {
		redirect := types.WebsiteRedirect{
			Path:          strings.TrimSpace(value.Path),
			Target:        strings.TrimSpace(value.Target),
			Code:          value.Code,
			PreserveQuery: value.PreserveQuery,
			Enabled:       value.Enabled,
		}
		if redirect.Code == 0 {
			redirect.Code = types.WebsiteRedirectPermanent
		}
		if redirect.Path == "" && redirect.Target == "" {
			continue
		}
		result = append(result, redirect)
	}
	return result
}

func normalizeAliases(values []string) []string {
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value != "" {
			result = append(result, value)
		}
	}
	return result
}

func validateWebsiteInput(website types.Website) error {
	if website.Domain == "" || len(website.Domain) > 253 {
		return errors.New("域名不能为空或过长")
	}
	if website.Target == "" {
		return errors.New("目标地址不能为空")
	}
	return websiteops.ValidateWebsite(website)
}

// recordLocalWebsiteTask 尽力把本机网站变更写入任务日志；记录失败只记日志，不影响已生效的配置。
func (s *Handler) recordLocalWebsiteTask(c *gin.Context, nodeID, method string, applyErr error) {
	s.RecordLocalAgentTask(c, nodeID, types.AgentTaskWebsiteApply, method, applyErr)
}

// recordLocalAgentTask 按任务类型补写本机操作的任务记录。
func (s *Handler) RecordLocalAgentTask(c *gin.Context, nodeID, taskType, method string, applyErr error) {
	if err := s.store.RecordLocalAgentTask(c.Request.Context(), nodeID, taskType, method, applyErr); err != nil {
		s.logger.Error("record local agent task", "node_id", nodeID, "task_type", taskType, "error", err)
	}
}

// applyWebsiteChange 基于完整网站列表重新生成 Nginx 配置，配置生效后再写入数据库，
// 随后立即探测代理目标连通性，返回持久化后的网站（含探测结果）。
// 失败时函数已写入错误响应，调用方只需返回。
func (s *Handler) applyWebsiteChange(c *gin.Context, website types.Website, update bool) (types.Website, error) {
	method := types.WebsiteTaskMethod(types.WebsiteOpCreate, website.Domain)
	if update {
		method = types.WebsiteTaskMethod(types.WebsiteOpUpdate, website.Domain)
	}
	websites, err := s.store.ListWebsites(c.Request.Context(), website.NodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站数据"})
		return types.Website{}, err
	}
	if !update {
		for _, item := range websites {
			if item.Domain == website.Domain {
				c.JSON(http.StatusConflict, gin.H{"error": "域名已存在"})
				return types.Website{}, errors.New("duplicate domain")
			}
		}
	}
	if update {
		for _, item := range websites {
			if item.ID != website.ID && item.Domain == website.Domain {
				c.JSON(http.StatusConflict, gin.H{"error": "域名已存在"})
				return types.Website{}, errors.New("duplicate domain")
			}
		}
	}
	found := false
	for index, item := range websites {
		if item.ID == website.ID {
			websites[index], found = website, true
		}
	}
	if !found {
		websites = append(websites, website)
	}
	if err := s.Manager.Apply(c.Request.Context(), websites); err != nil {
		s.recordLocalWebsiteTask(c, website.NodeID, method, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("应用 Nginx 配置失败：%v", err)})
		return types.Website{}, err
	}
	website.State, website.Error = types.WebsiteStateApplied, ""
	if update {
		err = s.store.UpdateWebsite(c.Request.Context(), website)
	} else {
		err = s.store.CreateWebsite(c.Request.Context(), website)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存网站失败"})
		return types.Website{}, err
	}
	s.recordLocalWebsiteTask(c, website.NodeID, method, nil)
	// 配置已生效，立即探测代理目标连通性，避免等到下一个采样周期才有结果。
	s.RefreshNode(c.Request.Context(), website.NodeID)
	stored, err := s.store.GetWebsite(c.Request.Context(), website.NodeID, website.ID)
	if err != nil {
		s.logger.Warn("read website after reachability probe", "node_id", website.NodeID, "website_id", website.ID, "error", err)
		return website, nil
	}
	return stored, nil
}

func (s *Handler) applyWebsiteRemoval(c *gin.Context, website types.Website) error {
	websites, err := s.store.ListWebsites(c.Request.Context(), website.NodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站数据"})
		return err
	}
	remaining := make([]types.Website, 0, len(websites)-1)
	for _, item := range websites {
		if item.ID != website.ID {
			remaining = append(remaining, item)
		}
	}
	method := types.WebsiteTaskMethod(types.WebsiteOpDelete, website.Domain)
	if err := s.Manager.Apply(c.Request.Context(), remaining); err != nil {
		s.recordLocalWebsiteTask(c, website.NodeID, method, err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("应用 Nginx 配置失败：%v", err)})
		return err
	}
	if err := s.store.DeleteWebsite(c.Request.Context(), website.NodeID, website.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除网站失败"})
		return err
	}
	s.recordLocalWebsiteTask(c, website.NodeID, method, nil)
	return nil
}
