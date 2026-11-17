package ssl

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/schema"
	"host-hive/pkg/types"
)

// InstallAcme 在线安装 acme.sh 并注册 ACME 账户。
//
// @Summary 安装 acme.sh
// @Description 排队 acme.install 任务：通过 curl https://get.acme.sh 在线安装，注册账户
// @Description（ZeroSSL 附带 EAB 凭据）并写入每天 00:32 的续期 cron。本机节点由控制中心
// @Description 异步执行，Agent 节点由 Agent 领取执行，进度与输出在「任务日志」查看。
// @Description 目前只支持在线安装，离线安装（上传 tar.gz）尚未实现。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLAcmeInstallInput true "安装参数"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 400 {object} apiError "邮箱或 CA 参数非法，或选择了未支持的离线安装"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "acme.sh 已安装"
// @Router /api/nodes/{id}/ssl/acme/install [post]
func (s *Handler) InstallAcme(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "acme.sh 已安装"})
		return
	}
	var input types.SSLAcmeInstallInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	if input.InstallPath == "" {
		input.InstallPath = types.AcmeInstallOnline
	}
	if input.InstallPath != types.AcmeInstallOnline {
		c.JSON(http.StatusBadRequest, gin.H{"error": "离线安装即将支持，目前仅支持在线安装"})
		return
	}
	email := strings.TrimSpace(input.Email)
	if !sslEmailPattern.MatchString(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账户邮箱无效"})
		return
	}
	ca := input.CA
	if ca == "" {
		ca = types.AcmeCALetsEncrypt
	}
	if ca != types.AcmeCALetsEncrypt && ca != types.AcmeCAZeroSSL {
		c.JSON(http.StatusBadRequest, gin.H{"error": "证书机构只支持 letsencrypt 或 zerossl"})
		return
	}
	setting, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	if ca == types.AcmeCAZeroSSL && setting.EABHmac == "" && strings.TrimSpace(input.EABHmac) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ZeroSSL 需要先在「ACME 设置」中配置 EAB"})
		return
	}
	// 安装请求中提供的 EAB 只用于本次注册，不落任务载荷；持久化载荷在领取/执行时注入。
	payload := types.AcmeInstallPayload{InstallPath: input.InstallPath, Email: email, CA: ca}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskAcmeInstall,
		types.SSLTaskMethod(types.SSLOpInstall, ""), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	// 请求中直接提供的 EAB 立即保存到节点设置，供任务执行时注入。
	if strings.TrimSpace(input.EABHmac) != "" && setting.EABHmac == "" {
		setting.EABKid, setting.EABHmac = strings.TrimSpace(input.EABKid), strings.TrimSpace(input.EABHmac)
		setting.Email, setting.DefaultCA = email, ca
		if err := s.store.SaveSSLSetting(c.Request.Context(), setting); err != nil {
			s.logger.Error("save ssl setting from install", "node_id", nodeID, "error", err)
		}
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// UpgradeAcme 升级节点上的 acme.sh。
//
// @Summary 升级 acme.sh
// @Description 排队 acme.upgrade 任务（acme.sh --upgrade），输出在「任务日志」查看。
// @Description 需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "acme.sh 未安装"
// @Router /api/nodes/{id}/ssl/acme/upgrade [post]
func (s *Handler) UpgradeAcme(c *gin.Context) {
	s.runAcmeTask(c, types.AgentTaskAcmeUpgrade, types.SSLOpUpgrade, nil)
}

// RenewCheckAcme 立即执行一次续期检查。
//
// @Summary 立即续期检查
// @Description 排队 acme.renew_check 任务（acme.sh --cron）：检查全部证书的到期时间，
// @Description 对满足续期条件的证书执行续期。与每天 00:32 的 cron 执行内容相同。
// @Description 需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Failure 409 {object} apiError "acme.sh 未安装"
// @Router /api/nodes/{id}/ssl/acme/renew-check [post]
func (s *Handler) RenewCheckAcme(c *gin.Context) {
	s.runAcmeTask(c, types.AgentTaskAcmeRenewCheck, types.SSLOpRenewChk, nil)
}

// runAcmeTask 是 acme.* 环境任务的公共排队流程；payload 为 nil 时使用空载荷。
func (s *Handler) runAcmeTask(c *gin.Context, taskType, op string, payload any) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "请先安装 acme.sh"})
		return
	}
	if payload == nil {
		payload = struct{}{}
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, taskType, types.SSLTaskMethod(op, ""), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// GetSSLSettings 返回节点的 ACME 设置。
//
// @Summary 获取 ACME 设置
// @Description 返回节点独立保存的 ACME 环境设置：账户邮箱、默认 CA 与密钥类型、
// @Description 默认验证方式、自动续期与 DNS 凭据引用。EAB HMAC 不回传，只返回 has_eab。
// @Description 没有保存过时返回默认值。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Success 200 {object} types.SSLSetting
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/settings [get]
func (s *Handler) GetSSLSettings(c *gin.Context) {
	nodeID := c.Param("id")
	if _, ok := s.sslNode(c, nodeID); !ok {
		return
	}
	setting, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	c.JSON(http.StatusOK, redactSSLSetting(setting))
}

// SaveSSLSettings 保存节点的 ACME 设置。
//
// @Summary 保存 ACME 设置
// @Description 保存节点独立的一份 ACME 环境设置；EAB HMAC 留空表示沿用已保存的值。
// @Description acme.sh 已安装时同时排队 acme.settings 任务，在节点上注册账户并设置默认 CA，
// @Description 响应携带 task_id。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLSettingInput true "设置内容"
// @Success 200 {object} sslSettingsResponse "已保存；acme.sh 已安装时携带 task_id"
// @Failure 400 {object} apiError "邮箱、CA、密钥类型或续期阈值非法"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或引用的 DNS 凭据不存在"
// @Router /api/nodes/{id}/ssl/settings [put]
func (s *Handler) SaveSSLSettings(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	var input types.SSLSettingInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	current, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	email := strings.TrimSpace(input.Email)
	if email != "" && !sslEmailPattern.MatchString(email) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "账户邮箱无效"})
		return
	}
	ca := input.DefaultCA
	if ca == "" {
		ca = types.AcmeCALetsEncrypt
	}
	if ca != types.AcmeCALetsEncrypt && ca != types.AcmeCAZeroSSL {
		c.JSON(http.StatusBadRequest, gin.H{"error": "证书机构只支持 letsencrypt 或 zerossl"})
		return
	}
	keyType := input.DefaultKeyType
	if keyType == "" {
		keyType = types.SSLKeyTypeECC
	}
	if keyType != types.SSLKeyTypeECC && keyType != types.SSLKeyTypeRSA {
		c.JSON(http.StatusBadRequest, gin.H{"error": "密钥类型只支持 ecc 或 rsa"})
		return
	}
	validation := input.DefaultValidation
	if validation == "" {
		validation = types.SSLValidationHTTPAuto
	}
	switch validation {
	case types.SSLValidationHTTPAuto, types.SSLValidationWebroot, types.SSLValidationStandalone, types.SSLValidationDNS:
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": "默认验证方式无效"})
		return
	}
	renewDays := input.RenewDays
	if renewDays == 0 {
		renewDays = current.RenewDays
	}
	if renewDays < 1 || renewDays > 89 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "续期阈值必须在 1-89 天之间"})
		return
	}
	if input.DNSCredentialID != "" {
		if _, err := s.store.GetDNSCredentialSecret(c.Request.Context(), nodeID, input.DNSCredentialID); err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "DNS API 凭据不存在"})
			return
		}
	}
	autoRenew := current.AutoRenew
	if input.AutoRenew != nil {
		autoRenew = *input.AutoRenew
	}
	setting := types.SSLSetting{
		NodeID: nodeID, Email: email, DefaultCA: ca, DefaultKeyType: keyType,
		EABKid: strings.TrimSpace(input.EABKid), EABHmac: strings.TrimSpace(input.EABHmac),
		DefaultValidation: validation, DefaultHTTPMode: input.DefaultHTTPMode,
		DNSProviderID: input.DNSProviderID, DNSCredentialID: input.DNSCredentialID,
		AutoRenew: autoRenew, RenewDays: renewDays,
	}
	if ca == types.AcmeCAZeroSSL && setting.EABHmac == "" && current.EABHmac == "" && strings.TrimSpace(input.EABHmac) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "ZeroSSL 需要填写 EAB Key ID 与 HMAC Key"})
		return
	}
	if err := s.store.SaveSSLSetting(c.Request.Context(), setting); err != nil {
		s.logger.Error("save ssl setting", "node_id", nodeID, "error", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法保存 ACME 设置"})
		return
	}
	saved, err := s.store.GetSSLSetting(c.Request.Context(), nodeID)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法读取 ACME 设置"})
		return
	}
	response := sslSettingsResponse{Setting: redactSSLSetting(saved)}
	// acme.sh 已安装：把账户注册与默认 CA 下发到节点。
	if node.Acme.Installed {
		payload := types.AcmeSettingsPayload{Email: saved.Email, CA: saved.DefaultCA}
		task, _, _, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskAcmeSettings,
			types.SSLTaskMethod(types.SSLOpSettings, ""), payload)
		if err != nil {
			s.logger.Warn("queue acme settings task", "node_id", nodeID, "error", err)
		} else {
			response.TaskID = task.ID
		}
	}
	c.JSON(http.StatusOK, response)
}

type sslSettingsResponse = schema.SslSettingsResponse // @name server.sslSettingsResponse

// redactSSLSetting 隐藏 EAB HMAC 明文，只保留 has_eab 标记。
func redactSSLSetting(setting types.SSLSetting) types.SSLSetting {
	setting.HasEAB = setting.EABHmac != ""
	setting.EABHmac = ""
	return setting
}
