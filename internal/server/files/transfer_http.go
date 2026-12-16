// 本文件是复制与移动的接口入口：解析请求、预检、创建作业和读取作业状态。
package files

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/internal/server/httpguard"
	"host-hive/internal/server/respond"
	"host-hive/pkg/types"
)

func bindFileTransfer(c *gin.Context) (types.FileTransferInput, bool) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10)
	var input types.FileTransferInput
	if err := c.ShouldBindJSON(&input); err != nil {
		respond.Error(c, 400, "请求格式无效或超过 64 KiB 上限")
		return input, false
	}
	input.Action = strings.ToLower(strings.TrimSpace(input.Action))
	input.Conflict = strings.TrimSpace(input.Conflict)
	input.Destination = strings.TrimSpace(input.Destination)
	return input, true
}

// PreviewFileTransfer validates source paths, the destination and mount boundaries without changing files.
// @Summary 预检文件复制或移动
// @Description 校验最多 64 个来源和目标目录，扫描目录最多 20 万项并返回同名目标、递归大小、跨挂载点与敏感目录提示。移动返回网站和证书旧路径引用；不修改文件。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileTransferInput true "复制/移动预检参数"
// @Success 200 {object} types.FileTransferPreview "预检结果"
// @Failure 400 {object} apiError "参数或路径无效"
// @Failure 403 {object} apiError "Origin、白名单或只读路径拒绝"
// @Failure 404 {object} apiError "节点或来源不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 操作超时"
// @Router /api/nodes/{id}/files/transfers/preflight [post]
func (s *Handler) PreviewFileTransfer(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := bindFileTransfer(c)
	if !ok {
		return
	}
	_, preview, ok := s.prepareFileTransfer(c, node.ID, input)
	if !ok {
		return
	}
	c.JSON(200, preview)
}

// TransferFiles starts a node-local background copy or move job and returns real counters for polling.
// @Summary 开始文件复制或移动
// @Description 在本机或 Agent 节点按请求顺序执行最多 64 项复制/移动，失败即停止且不回滚。复制保留隐藏项、空目录和符号链接自身；覆盖仅支持普通文件。跨挂载点移动采用复制后删除，Agent 轮询结果不明时不得自动重试。要求同源 Origin。
// @Tags 文件
// @Accept json
// @Produce json
// @Param id path string true "节点 ID"
// @Param body body types.FileTransferInput true "复制/移动参数"
// @Success 202 {object} types.FileTransfer "已开始的转移作业"
// @Failure 400 {object} apiError "参数无效或敏感路径未确认"
// @Failure 403 {object} apiError "Origin、白名单或只读路径拒绝"
// @Failure 404 {object} apiError "节点或来源不存在"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 操作超时"
// @Router /api/nodes/{id}/files/transfers [post]
func (s *Handler) TransferFiles(c *gin.Context) {
	if !httpguard.RequireSameOrigin(c) {
		return
	}
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	input, ok := bindFileTransfer(c)
	if !ok {
		return
	}
	targets, preview, ok := s.prepareFileTransfer(c, node.ID, input)
	if !ok {
		return
	}
	if preview.RequiresConfirmation && input.Confirm != map[string]string{"copy": fileTransferConfirmCopy, "move": fileTransferConfirmMove}[input.Action] {
		respond.Error(c, 400, "包含敏感路径，请输入对应的大写 COPY 或 MOVE 完成二次确认")
		return
	}
	if preview.CrossMount && input.Action == "move" && !input.CrossMount {
		respond.Error(c, 400, "跨挂载点移动需确认复制后删除，请重新预检")
		return
	}
	if err := s.ensureTransfers(); err != nil {
		respond.Error(c, 503, "文件服务已关闭")
		return
	}
	id, err := newFileID()
	if err != nil {
		respond.Error(c, 500, "无法创建转移作业")
		return
	}
	entriesTotal := int64(0)
	for _, target := range targets {
		if input.Action == "move" && !target.crossMount {
			entriesTotal++
		} else {
			entriesTotal += target.entries
		}
	}
	websites, certificates := preview.AffectedWebsites, preview.AffectedCertificates
	ctx, cancel := context.WithCancel(context.Background())
	settings, err := s.fileSettingsFor(c, node.ID)
	if err != nil {
		cancel()
		respond.Error(c, 500, "无法读取文件设置")
		return
	}
	job := &fileTransferJob{state: types.FileTransfer{ID: id, NodeID: node.ID, Action: input.Action, Destination: filepath.Clean(input.Destination), Conflict: input.Conflict, Status: "running", Total: len(targets), Completed: []string{}, Skipped: []string{}, Remaining: append([]string(nil), normalizeTransferPathsMust(input.Paths)...), EntriesTotal: entriesTotal, AffectedWebsites: websites, AffectedCertificates: certificates}, targets: targets, ctx: ctx, cancel: cancel, settings: settings}
	if job.state.Conflict == "" {
		job.state.Conflict = "keep_both"
	}
	if err := s.transfers.start(id, job, func() {
		defer cancel()
		s.runFileTransfer(job, input)
	}); err != nil {
		cancel()
		if errors.Is(err, errJobLimit) {
			respond.Error(c, http.StatusTooManyRequests, "复制与移动作业数量已达上限，请稍后再试")
			return
		}
		respond.Error(c, 503, "文件服务已关闭")
		return
	}
	c.JSON(http.StatusAccepted, job.snapshot())
}

// GetFileTransfer returns the current node-local transfer status.
// @Summary 读取文件复制或移动状态
// @Description 返回后台复制/移动作业的真实已处理项、字节数与部分失败结果；完成后保留 10 分钟。Agent 操作结果不明时不可自动重试。
// @Tags 文件
// @Produce json
// @Param id path string true "节点 ID"
// @Param transferID path string true "转移作业 ID"
// @Success 200 {object} types.FileTransfer "转移状态"
// @Failure 404 {object} apiError "节点或作业不存在或已过期"
// @Failure 503 {object} apiError "Agent 文件通道未连接"
// @Failure 504 {object} apiError "Agent 操作超时"
// @Router /api/nodes/{id}/files/transfers/{transferID} [get]
func (s *Handler) GetFileTransfer(c *gin.Context) {
	node, ok := s.fileNode(c, c.Param("id"))
	if !ok {
		return
	}
	job := s.transferByID(node.ID, c.Param("transferID"))
	if job == nil {
		respond.Error(c, 404, "转移作业不存在或已过期")
		return
	}
	c.JSON(200, job.snapshot())
}
