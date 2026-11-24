package files

import "github.com/gin-gonic/gin"

// Register mounts routes on a console group protected by session authentication.
func (s *Handler) Register(r gin.IRoutes) {
	r.GET("/nodes/:id/files", s.ListFiles)
	r.POST("/nodes/:id/files", s.CreateFile)
	r.PUT("/nodes/:id/files", s.RenameFile)
	r.PUT("/nodes/:id/files/permissions", s.UpdateFilePermissions)
	r.DELETE("/nodes/:id/files", s.DeleteFiles)
	r.POST("/nodes/:id/files/delete/preflight", s.PreviewFileDelete)
	r.POST("/nodes/:id/files/transfers/preflight", s.PreviewFileTransfer)
	r.POST("/nodes/:id/files/transfers", s.TransferFiles)
	r.GET("/nodes/:id/files/transfers/:transferID", s.GetFileTransfer)
	r.GET("/nodes/:id/files/settings", s.GetFileSettings)
	r.PUT("/nodes/:id/files/settings", s.SaveFileSettings)
	r.GET("/nodes/:id/files/stat", s.GetFileStat)
	r.GET("/nodes/:id/files/download", s.DownloadFile)
	r.POST("/nodes/:id/files/archives", s.CreateFileArchive)
	r.GET("/nodes/:id/files/archives/:archiveID", s.GetFileArchive)
	r.GET("/nodes/:id/files/archives/:archiveID/download", s.DownloadFileArchive)
	r.DELETE("/nodes/:id/files/archives/:archiveID", s.DeleteFileArchive)
	r.GET("/nodes/:id/files/content", s.GetFileContent)
	r.PUT("/nodes/:id/files/content", s.SaveFileContent)
	r.POST("/nodes/:id/files/content", s.CreateFileContent)
	r.POST("/nodes/:id/files/uploads", s.CreateFileUpload)
	r.GET("/nodes/:id/files/uploads/:uploadID", s.GetFileUpload)
	r.PUT("/nodes/:id/files/uploads/:uploadID", s.WriteFileUpload)
	r.POST("/nodes/:id/files/uploads/:uploadID/complete", s.CompleteFileUpload)
	r.DELETE("/nodes/:id/files/uploads/:uploadID", s.CancelFileUpload)
	r.POST("/nodes/:id/files/directories", s.CreateFileDirectory)
}
