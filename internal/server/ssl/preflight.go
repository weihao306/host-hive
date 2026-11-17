package ssl

import (
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"

	"github.com/gin-gonic/gin"

	websiteops "host-hive/internal/system/website"
	"host-hive/pkg/types"
)

// SSLPreflight 执行签发前预检。
//
// @Summary 签发预检
// @Description 按验证方式检查签发条件：域名格式、acme.sh 环境、DNS 解析（A 记录）、
// @Description Nginx 运行状态与匹配站点等。DNS 解析失败只产生 warn（离线环境不阻断），
// @Description 其余硬性条件失败时 passed 为 false。需要管理员会话。
// @Tags SSL 证书
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.SSLPreflightInput true "预检参数"
// @Success 200 {object} types.SSLPreflightResult
// @Failure 400 {object} apiError "请求格式无效"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点不存在"
// @Router /api/nodes/{id}/ssl/preflight [post]
func (s *Handler) SSLPreflight(c *gin.Context) {
	nodeID := c.Param("id")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	var input types.SSLPreflightInput
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效"})
		return
	}
	domain := strings.ToLower(strings.TrimSpace(input.Domain))
	checks := []types.SSLPreflightCheck{}
	passed := true
	add := func(name, status, detail string) {
		if status == types.SSLPreflightFail {
			passed = false
		}
		checks = append(checks, types.SSLPreflightCheck{Name: name, Status: status, Detail: detail})
	}
	if !sslDomainPattern.MatchString(domain) {
		add("域名", types.SSLPreflightFail, "域名无效")
		c.JSON(http.StatusOK, types.SSLPreflightResult{Passed: false, Checks: checks})
		return
	}
	add("域名", types.SSLPreflightPass, domain)
	if node.Acme.Installed {
		detail := "acme.sh " + node.Acme.Version
		if node.Acme.CAName != "" {
			detail += " · CA " + node.Acme.CAName
		}
		add("acme.sh 环境", types.SSLPreflightPass, detail)
	} else {
		add("acme.sh 环境", types.SSLPreflightFail, "未检测到 acme.sh，请先安装")
	}
	// DNS 解析只作为参考：离线或内网环境解析失败不阻断签发。
	if !strings.HasPrefix(domain, "*.") {
		ips, err := net.LookupHost(domain)
		switch {
		case err != nil:
			add("DNS 解析", types.SSLPreflightWarn, "无法解析域名（离线环境可忽略），HTTP 验证要求域名指向本节点")
		case node.IP != "" && slices.Contains(ips, node.IP):
			add("DNS 解析", types.SSLPreflightPass, fmt.Sprintf("A 记录 %s → %s，与本节点地址一致", domain, node.IP))
		default:
			add("DNS 解析", types.SSLPreflightWarn, fmt.Sprintf("A 记录 %s → %s，与本节点地址 %s 不一致", domain, strings.Join(ips, ", "), node.IP))
		}
	}
	mode := input.ValidationMode
	switch mode {
	case types.SSLValidationHTTPAuto:
		if node.Nginx.Installed && node.Nginx.Running {
			detail := "Nginx 运行中"
			if node.Nginx.Version != "" {
				detail += "（" + node.Nginx.Version + "）"
			}
			add("Nginx", types.SSLPreflightPass, detail)
		} else {
			add("Nginx", types.SSLPreflightFail, "HTTP 验证要求 Nginx 正在运行")
		}
		websites, err := s.store.ListWebsites(c.Request.Context(), nodeID)
		if err != nil {
			add("匹配站点", types.SSLPreflightFail, "无法读取网站数据")
			break
		}
		site := findWebsiteByDomain(websites, domain)
		switch {
		case site == nil:
			add("匹配站点", types.SSLPreflightFail, "节点上没有域名为 "+domain+" 的网站，请先创建或改用其他验证方式")
		case !site.Enabled:
			add("匹配站点", types.SSLPreflightFail, "网站 "+domain+" 已停用，请先启用")
		case websiteops.HasCustomConfig(*site):
			add("匹配站点", types.SSLPreflightFail, "网站 "+domain+" 使用自定义配置文件，不能自动写入 challenge location")
		default:
			add("匹配站点", types.SSLPreflightPass, "站点 "+domain+" 已启用")
		}
	case types.SSLValidationWebroot, types.SSLValidationStandalone:
		if node.Nginx.Running && mode == types.SSLValidationStandalone {
			add("端口占用", types.SSLPreflightWarn, "Nginx 正在运行，standalone 模式临时监听 80 端口可能冲突，建议签发前停止 Nginx")
		} else {
			add("端口占用", types.SSLPreflightPass, "无冲突")
		}
	case types.SSLValidationDNS:
		add("DNS 验证", types.SSLPreflightPass, "无需开放 80 端口，凭据在签发时校验")
	default:
		add("验证方式", types.SSLPreflightFail, "不支持的验证方式")
	}
	c.JSON(http.StatusOK, types.SSLPreflightResult{Passed: passed, Checks: checks})
}
