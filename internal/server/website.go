package server

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"host-hive/internal/storage"
	"host-hive/internal/system"
	"host-hive/pkg/types"

	"github.com/gin-gonic/gin"
)

func (s *Server) ListWebsites(c *gin.Context) {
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
		websites[index] = system.EffectiveWebsite(websites[index])
	}
	c.JSON(http.StatusOK, websites)
}

func (s *Server) GetWebsite(c *gin.Context) {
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
	c.JSON(http.StatusOK, system.EffectiveWebsite(website))
}

func (s *Server) CreateWebsite(c *gin.Context) {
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
	website := websiteFromInput(nodeID, input)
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
		s.notifyAgentTask(task)
		c.JSON(http.StatusAccepted, system.EffectiveWebsite(stored))
		return
	}
	stored, err := s.applyWebsiteChange(c, website, false)
	if err != nil {
		return
	}
	c.JSON(http.StatusCreated, system.EffectiveWebsite(stored))
}

func (s *Server) UpdateWebsite(c *gin.Context) {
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
	website := websiteFromInput(nodeID, input)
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
		s.notifyAgentTask(task)
		c.JSON(http.StatusAccepted, system.EffectiveWebsite(stored))
		return
	}
	stored, err := s.applyWebsiteChange(c, website, true)
	if err != nil {
		return
	}
	c.JSON(http.StatusOK, system.EffectiveWebsite(stored))
}

func (s *Server) DeleteWebsite(c *gin.Context) {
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
		s.notifyAgentTask(task)
		c.Status(http.StatusNoContent)
		return
	}
	if err := s.applyWebsiteRemoval(c, website); err != nil {
		return
	}
	c.Status(http.StatusNoContent)
}

// writeWebsiteTaskError 把远程网站任务的存储错误映射为 HTTP 响应；返回 false 表示已写入响应。
func (s *Server) writeWebsiteTaskError(c *gin.Context, err error) bool {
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
func (s *Server) websiteNode(c *gin.Context, id string) (types.Node, bool) {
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

func websiteFromInput(nodeID string, input types.WebsiteInput) types.Website {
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
	return types.Website{ID: "site_" + hex.EncodeToString(randomID[:]), NodeID: nodeID,
		Domain: strings.ToLower(strings.TrimSpace(input.Domain)), Aliases: normalizeAliases(input.Aliases), TargetType: strings.TrimSpace(input.TargetType), Target: strings.TrimSpace(input.Target),
		ProxyHost: proxyHost, Rewrites: input.Rewrites, Note: strings.TrimSpace(input.Note),
		Proxies:    normalizeWebsiteProxies(input.Proxies),
		LogEnabled: input.LogEnabled, LogPath: logPath,
		Enabled: enabled, State: types.WebsiteStateApplied, UpdatedAt: time.Now().UTC(),
		// 连通性由探测填充，新网站先返回 unknown，避免响应中出现空状态。
		Reachability: types.WebsiteReachability{Status: types.WebsiteReachUnknown}}
}

// normalizeWebsiteProxies 清理路径级代理规则：逐字段去掉首尾空白，未指定目标类型时按 URL 处理，
// 完全空白的规则直接丢弃；其余非法内容由 system.ValidateWebsite 报错。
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
	return system.ValidateWebsite(website)
}

// recordLocalWebsiteTask 尽力把本机网站变更写入任务日志；记录失败只记日志，不影响已生效的配置。
func (s *Server) recordLocalWebsiteTask(c *gin.Context, nodeID, method string, applyErr error) {
	if err := s.store.RecordLocalWebsiteTask(c.Request.Context(), nodeID, method, applyErr); err != nil {
		s.logger.Error("record local website task", "node_id", nodeID, "error", err)
	}
}

// applyWebsiteChange 基于完整网站列表重新生成 Nginx 配置，配置生效后再写入数据库，
// 随后立即探测代理目标连通性，返回持久化后的网站（含探测结果）。
// 失败时函数已写入错误响应，调用方只需返回。
func (s *Server) applyWebsiteChange(c *gin.Context, website types.Website, update bool) (types.Website, error) {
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
	if err := s.websites.Apply(c.Request.Context(), websites); err != nil {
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
	s.refreshNodeWebsites(c.Request.Context(), website.NodeID)
	stored, err := s.store.GetWebsite(c.Request.Context(), website.NodeID, website.ID)
	if err != nil {
		s.logger.Warn("read website after reachability probe", "node_id", website.NodeID, "website_id", website.ID, "error", err)
		return website, nil
	}
	return stored, nil
}

func (s *Server) applyWebsiteRemoval(c *gin.Context, website types.Website) error {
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
	if err := s.websites.Apply(c.Request.Context(), remaining); err != nil {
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
