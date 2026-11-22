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
// Symlink 是符号链接自身指向的目标（不跟随解析），LinkTargetType 是跟随解析
// 后链接目标的类型（dir、file 或 other），悬挂链接不返回该字段。
type FileEntry struct {
	Name           string `json:"name"`
	Path           string `json:"path"`
	Type           string `json:"type"`
	Size           int64  `json:"size"`
	Mode           string `json:"mode"`
	Owner          string `json:"owner"`
	Group          string `json:"group"`
	ModifiedAt     string `json:"modified_at"`
	Hidden         bool   `json:"hidden"`
	Symlink        string `json:"symlink,omitempty"`
	Directory      bool   `json:"directory"`
	LinkTargetType string `json:"link_target_type,omitempty"`
	ReadOnly       bool   `json:"read_only"`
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

// FileDeleteInput 是删除预检或永久删除请求。Paths 最多 64 条，不能包含
// 根目录、重复路径或互为父子目录的路径；敏感路径要求 Confirm 精确等于 DELETE。
type FileDeleteInput struct {
	Paths   []string `json:"paths" binding:"required"`
	Confirm string   `json:"confirm,omitempty"`
}

// FileDeleteItem 是删除预检中的一个条目。SensitiveReasons 同时包含系统
// 关键目录和网站、证书引用等原因；目录 Size 不递归统计。
type FileDeleteItem struct {
	FileEntry
	Sensitive        bool     `json:"sensitive"`
	SensitiveReasons []string `json:"sensitive_reasons"`
}

// FileDeletePreview 是执行前预检结果。受影响配置只用于提示，删除不会自动修改。
type FileDeletePreview struct {
	Items                []FileDeleteItem `json:"items"`
	RequiresConfirmation bool             `json:"requires_confirmation"`
	AffectedWebsites     []FileReference  `json:"affected_websites"`
	AffectedCertificates []FileReference  `json:"affected_certificates"`
}

// FileDeleteResult 按请求顺序记录删除结果。失败即停止，FailedPath 是失败项，
// Remaining 包含失败项及尚未尝试的路径；已删除项目不会回滚。
type FileDeleteResult struct {
	Deleted              []string        `json:"deleted"`
	FailedPath           string          `json:"failed_path,omitempty"`
	Remaining            []string        `json:"remaining"`
	Error                string          `json:"error,omitempty"`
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

// FilePermissionsInput 是修改普通文件或目录权限与属主的请求。Mode、Owner、
// Group 均为可选，空字符串表示该项不修改，至少提供一项。Mode 为 0000–0777
// 的三或四位八进制数；Owner 和 Group 接受用户名或数字 ID。Recursive 仅对目录
// 有效：同一组修改应用到各级子目录，不修改其中的文件，也不跟随软链接。
type FilePermissionsInput struct {
	Path      string `json:"path" binding:"required"`
	Mode      string `json:"mode,omitempty"`
	Owner     string `json:"owner,omitempty"`
	Group     string `json:"group,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
}

// FilePermissionsResult 是权限与属主修改完成后的条目元数据。Entry.Path 是
// 可见路径；递归应用时 AppliedDirs 等于目标目录加各级子目录的数量，非递归
// 响应省略该字段。
type FilePermissionsResult struct {
	Entry       FileEntry `json:"entry"`
	AppliedDirs int       `json:"applied_dirs,omitempty"`
}
