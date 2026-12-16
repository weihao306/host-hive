package ssl

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/respond"
	"host-hive/internal/storage"
	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// DeploySSLCertificate 把证书部署到网站。
//
// @Summary 部署证书到网站
// @Description 把证书部署到指定网站：server 块追加 443 监听与 ssl_certificate 指令，
// @Description 本机节点先 nginx -t 再 reload，Agent 节点排队 ssl.deploy 任务，均返回 202。
// @Description 网站必须与证书域名匹配且未使用自定义配置文件；证书必须已签发成功。
// @Description 部署后请确认防火墙已放行 443 端口。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Param body body types.SSLDeployInput true "要部署的网站 ID 列表"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 400 {object} apiError "网站与证书域名不匹配，或使用自定义配置文件"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或网站不存在"
// @Failure 409 {object} apiError "证书尚未签发成功"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/deploy [post]
func (s *Handler) DeploySSLCertificate(c *gin.Context) {
	s.deploySSLCertificate(c, false)
}

// UndeploySSLCertificate 取消网站上的证书部署。
//
// @Summary 取消部署证书
// @Description 清除指定网站的 SSL 配置并重新应用 Nginx 配置（移除 443 监听与证书指令），
// @Description 本机节点同步校验后 reload，Agent 节点排队 ssl.deploy（undeploy）任务。
// @Description 需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Param body body types.SSLDeployInput true "要取消部署的网站 ID 列表"
// @Success 202 {object} sslTaskResponse "任务已受理"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或网站不存在"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/undeploy [post]
func (s *Handler) UndeploySSLCertificate(c *gin.Context) {
	s.deploySSLCertificate(c, true)
}

func (s *Handler) deploySSLCertificate(c *gin.Context, undeploy bool) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	cert, err := s.store.GetSSLCertificate(c.Request.Context(), nodeID, certID)
	if errors.Is(err, storage.ErrSSLCertNotFound) {
		respond.Error(c, http.StatusNotFound, "证书不存在")
		return
	}
	if err != nil {
		respond.Error(c, http.StatusInternalServerError, "无法读取证书")
		return
	}
	if !undeploy && cert.Status != types.SSLCertActive {
		respond.Error(c, http.StatusConflict, "证书尚未签发成功，不能部署")
		return
	}
	var input types.SSLDeployInput
	if err := c.ShouldBindJSON(&input); err != nil || len(input.WebsiteIDs) == 0 {
		respond.Error(c, http.StatusBadRequest, "请选择要操作的网站")
		return
	}
	payload, err := s.buildDeployPayload(c.Request.Context(), node, cert, input.WebsiteIDs, undeploy)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, storage.ErrWebsiteNotFound) {
			status = http.StatusNotFound
		}
		respond.Error(c, status, err.Error())
		return
	}
	// 排队前把部署状态标记为 pending，任务结果回写 applied/failed。
	deployments := cert.Deployments
	if undeploy {
		filtered := make([]types.SSLDeployment, 0, len(deployments))
		for _, deployment := range deployments {
			if !slices.Contains(input.WebsiteIDs, deployment.WebsiteID) {
				filtered = append(filtered, deployment)
			}
		}
		deployments = filtered
	} else {
		for _, websiteID := range input.WebsiteIDs {
			site := findWebsiteByID(payload.Websites, websiteID)
			deployments = append(deployments, types.SSLDeployment{WebsiteID: websiteID,
				Domain: site.Domain, Target: site.Target, Status: types.SSLDeployPending})
		}
	}
	if err := s.store.SetSSLCertDeployments(c.Request.Context(), nodeID, certID, deployments); err != nil {
		s.logger.Error("mark ssl deployments pending", "error", err)
	}
	op := types.SSLOpDeploy
	if undeploy {
		op = types.SSLOpUndeploy
	}
	task, status, message, err := s.queueSSLTask(c.Request.Context(), node, types.AgentTaskSSLDeploy,
		types.SSLTaskMethod(op, cert.Domain), payload)
	if err != nil {
		respond.Error(c, status, message)
		return
	}
	c.JSON(http.StatusAccepted, gin.H{"status": "accepted", "task_id": task.ID})
}

// buildDeployPayload 校验部署目标并构造 ssl.deploy 载荷：Websites 是应用后的
// 完整期望网站列表（部署时已写入 SSL 配置，取消部署时已清除）。
func (s *Handler) buildDeployPayload(ctx context.Context, node types.Node, cert types.SSLCertificate, websiteIDs []string, undeploy bool) (types.SSLDeployPayload, error) {
	websites, err := s.store.ListWebsites(ctx, node.ID)
	if err != nil {
		return types.SSLDeployPayload{}, errors.New("无法读取网站数据")
	}
	if !undeploy && !node.Nginx.Installed {
		return types.SSLDeployPayload{}, errors.New("请先安装 Nginx")
	}
	ssl := types.WebsiteSSL{}
	if !undeploy {
		certDir := cert.CertDir
		if certDir == "" {
			home := node.Acme.Home
			if home == "" {
				home = "/root/.acme.sh"
			}
			certDir = filepath.Join(home, types.AcmeCertDirName(cert.Domain, cert.KeyType != types.SSLKeyTypeRSA))
		}
		ssl = types.WebsiteSSL{Enabled: true, CertID: cert.ID,
			CertPath: filepath.Join(certDir, "fullchain.cer"),
			KeyPath:  filepath.Join(certDir, types.AcmeKeyFileName(cert.Domain))}
	}
	selected := map[string]bool{}
	for _, id := range websiteIDs {
		selected[id] = true
	}
	matched := 0
	for index := range websites {
		if !selected[websites[index].ID] {
			continue
		}
		matched++
		site := &websites[index]
		if undeploy {
			site.SSL = types.WebsiteSSL{}
			continue
		}
		if !types.SSLCertificateMatchesDomain(cert.Domain, cert.AltDomains, site.Domain) {
			return types.SSLDeployPayload{}, fmt.Errorf("网站 %s 的域名不在证书覆盖范围内", site.Domain)
		}
		if websiteops.HasCustomConfig(*site) {
			return types.SSLDeployPayload{}, fmt.Errorf("网站 %s 使用自定义配置文件，需要手工引用证书路径", site.Domain)
		}
		site.SSL = ssl
	}
	if matched != len(websiteIDs) {
		return types.SSLDeployPayload{}, storage.ErrWebsiteNotFound
	}
	return types.SSLDeployPayload{CertificateID: cert.ID, Domain: cert.Domain,
		Undeploy: undeploy, WebsiteIDs: websiteIDs, Websites: websites}, nil
}
