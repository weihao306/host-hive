package ssl

import (
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// sslDomainPattern 校验证书域名：至少两个标签的合法主机名，允许前缀泛域名 *.example.com。
var sslDomainPattern = regexp.MustCompile(`^(\*\.)?[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?)+$`)

var sslEmailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// maxSSLCertificates 限制单节点的证书记录数量，与网站数量保持同一量级。
const maxSSLCertificates = 200

// maxSSLAltDomains 限制单张证书的附加域名数量，与申请页文案一致。
const maxSSLAltDomains = 100

// GetSSLOverview 返回节点 SSL 证书页的全部数据。
//
// @Summary 获取节点 SSL 证书总览
// @Description 返回节点的 acme.sh 环境状态、全部证书记录和状态统计。证书的有效期与
// @Description 文件信息由节点解析证书文件后上报（每 30 秒），expires_in_days 由服务端计算。
// @Description task_id 是证书最近一个 ssl.* 任务，供页面轮询与取消。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID，本机为 local"
// @Success 200 {object} types.SSLOverview
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 500 {object} apiError "无法读取证书数据"
// @Router /api/nodes/{id}/ssl [get]
func (s *Handler) GetSSLOverview(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	certs, err := s.store.ListSSLCertificates(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书数据"})
		return
	}
	c.JSON(http.StatusOK, types.SSLOverview{
		Acme:         node.Acme,
		Certificates: certs,
		Stats:        sslStats(certs),
	})
}

// sslStats 计算证书状态统计：有效/即将到期/已到期按到期时间派生（30 天阈值）。
func sslStats(certs []types.SSLCertificate) types.SSLStats {
	stats := types.SSLStats{Total: len(certs)}
	for _, cert := range certs {
		switch cert.Status {
		case types.SSLCertIssuing:
			stats.Issuing++
		case types.SSLCertFailed:
			stats.Failed++
		case types.SSLCertActive:
			if cert.NotAfter == nil {
				stats.Valid++
				continue
			}
			days := int(time.Until(*cert.NotAfter).Hours() / 24)
			switch {
			case days < 0:
				stats.Expired++
			case days <= 30:
				stats.Expiring++
			default:
				stats.Valid++
			}
		}
	}
	return stats
}

// GetSSLCertificate 返回单张证书的详情。
//
// @Summary 获取证书详情
// @Description 返回一张证书的完整信息：状态、有效期、序列号、指纹、签发参数、
// @Description 部署的网站列表、DNS 手动验证的 TXT 记录和最近任务 ID。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID，形如 cert_ 前缀"
// @Success 200 {object} types.SSLCertificate
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Router /api/nodes/{id}/ssl/certificates/{certID} [get]
func (s *Handler) GetSSLCertificate(c *gin.Context) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书不存在"})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取证书"})
		return
	}
	c.JSON(http.StatusOK, cert)
}

// sslNode 读取目标节点；不存在时写入 404 响应。
func (s *Handler) sslNode(c *gin.Context, id string) (types.Node, bool) {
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
