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
	Directory  bool   `json:"directory"`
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

// FileCreateInput 是新建目录、普通文件或符号链接的请求。Path 是必须存在的
// 父目录；只有目录且 Parents 为 true 时 Name 才能包含多级相对路径。
type FileCreateInput struct {
	Type          string `json:"type" binding:"required"`
	Path          string `json:"path" binding:"required"`
	Name          string `json:"name" binding:"required"`
	Mode          string `json:"mode,omitempty"`
	Owner         string `json:"owner,omitempty"`
	Parents       bool   `json:"parents,omitempty"`
	Target        string `json:"target,omitempty"`
	Relative      bool   `json:"relative,omitempty"`
	AllowDangling bool   `json:"allow_dangling,omitempty"`
}

// FileRenameInput 仅在同一父目录内重命名单个条目，不覆盖已有目标。
type FileRenameInput struct {
	Path string `json:"path" binding:"required"`
	Name string `json:"name" binding:"required"`
}

// FileReference 表示仍引用旧路径的网站或证书配置。Field 是配置字段名，
// Path 是命中的路径；自定义 Nginx 配置命中时 Path 可以为空。
type FileReference struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Field string `json:"field"`
	Path  string `json:"path,omitempty"`
}

// FileMutation 是创建或重命名后的条目元数据及未自动修改的旧路径引用。
type FileMutation struct {
	Entry                FileEntry       `json:"entry"`
	AffectedWebsites     []FileReference `json:"affected_websites"`
	AffectedCertificates []FileReference `json:"affected_certificates"`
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

// FileContent 是编辑器读取文件内容的响应。ModifiedNs 是加载时刻的
// 修改时间（Unix 纳秒），保存时回传用于冲突检测。Editable 为 false 时
// Reason 取值 too_large、binary 或 read_only。binary 不返回内容，
// too_large 返回最多 512 KiB 文本预览，read_only 返回完整文本。
type FileContent struct {
	FileEntry
	Content    string `json:"content"`
	Editable   bool   `json:"editable"`
	Reason     string `json:"reason,omitempty"`
	ModifiedNs string `json:"modified_ns"`
	LineCount  int    `json:"line_count"`
}

// FileContentInput 是保存文件内容的请求体。ModifiedNs 必须与磁盘上
// 当前的修改时间一致，否则返回 409 要求重新加载。
type FileContentInput struct {
	Path       string `json:"path" binding:"required"`
	Content    string `json:"content"`
	ModifiedNs string `json:"modified_ns"`
}

// FileConflict 是保存冲突（409）时返回的磁盘现状，供前端提示并重新加载。
type FileConflict struct {
	Error      string `json:"error"`
	ModifiedNs string `json:"modified_ns"`
}
