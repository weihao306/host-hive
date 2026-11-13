package types

// FileChannelRequest carries one bounded file operation to its owning Agent.
// File data is transient and never stored by the control center.
type FileChannelRequest struct {
	Method   string       `json:"method"`
	Path     string       `json:"path"`
	Settings FileSettings `json:"settings"`
	Data     []byte       `json:"data,omitempty"`
}

type FileChannelResponse struct {
	Status int    `json:"status"`
	Data   []byte `json:"data,omitempty"`
}
