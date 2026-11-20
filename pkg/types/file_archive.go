package types

// FileArchiveInput 是目录打包下载请求。Format 取 tgz 或 zip；Keep 表示
// 下载完成后是否保留临时压缩包，不保留时在下载结束后立即删除。
type FileArchiveInput struct {
	Path   string `json:"path" binding:"required"`
	Format string `json:"format" binding:"required"`
	Keep   bool   `json:"keep"`
}

// FileArchive 是一次目录打包的当前状态。Status 取值 packing、ready、
// canceling、canceled 或 failed。Files、Dirs、ReadBytes 是已处理的项数和
// 已读取的原始字节数，不代表压缩后大小。
type FileArchive struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Source    string `json:"source"`
	Format    string `json:"format"`
	Keep      bool   `json:"keep"`
	Status    string `json:"status"`
	Size      int64  `json:"size"`
	Files     int    `json:"files"`
	Dirs      int    `json:"dirs"`
	ReadBytes int64  `json:"read_bytes"`
	Error     string `json:"error,omitempty"`
	ExpiresAt string `json:"expires_at,omitempty"`
}
