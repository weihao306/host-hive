package types

// FileChannelRequest carries one bounded file operation to its owning Agent.
// File data is transient and never stored by the control center.
type FileChannelRequest struct {
	ID       string       `json:"id,omitempty"`
	Method   string       `json:"method"`
	Path     string       `json:"path"`
	Settings FileSettings `json:"settings"`
	Data     []byte       `json:"data,omitempty"`
	// Download carries internal chunk metadata for one file download. Only
	// the control center produces it; the Agent revalidates the offset,
	// total size and modification time against its own file system.
	Download *FileChannelDownload `json:"download,omitempty"`
}

// FileChannelDownload identifies one chunk of a file download over the WSS
// file channel. ExpectSize is zero on the first chunk and must match the
// file on the Agent host for every chunk after it.
type FileChannelDownload struct {
	Offset           int64  `json:"offset"`
	Limit            int64  `json:"limit"`
	ExpectSize       int64  `json:"expect_size,omitempty"`
	ExpectModifiedNs string `json:"expect_modified_ns,omitempty"`
	// ArchiveTransfer pins a directory archive across chunks until release.
	ArchiveTransfer string `json:"archive_transfer,omitempty"`
	ReleaseArchive  bool   `json:"release_archive,omitempty"`
	KeepArchive     bool   `json:"keep_archive,omitempty"`
}

type FileChannelResponse struct {
	ID     string `json:"id,omitempty"`
	Status int    `json:"status"`
	Data   []byte `json:"data,omitempty"`
}
