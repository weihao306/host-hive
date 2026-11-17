package ssl

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

func validateCredentialValues(providerID string, values map[string]string) error {
	provider := types.FindDNSProvider(providerID)
	if provider == nil {
		return errors.New("DNS 服务商不在支持列表中")
	}
	for _, field := range provider.Fields {
		if strings.TrimSpace(values[field.ID]) == "" {
			return fmt.Errorf("缺少凭据字段 %s", field.Label)
		}
	}
	return nil
}

// ListDNSProviders 返回内置的 DNS 服务商目录。
//
// @Summary 获取 DNS 服务商列表
// @Description 返回内置的 acme.sh DNS 插件目录及每个服务商需要的凭据字段；
// @Description 插件是否可用取决于节点上 acme.sh 的版本。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Success 200 {array} types.DNSProvider
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Router /api/ssl/dns-providers [get]
func (s *Handler) ListDNSProviders(c *gin.Context) {
	c.JSON(http.StatusOK, types.DNSProviders())
}

// ListDNSCredentials 返回节点保存的 DNS API 凭据。
//
// @Summary 获取 DNS 凭据列表
// @Description 返回节点的 DNS API 凭据列表；明文不回传，敏感字段只显示掩码，
// @Description 并附带引用该凭据的证书与设置数量。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {array} types.SSLDNSCredential
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/credentials [get]
func (s *Handler) ListDNSCredentials(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	credentials, err := s.store.ListSSLDNSCredentials(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 DNS 凭据"})
		return
	}
	c.JSON(http.StatusOK, credentials)
}

// CreateDNSCredential 保存一条 DNS API 凭据。
//
// @Summary 创建 DNS 凭据
// @Description 校验服务商与必填字段后加密保存凭据；明文只在签发任务执行时解密注入，
// @Description 任务载荷与数据库不保存明文。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLDNSCredentialInput true "服务商、名称与字段值"
// @Success 201 {object} types.SSLDNSCredential "创建成功，字段值已掩码"
// @Failure 400 {object} apiError "服务商不支持或必填字段缺失"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/credentials [post]
func (s *Handler) CreateDNSCredential(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	var input types.SSLDNSCredentialInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	provider := types.FindDNSProvider(input.ProviderID)
	if provider == nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "DNS 服务商不在支持列表中"})
		return
	}
	values := credentialValuesFromEntries(input.Entries)
	if err := validateCredentialValues(input.ProviderID, values); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	credential, err := s.store.CreateSSLDNSCredential(c.Request.Context(), nodeID, input.ProviderID, strings.TrimSpace(input.Name), values)
	if err != nil {
		s.logger.Error("create ssl dns credential", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 DNS 凭据"})
		return
	}
	c.JSON(http.StatusCreated, credential)
}

// UpdateDNSCredential 更新一条 DNS API 凭据。
//
// @Summary 更新 DNS 凭据
// @Description 更新凭据名称与字段值；entries 为 null 表示保留已保存的明文值，
// @Description 提供 entries 时整体替换。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param credID path string true "凭据 ID，形如 cred_ 前缀"
// @Param body body types.SSLDNSCredentialInput true "名称与字段值"
// @Success 200 {object} types.SSLDNSCredential "更新成功，字段值已掩码"
// @Failure 400 {object} apiError "必填字段缺失"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或凭据不存在"
// @Router /api/nodes/{id}/ssl/credentials/{credID} [put]
func (s *Handler) UpdateDNSCredential(c *gin.Context) {
	nodeID, credID := c.Param("id"), c.Param("credID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	var input types.SSLDNSCredentialInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	var values map[string]string
	if input.Entries != nil {
		values = credentialValuesFromEntries(input.Entries)
		providerID := input.ProviderID
		if providerID == "" {
			credentials, err := s.store.ListSSLDNSCredentials(c.Request.Context(), nodeID)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 DNS 凭据"})
				return
			}
			for _, credential := range credentials {
				if credential.ID == credID {
					providerID = credential.ProviderID
				}
			}
		}
		if err := validateCredentialValues(providerID, values); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
	}
	credential, err := s.store.UpdateSSLDNSCredential(c.Request.Context(), nodeID, credID, strings.TrimSpace(input.Name), values)
	if errors.Is(err, storage.ErrSSLCredentialNotFound) {
		c.JSON(http.StatusNotFound, gin.H{"error": "DNS 凭据不存在"})
		return
	}
	if err != nil {
		s.logger.Error("update ssl dns credential", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 DNS 凭据"})
		return
	}
	c.JSON(http.StatusOK, credential)
}

// DeleteDNSCredential 删除一条 DNS API 凭据。
//
// @Summary 删除 DNS 凭据
// @Description 删除凭据；仍被证书或 ACME 设置引用时返回 409，需要先处理使用中的证书。
// @Description 删除凭据不影响已签发的证书。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param credID path string true "凭据 ID"
// @Success 204 "已删除"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或凭据不存在"
// @Failure 409 {object} apiError "凭据仍被证书或设置引用"
// @Router /api/nodes/{id}/ssl/credentials/{credID} [delete]
func (s *Handler) DeleteDNSCredential(c *gin.Context) {
	nodeID, credID := c.Param("id"), c.Param("credID")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	err := s.store.DeleteSSLDNSCredential(c.Request.Context(), nodeID, credID)
	switch {
	case errors.Is(err, storage.ErrSSLCredentialNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "DNS 凭据不存在"})
	case errors.Is(err, storage.ErrSSLCredentialInUse):
		c.JSON(http.StatusConflict, gin.H{"error": "凭据仍被证书或设置引用，请先处理使用中的证书"})
	case err != nil:
		s.logger.Error("delete ssl dns credential", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法删除 DNS 凭据"})
	default:
		c.Status(http.StatusNoContent)
	}
}

func credentialValuesFromEntries(entries []types.SSLDNSCredentialEntry) map[string]string {
	values := make(map[string]string, len(entries))
	for _, entry := range entries {
		value := strings.TrimSpace(entry.Value)
		if entry.FieldID != "" && value != "" {
			values[entry.FieldID] = value
		}
	}
	return values
}
