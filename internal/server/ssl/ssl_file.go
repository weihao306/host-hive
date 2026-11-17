package ssl

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/storage"
	"host-hive/pkg/types"
)

// 证书文件查看与下载：文件保存在节点上，控制中心按需读取后直接返回浏览器，
// 内容（含私钥）只在内存中转，不写数据库、不写任务日志。
// 本机节点同步读盘；Agent 节点通过「下发读取请求 + 唤醒长轮询 + Agent 拉取回报」
// 的通道完成，与网站连通性探测同为只读探测，不产生任务记录。

// defaultSSLCertFileWait 是等待 Agent 回报文件内容的上限，超时返回 504。
const defaultSSLCertFileWait = 20 * time.Second

// maxSSLCertFileSize 是允许读取/回报的单个证书文件大小上限（证书与私钥都是 KB 级）。
const maxSSLCertFileSize = 1 << 20

// sslFileRequest 是一次进行中的证书文件读取；result 通道在 Agent 回报或超时后关闭。
type sslFileRequest struct {
	types.AgentSSLFileRequest
	nodeID   string
	deadline time.Time
	result   chan types.AgentSSLFileResult
}

// sslFileRequests 返回内存中的读取请求登记簿（惰性创建，测试中直接构造 Server 也可用）。
func (s *Handler) sslFileRequests() map[string]*sslFileRequest {
	s.sslFileMu.Lock()
	defer s.sslFileMu.Unlock()
	if s.sslFiles == nil {
		s.sslFiles = map[string]*sslFileRequest{}
	}
	return s.sslFiles
}

// GetSSLCertificateFile 查看或下载证书目录中的一个文件。
//
// @Summary 查看/下载证书文件
// @Description 按文件列表中的名称读取节点上的证书文件并直接返回：download=1 时作为附件下载，
// @Description 否则以 text/plain 返回原文供页面查看。可读取节点已上报的全部文件
// @Description （fullchain.cer、<域名>.cer、ca.cer 与私钥 .key），内容按需从节点读取，
// @Description 控制中心不保存。本机节点同步读取；Agent 节点下发读取请求并等待回报，
// @Description Agent 离线或超时返回 504。需要管理员会话。
// @Tags SSL 证书
// @Produce json
// @Param id path string true "节点 ID"
// @Param certID path string true "证书 ID"
// @Param name query string true "文件名，必须是证书文件列表中已上报的名称"
// @Param download query string false "传 1 时以附件形式下载"
// @Success 200 {string} string "文件原文（PEM/KEY 文本）"
// @Failure 400 {object} apiError "缺少 name 参数"
// @Failure 401 {object} apiError "未登录或会话已过期"
// @Failure 404 {object} apiError "节点、证书或文件不存在"
// @Failure 500 {object} apiError "读取文件失败或文件过大"
// @Failure 504 {object} apiError "Agent 节点未响应"
// @Router /api/nodes/{id}/ssl/certificates/{certID}/file [get]
func (s *Handler) GetSSLCertificateFile(c *gin.Context) {
	nodeID, certID := c.Param("id"), c.Param("certID")
	node, ok := s.sslNode(c, nodeID)
	if !ok {
		return
	}
	name := strings.TrimSpace(c.Query("name"))
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "缺少文件名称"})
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
	entry := findSSLCertFile(cert, name)
	if entry == nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "证书文件不存在或尚未上报，请稍后刷新重试"})
		return
	}
	var content []byte
	if node.ConnectionType == "local" {
		content, err = readLocalSSLCertFile(cert, *entry)
		if err != nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "无法读取证书文件：" + err.Error()})
			return
		}
	} else {
		content, err = s.fetchAgentSSLCertFile(c, node, cert, *entry)
		if err != nil {
			status := http.StatusGatewayTimeout
			if errors.Is(err, errSSLCertFileGone) {
				status = http.StatusNotFound
			}
			c.JSON(status, gin.H{"error": err.Error()})
			return
		}
	}
	s.serveSSLCertFile(c, name, content)
}

// errSSLCertFileGone 表示 Agent 回报文件在节点上不存在或不可读。
var errSSLCertFileGone = errors.New("无法读取节点上的文件")

// findSSLCertFile 在证书已上报的文件列表中按名称精确查找。
func findSSLCertFile(cert types.SSLCertificate, name string) *types.SSLCertFile {
	for index := range cert.Files {
		if cert.Files[index].Name == name {
			return &cert.Files[index]
		}
	}
	return nil
}

// readLocalSSLCertFile 读取本机节点上的证书文件；路径来自节点上报的文件列表。
func readLocalSSLCertFile(cert types.SSLCertificate, entry types.SSLCertFile) ([]byte, error) {
	path := entry.Path
	if path == "" && cert.CertDir != "" {
		path = filepath.Join(cert.CertDir, entry.Name)
	}
	if path == "" {
		return nil, errors.New("证书目录未知")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, errors.New("文件不存在或不可读")
	}
	if info.Size() > maxSSLCertFileSize {
		return nil, errors.New("文件超出大小限制")
	}
	return os.ReadFile(path)
}

// fetchAgentSSLCertFile 向 Agent 节点下发一次文件读取请求并等待回报：
// 请求登记在内存中，通过任务长轮询的唤醒信号让 Agent 立即拉取，不写任务日志。
func (s *Handler) fetchAgentSSLCertFile(c *gin.Context, node types.Node, cert types.SSLCertificate, entry types.SSLCertFile) ([]byte, error) {
	wait := s.FileWait
	if wait <= 0 {
		wait = defaultSSLCertFileWait
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return nil, errors.New("无法生成读取请求")
	}
	request := &sslFileRequest{
		AgentSSLFileRequest: types.AgentSSLFileRequest{
			ID:     "req_" + hex.EncodeToString(raw[:]),
			CertID: cert.ID, Domain: cert.Domain,
			ECC: cert.KeyType != types.SSLKeyTypeRSA, CertDir: cert.CertDir,
			File: entry.Name, Path: entry.Path,
		},
		nodeID:   node.ID,
		deadline: time.Now().Add(wait),
		result:   make(chan types.AgentSSLFileResult, 1),
	}
	requests := s.sslFileRequests()
	s.sslFileMu.Lock()
	// 顺带清理已过期的请求，避免 Agent 长时间离线时登记簿膨胀。
	now := time.Now()
	for id, pending := range requests {
		if pending.deadline.Before(now) {
			delete(requests, id)
		}
	}
	requests[request.ID] = request
	s.sslFileMu.Unlock()
	// 唤醒长轮询中的 Agent：领取请求没有任务时也会顺带拉取文件读取请求。
	s.wakeTasks(node.ID)
	defer func() {
		s.sslFileMu.Lock()
		delete(requests, request.ID)
		s.sslFileMu.Unlock()
	}()

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case result := <-request.result:
		if !result.Found {
			message := strings.TrimSpace(result.Error)
			if message == "" {
				message = "文件不存在或不可读"
			}
			return nil, fmt.Errorf("%w：%s", errSSLCertFileGone, message)
		}
		return []byte(result.Content), nil
	case <-timer.C:
		return nil, errors.New("节点未响应，请确认 Agent 在线后重试")
	case <-c.Request.Context().Done():
		return nil, errors.New("请求已取消")
	}
}

// serveSSLCertFile 按查看/下载返回文件内容。
func (s *Handler) serveSSLCertFile(c *gin.Context, name string, content []byte) {
	if c.Query("download") == "1" {
		c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
		c.Data(http.StatusOK, "application/octet-stream", content)
		return
	}
	c.Data(http.StatusOK, "text/plain; charset=utf-8", content)
}

// listAgentSSLFiles 返回 Agent 需要读取的证书文件请求。
//
// @Summary Agent 读取证书文件请求
// @Description 返回凭据所属节点进行中的证书文件读取请求；Agent 在每轮任务长轮询返回后
// @Description 和每次心跳后拉取，读取本机文件后用结果接口回报。请求只存在于控制中心内存，
// @Description 超时后自动作废，不产生任务记录。
// @Tags Agent 上报
// @Produce json
// @Success 200 {object} agentSSLFileListResponse "待读取的证书文件请求列表"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/ssl/files [get]
func (s *Handler) ListAgentFiles(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	requests := s.sslFileRequests()
	now := time.Now()
	pending := make([]types.AgentSSLFileRequest, 0)
	s.sslFileMu.Lock()
	for id, request := range requests {
		if request.deadline.Before(now) {
			delete(requests, id)
			continue
		}
		if request.nodeID == nodeID {
			pending = append(pending, request.AgentSSLFileRequest)
		}
	}
	s.sslFileMu.Unlock()
	c.JSON(http.StatusOK, gin.H{"requests": pending})
}

type agentSSLFileListResponse struct {
	Requests []types.AgentSSLFileRequest `json:"requests"`
} // @name server.agentSSLFileListResponse

// reportAgentSSLFiles 接收 Agent 回报的证书文件内容。
//
// @Summary Agent 上报证书文件内容
// @Description Agent 读取本机证书文件后批量回报内容；控制中心把内容转交给等待中的
// @Description 查看/下载请求，只在内存中转，不写数据库。ID 不存在或已超时的结果被忽略。
// @Description 单次最多 50 条，单条内容上限 1 MiB。只能回报凭据所属节点的请求。
// @Tags Agent 上报
// @Accept json
// @Produce json
// @Param body body agentSSLFileReportRequest true "文件读取结果列表"
// @Success 200 {object} apiStatus
// @Failure 400 {object} apiError "请求体不是合法的结果列表，或超出数量/大小限制"
// @Failure 401 {object} apiError "Agent 凭据无效"
// @Security AgentBearer
// @Router /api/agent/ssl/files [put]
func (s *Handler) ReportAgentFiles(c *gin.Context) {
	nodeID, err := s.store.AgentNode(c.Request.Context(), httpguard.Bearer(c))
	if err != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid agent credential"})
		return
	}
	var request struct {
		Results []types.AgentSSLFileResult `json:"results"`
	}
	if c.ShouldBindJSON(&request) != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid file report"})
		return
	}
	if len(request.Results) > 50 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "too many file results"})
		return
	}
	for _, result := range request.Results {
		if len(result.Content) > maxSSLCertFileSize {
			c.JSON(http.StatusBadRequest, gin.H{"error": "file content too large"})
			return
		}
	}
	requests := s.sslFileRequests()
	s.sslFileMu.Lock()
	for _, result := range request.Results {
		pending, ok := requests[result.ID]
		if !ok || pending.nodeID != nodeID {
			continue
		}
		delete(requests, result.ID)
		select {
		case pending.result <- result:
		default:
		}
	}
	s.sslFileMu.Unlock()
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

type agentSSLFileReportRequest struct {
	Results []types.AgentSSLFileResult `json:"results"`
} // @name server.agentSSLFileReportRequest
