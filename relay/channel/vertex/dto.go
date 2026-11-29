package vertex

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// VertexAIClaudeRequest carries the Claude Messages body Vertex AI accepts.
// The model itself travels in the URL path, so it is not a member here. Every
// other ClaudeRequest field is forwarded; the ones Vertex must not receive are
// removed by relaycommon.RemoveDisabledFields before this conversion runs.
type VertexAIClaudeRequest struct {
	AnthropicVersion   string              `json:"anthropic_version"`
	Prompt             string              `json:"prompt,omitempty"`
	Messages           []dto.ClaudeMessage `json:"messages"`
	System             any                 `json:"system,omitempty"`
	CacheControl       json.RawMessage     `json:"cache_control,omitempty"`
	InferenceGeo       string              `json:"inference_geo,omitempty"`
	MaxTokens          *uint               `json:"max_tokens,omitempty"`
	MaxTokensToSample  *uint               `json:"max_tokens_to_sample,omitempty"`
	StopSequences      []string            `json:"stop_sequences,omitempty"`
	Temperature        *float64            `json:"temperature,omitempty"`
	TopP               *float64            `json:"top_p,omitempty"`
	TopK               *int                `json:"top_k,omitempty"`
	Stream             *bool               `json:"stream,omitempty"`
	Tools              any                 `json:"tools,omitempty"`
	Safeguards         json.RawMessage     `json:"safeguards,omitempty"`
	ContextManagement  json.RawMessage     `json:"context_management,omitempty"`
	OutputConfig       json.RawMessage     `json:"output_config,omitempty"`
	OutputFormat       json.RawMessage     `json:"output_format,omitempty"`
	Container          json.RawMessage     `json:"container,omitempty"`
	ToolChoice         any                 `json:"tool_choice,omitempty"`
	Thinking           *dto.Thinking       `json:"thinking,omitempty"`
	McpServers         json.RawMessage     `json:"mcp_servers,omitempty"`
	Metadata           json.RawMessage     `json:"metadata,omitempty"`
	ChatTemplateKwargs json.RawMessage     `json:"chat_template_kwargs,omitempty"`
	Speed              json.RawMessage     `json:"speed,omitempty"`
	ServiceTier        string              `json:"service_tier,omitempty"`
}

func copyRequest(req *dto.ClaudeRequest, version string) *VertexAIClaudeRequest {
	return &VertexAIClaudeRequest{
		AnthropicVersion:   version,
		Prompt:             req.Prompt,
		Messages:           req.Messages,
		System:             req.System,
		CacheControl:       req.CacheControl,
		InferenceGeo:       req.InferenceGeo,
		MaxTokens:          req.MaxTokens,
		MaxTokensToSample:  req.MaxTokensToSample,
		StopSequences:      req.StopSequences,
		Temperature:        req.Temperature,
		TopP:               req.TopP,
		TopK:               req.TopK,
		Stream:             req.Stream,
		Tools:              req.Tools,
		Safeguards:         req.Safeguards,
		ContextManagement:  req.ContextManagement,
		OutputConfig:       req.OutputConfig,
		OutputFormat:       req.OutputFormat,
		Container:          req.Container,
		ToolChoice:         req.ToolChoice,
		Thinking:           req.Thinking,
		McpServers:         req.McpServers,
		Metadata:           req.Metadata,
		ChatTemplateKwargs: req.ChatTemplateKwargs,
		Speed:              req.Speed,
		ServiceTier:        req.ServiceTier,
	}
}
