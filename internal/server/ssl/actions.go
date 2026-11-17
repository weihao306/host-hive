package ssl

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/schema"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// RenewSSLCertificate 立即续期一张证书。
//
// @Summary 立即续期证书
// @Description 排队 ssl.renew 任务（acme.sh --renew --force），续期成功后 acme.sh 按登记的
// @Description 部署路径更新证书文件并执行 nginx reload。DNS 手动验证的证书需要 TXT 记录仍然有效。
// @Description 已吊销的证书不能续期。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书已吊销，或存在未完成的证书任务"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/renew [post]
func (s *Handler) RenewSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLRenew, types.SSLOpRenew, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status == types.SSLCertRevoked {
			return nil, http.StatusConflict, "证书已吊销，不能续期"
		}
		if cert.Status == types.SSLCertIssuing {
			return nil, http.StatusConflict, "证书正在签发中"
		}
		payload := types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain,
			ECC: cert.KeyType != types.SSLKeyTypeRSA, Force: true}
		if cert.ValidationMode == types.SSLValidationDNS && cert.DNSMode == types.SSLDNSModeManual {
			payload.DNSMode = types.SSLDNSModeManual
			payload.CredentialID = cert.DNSCredentialID
		}
		return payload, 0, ""
	})
}

// ReissueSSLCertificate 使用原有签发参数重新签发同一张证书。
//
// @Summary 重新签发证书
// @Description 复用证书记录保存的签发参数重新排队 ssl.issue 任务，记录回到 issuing 状态。
// @Description 重复签发受 CA 速率限制（Let's Encrypt 同域名重复证书每周 5 张）。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书正在签发中"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/reissue [post]
func (s *Handler) ReissueSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLIssue, types.SSLOpReissue, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status == types.SSLCertIssuing {
			return nil, http.StatusConflict, "证书正在签发中"
		}
		payload, status, message := s.reissuePayload(c.Request.Context(), cert)
		if status != 0 {
			return nil, status, message
		}
		return payload, 0, ""
	}, func(cert *types.SSLCertificate) {
		// 记录回到签发中并清空旧错误，等待任务结果与证书文件上报。
		cert.Status = types.SSLCertIssuing
		cert.Error = ""
	})
}

// ContinueSSLCertificate 继续 DNS 手动验证的签发（TXT 记录已添加）。
//
// @Summary 继续手动 DNS 签发
// @Description DNS 手动验证的第二阶段：排队 ssl.issue 任务（manual_continue），
// @Description acme.sh 校验已添加的 TXT 记录并完成签发。只适用于签发中且为手动 DNS
// @Description 验证的证书。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书不是手动 DNS 验证的签发中状态"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/continue [post]
func (s *Handler) ContinueSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLIssue, types.SSLOpIssue, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status != types.SSLCertIssuing || cert.ValidationMode != types.SSLValidationDNS || cert.DNSMode != types.SSLDNSModeManual {
			return nil, http.StatusConflict, "只有手动 DNS 验证的签发中证书可以继续签发"
		}
		payload, status, message := s.reissuePayload(c.Request.Context(), cert)
		if status != 0 {
			return nil, status, message
		}
		payload.ManualContinue = true
		return payload, 0, ""
	})
}

// RevokeSSLCertificate 向 CA 吊销证书。
//
// @Summary 吊销证书
// @Description 排队 ssl.revoke 任务向 CA 吊销证书；吊销不可撤销，成功后证书状态转为
// @Description revoked，已部署的网站配置不会被自动修改。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书已吊销或尚未签发成功"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/revoke [post]
func (s *Handler) RevokeSSLCertificate(c *gin.Context) {
	s.runSSLCertAction(c, types.AgentTaskSSLRevoke, types.SSLOpRevoke, func(cert types.SSLCertificate) (any, int, string) {
		if cert.Status == types.SSLCertRevoked {
			return nil, http.StatusConflict, "证书已吊销"
		}
		if cert.Status != types.SSLCertActive {
			return nil, http.StatusConflict, "只有已签发的证书可以吊销"
		}
		return types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain,
			ECC: cert.KeyType != types.SSLKeyTypeRSA}, 0, ""
	})
}

// DeleteSSLCertificate 删除证书记录并清理节点上的证书文件。
//
// @Summary 删除证书
// @Description 删除证书记录并排队 ssl.delete 任务清理节点上的 acme.sh 证书记录与证书目录；
// @Description 已部署网站的 SSL 配置同时被清除并排队配置应用。删除只清理记录与文件，
// @Description 不向 CA 吊销。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 202 {object} sslTaskResponse "记录已删除，清理任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点或证书不存在"
// @Failure 409 {object} apiError "证书正在签发中，请先取消任务"
// @Router /api/nodes/{id}/ssl/certificates/{certID} [delete]
func (s *Handler) DeleteSSLCertificate(c *gin.Context) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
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
	if cert.Status == types.SSLCertIssuing {
		c.JSON(http.StatusConflict, gin.H{"error": "证书正在签发中，请先取消签发任务"})
		return
	}
	payload := types.SSLActionPayload{CertificateID: cert.ID, Domain: cert.Domain,
		ECC: cert.KeyType != types.SSLKeyTypeRSA}
	if err := s.store.DeleteSSLCertificate(c.Request.Context(), nodeID, certID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "无法删除证书记录"})
		return
	}
	// 已部署的网站：清除 SSL 配置并排队一次配置应用，避免 Nginx 引用已删除的证书文件。
	if len(cert.Deployments) > 0 {
		websiteIDs := deployedWebsiteIDs(cert)
		deployPayload, err := s.buildDeployPayload(c.Request.Context(), node, cert, websiteIDs, true)
		if err == nil {
			if task, _, _, qErr := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLDeploy,
				types.SSLTaskMethod(types.SSLOpUndeploy, cert.Domain), deployPayload); qErr == nil {
				_ = task
			}
		}
		// 证书记录即将删除，ssl.deploy 任务的结果回写找不到记录；网站的 SSL 配置列在这里直接清除。
		if err := s.store.ClearWebsitesSSL(c.Request.Context(), nodeID, websiteIDs); err != nil {
			s.logger.Warn("clear website ssl after cert delete", "node_id", nodeID, "error", err)
		}
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLDelete,
		types.SSLTaskMethod(types.SSLOpDelete, cert.Domain), payload)
	if err != nil {
		s.logger.Warn("queue ssl delete task", "node_id", nodeID, "cert_id", certID, "error", err)
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "deleted", "task_id": task.ID})
}

// CancelSSLCertificateTask 取消证书的未完成任务。
//
// @Summary 取消证书任务
// @Description 取消证书最近一个 ssl.* 任务：仍在排队时直接标记为已取消；本机节点正在执行的
// @Description 任务会被中断。签发任务取消后证书记录转为 failed。Agent 节点已领取执行的任务
// @Description 无法取消，返回 409。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Success 200 {object} apiStatus "已取消"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或任务不存在"
// @Failure 409 {object} apiError "任务已在执行中或已结束，无法取消"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/cancel [post]
func (s *Handler) CancelSSLCertificateTask(c *gin.Context) {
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
	if cert.TaskID == "" {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有可取消的任务"})
		return
	}
	task, err := s.store.GetAgentTask(c.Request.Context(), nodeID, cert.TaskID)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "没有可取消的任务"})
		return
	}
	if task.Status == "queued" {
		cancelled, err := s.store.CancelQueuedAgentTask(c.Request.Context(), nodeID, task.ID)
		if err != nil || !cancelled {
			c.JSON(http.StatusConflict, gin.H{"error": "任务已在执行中，无法取消"})
			return
		}
	} else if task.Status == "running" {
		if !s.cancelLocalSSLTask(task.ID) {
			c.JSON(http.StatusConflict, gin.H{"error": "任务已在执行中，无法取消"})
			return
		}
	} else {
		c.JSON(http.StatusConflict, gin.H{"error": "任务已结束，无法取消"})
		return
	}
	// 签发任务被取消：记录转为 failed，避免停留在 issuing。
	if task.Type == types.AgentTaskSSLIssue && cert.Status == types.SSLCertIssuing {
		cert.Status = types.SSLCertFailed
		cert.Error = "已取消"
		_ = s.store.UpdateSSLCertificate(c.Request.Context(), cert)
	}
	c.JSON(http.StatusOK, gin.H{"status": "cancelled"})
}

type sslTaskResponse = schema.SslTaskResponse // @name server.sslTaskResponse

// runSSLCertAction 是 renew/revoke/reissue/continue 的公共流程：读取证书、构造载荷、
// 排队任务；beforeQueue 在排队前调整证书记录（如重新签发回到 issuing）。
func (s *Handler) runSSLCertAction(c *gin.Context, taskType, op string, build func(cert types.SSLCertificate) (any, int, string), beforeQueue ...func(cert *types.SSLCertificate)) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	if !node.Acme.Installed {
		c.JSON(http.StatusConflict, gin.H{"error": "请先安装 acme.sh"})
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
	payload, status, message := build(cert)
	if status != 0 {
		c.JSON(status, gin.H{"error": message})
		return
	}
	for _, hook := range beforeQueue {
		hook(&cert)
		cert.UpdatedAt = time.Now().UTC()
		if err := s.store.UpdateSSLCertificate(c.Request.Context(), cert); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "无法更新证书记录"})
			return
		}
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, taskType, types.SSLTaskMethod(op, cert.Domain), payload)
	if err != nil {
		c.JSON(status, gin.H{"error": message})
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// queueSSLTask 按节点类型排队任务：本机节点创建本地任务并异步执行，
// Agent 节点创建 Agent 任务并唤醒长轮询。
func (s *Handler) queueSSLTask(ctx context.Context, node types.Node, taskType, method string, payload any) (storage.AgentTask, int, string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return storage.AgentTask{}, http.StatusInternalServerError, "无法生成任务载荷", err
	}
	if len(data) > 256<<10 {
		return storage.AgentTask{}, http.StatusRequestEntityTooLarge, "任务载荷超出限制", errors.New("payload too large")
	}
	params := storage.AgentTaskParams{NodeID: node.ID, Type: taskType, Method: method, Payload: string(data)}
	if node.ConnectionType == "local" {
		task, err := s.store.CreateLocalAgentTask(ctx, params)
		if err != nil {
			return storage.AgentTask{}, http.StatusInternalServerError, "无法创建任务", err
		}
		s.StartLocalTask(task)
		return task, 0, "", nil
	}
	task, err := s.store.CreateAgentTask(ctx, params)
	if err != nil {
		if errors.Is(err, storage.ErrNodeNotFound) || errors.Is(err, storage.ErrNodeInactive) {
			return storage.AgentTask{}, http.StatusNotFound, "Agent 节点不可用", err
		}
		if errors.Is(err, storage.ErrTaskPayloadTooLarge) {
			return storage.AgentTask{}, http.StatusRequestEntityTooLarge, "任务载荷超出限制", err
		}
		return storage.AgentTask{}, http.StatusInternalServerError, "无法创建任务", err
	}
	s.wakeTasks(node.ID)
	return task, 0, "", nil
}
