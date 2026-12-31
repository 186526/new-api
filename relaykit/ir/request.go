package ir

import (
	"encoding/json"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
)

// Request keeps the original wire bytes so a local rewrite never has to
// reconstruct provider extensions or download media. Raw is borrowed.
type Request struct {
	Route
	Model       string                       `json:"model,omitempty"`
	Stream      *bool                        `json:"stream,omitempty"`
	Raw         json.RawMessage              `json:"-"`
	Body        RequestBody                  `json:"-"`
	Diagnostics []types.ConversionDiagnostic `json:"-"`
}

type RequestBody interface{ requestBody() }

type ConversationRequest struct {
	Messages     []Message       `json:"messages,omitempty"`
	Instructions json.RawMessage `json:"instructions,omitempty"`
	Tools        json.RawMessage `json:"tools,omitempty"`
	Temperature  *float64        `json:"temperature,omitempty"`
	MaxTokens    *uint           `json:"max_tokens,omitempty"`
	TopP         *float64        `json:"top_p,omitempty"`
	Prompt       json.RawMessage `json:"prompt,omitempty"`

	// These remain internal to protocol conversion. The Hook view uses the
	// original declarations so a native tool never has to be flattened.
	Declarations   ToolSet          `json:"-"`
	ResponsesItems []map[string]any `json:"-"`
	wireIndexes    []int
	mediaRefs      map[string]struct{}
	Source         dto.Request `json:"-"`
}

type Message struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content,omitempty"`
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
}

// MediaRef indexes an opaque part in the original request. The VM never
// receives a second copy of inline image, file or audio data.
type MediaRef struct {
	Path string `json:"ref"`
	Kind string `json:"type"`
}

type ImageRequest struct {
	Prompt  string `json:"prompt,omitempty"`
	Size    string `json:"size,omitempty"`
	Count   *uint  `json:"n,omitempty"`
	Quality string `json:"quality,omitempty"`
}
type AudioRequest struct {
	Input        string          `json:"input,omitempty"`
	Voice        json.RawMessage `json:"voice,omitempty"`
	Speed        *float64        `json:"speed,omitempty"`
	Language     string          `json:"language,omitempty"`
	Instructions string          `json:"instructions,omitempty"`
}
type EmbeddingRequest struct {
	Input          json.RawMessage `json:"input,omitempty"`
	Dimensions     *int            `json:"dimensions,omitempty"`
	EncodingFormat string          `json:"encoding_format,omitempty"`
}
type RerankRequest struct {
	Query     string          `json:"query,omitempty"`
	Documents json.RawMessage `json:"documents,omitempty"`
	TopN      *int            `json:"top_n,omitempty"`
}
type ModerationRequest struct {
	Input json.RawMessage `json:"input,omitempty"`
}
type RealtimeRequest struct {
	Modalities   []string `json:"modalities,omitempty"`
	Voice        string   `json:"voice,omitempty"`
	Instructions string   `json:"instructions,omitempty"`
}
type TaskRequest struct {
	Prompt  string          `json:"prompt,omitempty"`
	Size    string          `json:"size,omitempty"`
	Seconds json.RawMessage `json:"seconds,omitempty"`
}
type DecisionRequest struct {
	Input  json.RawMessage `json:"input,omitempty"`
	Assets json.RawMessage `json:"assets,omitempty"`
	Images json.RawMessage `json:"images,omitempty"`

	State     json.RawMessage `json:"state,omitempty"`
	Questions json.RawMessage `json:"questions,omitempty"`
}
type ToolRequest struct {
	Query    json.RawMessage `json:"query,omitempty"`
	URL      string          `json:"url,omitempty"`
	Method   string          `json:"method,omitempty"`
	Params   json.RawMessage `json:"params,omitempty"`
	MaxChars *int            `json:"max_chars,omitempty"`
	Offset   *int            `json:"offset,omitempty"`
}

func (*ConversationRequest) requestBody() {}
func (*ImageRequest) requestBody()        {}
func (*AudioRequest) requestBody()        {}
func (*EmbeddingRequest) requestBody()    {}
func (*RerankRequest) requestBody()       {}
func (*ModerationRequest) requestBody()   {}
func (*RealtimeRequest) requestBody()     {}
func (*TaskRequest) requestBody()         {}
func (*DecisionRequest) requestBody()     {}
func (*ToolRequest) requestBody()         {}
