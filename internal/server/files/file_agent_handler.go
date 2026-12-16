package files

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"host-hive/pkg/types"
)

type agentFileSettingsKey struct{}

// AgentFileHandler reuses the local file implementation on the destination host.
// Each connection owns its uploads and archives.
type AgentFileHandler struct {
	server *Handler
	router *gin.Engine
}

func NewAgentFileHandler() *AgentFileHandler {
	// Agent 端自己持有打包与复制移动作业，登记表与控制中心一样在构造时创建。
	s := &Handler{archives: newArchiveRegistry(), transfers: newTransferRegistry()}
	r := gin.New()
	r.Use(gin.Recovery())
	r.GET("/api/nodes/:id/files", s.ListFiles)
	r.GET("/api/nodes/:id/files/stat", s.GetFileStat)
	r.POST("/api/nodes/:id/files", s.CreateFile)
	r.PUT("/api/nodes/:id/files", s.RenameFile)
	r.PUT("/api/nodes/:id/files/permissions", s.UpdateFilePermissions)
	r.DELETE("/api/nodes/:id/files", s.DeleteFiles)
	r.POST("/api/nodes/:id/files/delete/preflight", s.PreviewFileDelete)
	r.POST("/api/nodes/:id/files/transfers/preflight", s.PreviewFileTransfer)
	r.POST("/api/nodes/:id/files/transfers", s.TransferFiles)
	r.GET("/api/nodes/:id/files/transfers/:transferID", s.GetFileTransfer)
	r.GET("/api/nodes/:id/files/download", s.DownloadFile)
	r.POST("/api/nodes/:id/files/archives", s.CreateFileArchive)
	r.GET("/api/nodes/:id/files/archives/:archiveID", s.GetFileArchive)
	r.GET("/api/nodes/:id/files/archives/:archiveID/download", s.DownloadFileArchive)
	r.DELETE("/api/nodes/:id/files/archives/:archiveID", s.DeleteFileArchive)
	r.GET("/api/nodes/:id/files/settings", s.GetFileSettings)
	r.POST("/api/nodes/:id/files/directories", s.CreateFileDirectory)
	r.POST("/api/nodes/:id/files/uploads", s.CreateFileUpload)
	r.GET("/api/nodes/:id/files/uploads/:uploadID", s.GetFileUpload)
	r.PUT("/api/nodes/:id/files/uploads/:uploadID", s.WriteFileUpload)
	r.POST("/api/nodes/:id/files/uploads/:uploadID/complete", s.CompleteFileUpload)
	r.DELETE("/api/nodes/:id/files/uploads/:uploadID", s.CancelFileUpload)
	return &AgentFileHandler{server: s, router: r}
}

func (h *AgentFileHandler) Close() {
	h.server.Close()
}

type fileChannelWriter struct {
	header http.Header
	status int
	bytes.Buffer
}

func (w *fileChannelWriter) Header() http.Header { return w.header }
func (w *fileChannelWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}
func (w *fileChannelWriter) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = 200
	}
	return w.Buffer.Write(data)
}

func (h *AgentFileHandler) Execute(ctx context.Context, input types.FileChannelRequest) types.FileChannelResponse {
	u, err := url.ParseRequestURI(input.Path)
	if err != nil || u.IsAbs() || u.Path != "/api/nodes/local/files" && !strings.HasPrefix(u.Path, "/api/nodes/local/files/") || len(input.Data) > uploadChunkSize {
		return types.FileChannelResponse{Status: 400, Data: []byte(`{"error":"invalid file request"}`)}
	}
	ctx = context.WithValue(ctx, agentFileSettingsKey{}, input.Settings)
	request, err := http.NewRequestWithContext(ctx, input.Method, "http://agent.local"+input.Path, bytes.NewReader(input.Data))
	if err != nil {
		return types.FileChannelResponse{Status: 400}
	}
	request.Header.Set("Origin", "http://agent.local")
	request.Header.Set("Content-Type", "application/json")
	if input.Download != nil {
		if input.Download.ReleaseArchive {
			request.Header.Set("X-Host-Hive-Archive-Keep", strconv.FormatBool(input.Download.KeepArchive))
		}
		if input.Download.ReleaseArchive {
			request.Header.Set("X-Host-Hive-Archive-Transfer", input.Download.ArchiveTransfer)
			request.Header.Set("X-Host-Hive-Archive-Release", "1")
		} else if input.Download.ArchiveTransfer != "" {
			request.Header.Set("X-Host-Hive-Download-Offset", strconv.FormatInt(input.Download.Offset, 10))
			request.Header.Set("X-Host-Hive-Download-Limit", strconv.FormatInt(input.Download.Limit, 10))
			request.Header.Set("X-Host-Hive-Download-Expect-Size", strconv.FormatInt(input.Download.ExpectSize, 10))
			request.Header.Set("X-Host-Hive-Download-Expect-Modified", input.Download.ExpectModifiedNs)
			request.Header.Set("X-Host-Hive-Archive-Transfer", input.Download.ArchiveTransfer)
			if input.Download.KeepArchive {
				request.Header.Set("X-Host-Hive-Archive-Keep", "1")
			}
		} else {
			request.Header.Set("X-Host-Hive-Download-Offset", strconv.FormatInt(input.Download.Offset, 10))
			request.Header.Set("X-Host-Hive-Download-Limit", strconv.FormatInt(input.Download.Limit, 10))
			request.Header.Set("X-Host-Hive-Download-Expect-Size", strconv.FormatInt(input.Download.ExpectSize, 10))
			request.Header.Set("X-Host-Hive-Download-Expect-Modified", input.Download.ExpectModifiedNs)
		}
	}
	writer := &fileChannelWriter{header: make(http.Header)}
	h.router.ServeHTTP(writer, request)
	return types.FileChannelResponse{Status: writer.status, Data: writer.Bytes()}
}
