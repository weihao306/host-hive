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
	c.JSON(http.StatusOK, websites)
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
	if err := s.applyWebsiteChange(c, website, false); err != nil {
		return
	}
	c.JSON(http.StatusCreated, website)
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
	if err := validateWebsiteInput(website); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if err := s.applyWebsiteChange(c, website, true); err != nil {
		return
	}
	c.JSON(http.StatusOK, website)
}

func (s *Server) DeleteWebsite(c *gin.Context) {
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
	if err := s.applyWebsiteRemoval(c, website); err != nil {
		return
	}
	c.Status(http.StatusNoContent)
}

// websiteNode 目前只接受本机节点，远程节点的网站管理尚未实现。
func (s *Server) websiteNode(c *gin.Context, id string) (types.Node, bool) {
	if id != localNodeID {
		c.JSON(http.StatusNotFound, gin.H{"error": "Nginx 未启用，暂不支持网站管理。"})
		return types.Node{}, false
	}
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
	return types.Website{ID: "site_" + hex.EncodeToString(randomID[:]), NodeID: nodeID,
		Domain: strings.ToLower(strings.TrimSpace(input.Domain)), TargetType: strings.TrimSpace(input.TargetType), Target: strings.TrimSpace(input.Target),
		ProxyHost: proxyHost, Rewrites: input.Rewrites, Note: strings.TrimSpace(input.Note),
		Enabled: enabled, State: types.WebsiteStateApplied, UpdatedAt: time.Now().UTC()}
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

// applyWebsiteChange 基于完整网站列表重新生成 Nginx 配置，配置生效后再写入数据库。
// 失败时函数已写入错误响应，调用方只需返回。
func (s *Server) applyWebsiteChange(c *gin.Context, website types.Website, update bool) error {
	websites, err := s.store.ListWebsites(c.Request.Context(), website.NodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取网站数据"})
		return err
	}
	if !update {
		for _, item := range websites {
			if item.Domain == website.Domain {
				c.JSON(http.StatusConflict, gin.H{"error": "域名已存在"})
				return errors.New("duplicate domain")
			}
		}
	}
	if update {
		for _, item := range websites {
			if item.ID != website.ID && item.Domain == website.Domain {
				c.JSON(http.StatusConflict, gin.H{"error": "域名已存在"})
				return errors.New("duplicate domain")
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
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("应用 Nginx 配置失败：%v", err)})
		return err
	}
	website.State, website.Error = types.WebsiteStateApplied, ""
	if update {
		err = s.store.UpdateWebsite(c.Request.Context(), website)
	} else {
		err = s.store.CreateWebsite(c.Request.Context(), website)
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "保存网站失败"})
		return err
	}
	return nil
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
	if err := s.websites.Apply(c.Request.Context(), remaining); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("应用 Nginx 配置失败：%v", err)})
		return err
	}
	if err := s.store.DeleteWebsite(c.Request.Context(), website.NodeID, website.ID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "删除网站失败"})
		return err
	}
	return nil
}
