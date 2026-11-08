package types

// FilePath 是节点文件页白名单中的一条路径规则。ReadOnly 为 true 时只允许
// 浏览和下载，后续批次中的写入类操作会拒绝该路径。
type FilePath struct {
	Path     string `json:"path"`
	ReadOnly bool   `json:"read_only"`
	Label    string `json:"label,omitempty"`
}

// FileSettings 是每个节点独立保存的文件页访问设置。
// Whitelist 为空表示尚未配置，此时文件页不可用；默认根目录必须落在白名单内。
type FileSettings struct {
	NodeID      string     `json:"node_id"`
	Enabled     bool       `json:"enabled"`
	DefaultRoot string     `json:"default_root"`
	Whitelist   []FilePath `json:"whitelist"`
	UpdatedAt   string     `json:"updated_at,omitempty"`
}

// FileSettingsInput 是保存文件页设置的请求体。
type FileSettingsInput struct {
	Enabled     bool       `json:"enabled"`
	DefaultRoot string     `json:"default_root"`
	Whitelist   []FilePath `json:"whitelist"`
}

// FileMount 描述某个路径所在文件系统的挂载信息与容量。
type FileMount struct {
	Path           string `json:"path"`
	FSType         string `json:"fs_type"`
	TotalBytes     uint64 `json:"total_bytes"`
	UsedBytes      uint64 `json:"used_bytes"`
	AvailableBytes uint64 `json:"available_bytes"`
}

// FileEntry 是目录列表中的一项。Type 取值 dir、file、symlink 或 other；
// Symlink 是符号链接自身指向的目标（不跟随解析）。
type FileEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	Mode       string `json:"mode"`
	Owner      string `json:"owner"`
	Group      string `json:"group"`
	ModifiedAt string `json:"modified_at"`
	Hidden     bool   `json:"hidden"`
	Symlink    string `json:"symlink,omitempty"`
	ReadOnly   bool   `json:"read_only"`
}

// FileList 是一次目录读取的结果。目录排在文件之前，名称升序。
// HiddenCount 是被过滤掉的隐藏项数量，供前端提示使用。
type FileList struct {
	Path        string      `json:"path"`
	Parent      string      `json:"parent"`
	ReadOnly    bool        `json:"read_only"`
	Entries     []FileEntry `json:"entries"`
	DirCount    int         `json:"dir_count"`
	FileCount   int         `json:"file_count"`
	FileSize    int64       `json:"file_size"`
	HiddenCount int         `json:"hidden_count"`
	Mount       FileMount   `json:"mount"`
}

// FileStat 是单个路径的属性。目录会递归统计文件数、子目录数和合计大小；
// 超出统计上限时 Truncated 为 true，结果为已统计部分。
type FileStat struct {
	FileEntry
	FileCount int   `json:"file_count"`
	DirCount  int   `json:"dir_count"`
	TotalSize int64 `json:"total_size"`
	Truncated bool  `json:"truncated"`
}
