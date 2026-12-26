package replay

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
)

var (
	ErrInvalid  = errors.New("invalid replay")
	ErrNotFound = errors.New("replay not found")
	ErrDisabled = errors.New("replay disabled")
	ErrBusy     = errors.New("replay capacity reached")
	ErrBudget   = errors.New("shadow budget exhausted")
)

type RunRequest struct {
	Mode        string   `json:"mode"`
	SnapshotIDs []string `json:"snapshot_ids"`
	ChannelIDs  []int    `json:"channel_ids,omitempty"`
	MaxQuota    int      `json:"max_quota,omitempty"`
	Warmup      bool     `json:"warmup,omitempty"`
}

type Run struct {
	ID string `json:"id"`
	RunRequest
	Status            string          `json:"status"`
	CreatedAt         int64           `json:"created_at"`
	FinishedAt        int64           `json:"finished_at,omitempty"`
	ReservedQuota     int             `json:"reserved_quota"`
	ProjectedQuota    int             `json:"projected_quota"`
	Results           []Result        `json:"results"`
	BaselineChannelID int             `json:"baseline_channel_id,omitempty"`
	Channels          []ChannelReport `json:"channels,omitempty"`
	Error             string          `json:"error,omitempty"`
}

type ChannelReport struct {
	ChannelID     int      `json:"channel_id"`
	Samples       int      `json:"samples"`
	TTFTCount     int      `json:"ttft_count"`
	Min           *int64   `json:"ttft_min_ms"`
	P50           *int64   `json:"ttft_p50_ms"`
	P95           *int64   `json:"ttft_p95_ms"`
	Max           *int64   `json:"ttft_max_ms"`
	P50Delta      *int64   `json:"ttft_p50_delta_ms"`
	P95Delta      *int64   `json:"ttft_p95_delta_ms"`
	ChangedFields []string `json:"changed_fields,omitempty"`
}

// StreamReport describes the fixed synthetic response, never a recorded answer.
type StreamReport struct {
	Events      []string     `json:"events"`
	Terminal    string       `json:"terminal"`
	ToolCall    bool         `json:"tool_call"`
	Diagnostics []string     `json:"diagnostics,omitempty"`
	Usage       *StreamUsage `json:"usage,omitempty"`
}

type StreamUsage struct {
	Input     int `json:"input_tokens"`
	Output    int `json:"output_tokens"`
	Cached    int `json:"cache_read_tokens"`
	Reasoning int `json:"reasoning_tokens"`
}

// VersionComparison reports the previous binary alongside the current result.
type VersionComparison struct {
	Changed        *bool         `json:"changed,omitempty"`
	ChangedFields  []string      `json:"changed_fields,omitempty"`
	Differences    []string      `json:"differences,omitempty"`
	Status         int           `json:"status"`
	ToolSchema     string        `json:"tool_schema"`
	ToolCount      int           `json:"tool_count"`
	Diagnostics    []string      `json:"diagnostics,omitempty"`
	Stream         *StreamReport `json:"stream,omitempty"`
	ProjectedQuota *int          `json:"projected_quota"`
	QuotaDelta     *int          `json:"quota_delta"`
	Error          string        `json:"error,omitempty"`
}

type Result struct {
	SnapshotID             string             `json:"snapshot_id"`
	ChannelID              int                `json:"channel_id"`
	Model                  string             `json:"model"`
	Protocol               string             `json:"protocol"`
	Warmup                 bool               `json:"warmup"`
	Status                 int                `json:"status"`
	Terminal               string             `json:"terminal"`
	TTFTMillis             *int64             `json:"ttft_ms"`
	TotalMillis            *int64             `json:"total_ms,omitempty"`
	DeclaredToolCount      int                `json:"declared_tool_count"`
	DeclaredToolSchema     string             `json:"declared_tool_schema,omitempty"`
	ToolSchema             string             `json:"tool_schema"`
	ToolCount              int                `json:"tool_count"`
	UsagePresent           bool               `json:"usage_present"`
	CachePresent           bool               `json:"cache_present"`
	InputTokens            *int               `json:"input_tokens"`
	OutputTokens           *int               `json:"output_tokens"`
	ReasoningTokens        *int               `json:"reasoning_tokens"`
	TotalTokens            *int               `json:"total_tokens"`
	CacheReadTokens        *int               `json:"cache_read_tokens"`
	CacheWriteTokens       *int               `json:"cache_write_tokens"`
	ProjectedQuota         *int               `json:"projected_quota"`
	ReservedQuota          int                `json:"reserved_quota"`
	CapturedStatus         int                `json:"captured_status,omitempty"`
	CapturedToolSchema     string             `json:"captured_tool_schema,omitempty"`
	CapturedProjectedQuota *int               `json:"captured_projected_quota,omitempty"`
	Changed                *bool              `json:"changed,omitempty"`
	ChangedFields          []string           `json:"changed_fields,omitempty"`
	TTFTDelta              *int64             `json:"ttft_delta_ms,omitempty"`
	Stream                 *StreamReport      `json:"stream,omitempty"`
	Version                *VersionComparison `json:"version,omitempty"`
	Diagnostics            []string           `json:"diagnostics,omitempty"`
	Error                  string             `json:"error,omitempty"`
}

// Host keeps channel lookup, pricing and outbound transport outside the recorder.
type Host interface {
	Options(context.Context, int) *convmeta.Options
	Project(context.Context, *Result, json.RawMessage)
	Probe(context.Context, Probe, *Result)
}

type Probe struct {
	Snapshot Snapshot
	Session  string
	Reserve  func(int) error
}
