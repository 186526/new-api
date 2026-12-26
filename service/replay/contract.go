// Package replay stores sanitized diagnostics and runs administrator comparisons.
package replay

import "encoding/json"

// Snapshot is an irreversible projection of a single relay request.
type Snapshot struct {
	ID            string          `json:"id"`
	CreatedAt     int64           `json:"created_at"`
	CreatedMicros int64           `json:"created_micros,omitempty"`
	Session       string          `json:"session,omitempty"`
	Path          string          `json:"path"`
	Model         string          `json:"model"`
	ResolvedModel string          `json:"resolved_model,omitempty"`
	Input         json.RawMessage `json:"input,omitempty"`
	Attempts      []Attempt       `json:"attempts,omitempty"`
	MetadataOnly  bool            `json:"metadata_only"`
}
type Attempt struct {
	ChannelID int             `json:"channel_id"`
	Model     string          `json:"model"`
	Protocol  string          `json:"protocol"`
	Converted json.RawMessage `json:"converted,omitempty"`
	Outbound  json.RawMessage `json:"outbound,omitempty"`
	Status    int             `json:"status"`
	Logical   bool            `json:"logical,omitempty"`
}
