package aws

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

type AwsClaudeRequest struct {
	// AnthropicVersion should be "bedrock-2023-05-31"
	AnthropicVersion   string              `json:"anthropic_version"`
	AnthropicBeta      json.RawMessage     `json:"anthropic_beta,omitempty"`
	System             any                 `json:"system,omitempty"`
	Messages           []dto.ClaudeMessage `json:"messages"`
	MaxTokens          *uint               `json:"max_tokens,omitempty"`
	Temperature        *float64            `json:"temperature,omitempty"`
	TopP               *float64            `json:"top_p,omitempty"`
	TopK               *int                `json:"top_k,omitempty"`
	StopSequences      []string            `json:"stop_sequences,omitempty"`
	Tools              any                 `json:"tools,omitempty"`
	ToolChoice         any                 `json:"tool_choice,omitempty"`
	Safeguards         json.RawMessage     `json:"safeguards,omitempty"`
	ContextManagement  json.RawMessage     `json:"context_management,omitempty"`
	Thinking           *dto.Thinking       `json:"thinking,omitempty"`
	OutputConfig       json.RawMessage     `json:"output_config,omitempty"`
	Container          json.RawMessage     `json:"container,omitempty"`
	McpServers         json.RawMessage     `json:"mcp_servers,omitempty"`
	Metadata           json.RawMessage     `json:"metadata,omitempty"`
	ChatTemplateKwargs json.RawMessage     `json:"chat_template_kwargs,omitempty"`
	Speed              json.RawMessage     `json:"speed,omitempty"`
	ServiceTier        string              `json:"service_tier,omitempty"`
	OutputFormat       json.RawMessage     `json:"output_format,omitempty"`

	// Extra keeps top-level members this struct does not model, so a member
	// ClaudeRequest.Extra carried to Bedrock is forwarded instead of dropped.
	// MarshalJSON never writes a modelled member from it.
	Extra map[string]json.RawMessage `json:"-"`
}

// awsClaudeRequestMembers names every member AwsClaudeRequest models, so
// UnmarshalJSON keeps the rest in Extra and MarshalJSON never writes a modelled
// member from it. The order decides the byte order of the members AwsClaudeRequest
// writes, so a request without Extra renders exactly as it did before Extra
// existed.
var awsClaudeRequestMembers = []string{
	"anthropic_version", "anthropic_beta", "system", "messages", "max_tokens",
	"temperature", "top_p", "top_k", "stop_sequences", "tools", "tool_choice",
	"safeguards", "context_management", "thinking", "output_config", "container",
	"mcp_servers", "metadata", "chat_template_kwargs", "speed", "service_tier",
	"output_format",
}

func (r *AwsClaudeRequest) UnmarshalJSON(data []byte) error {
	type requestFields AwsClaudeRequest
	if err := common.Unmarshal(data, (*requestFields)(r)); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := common.Unmarshal(data, &all); err != nil {
		return err
	}
	for _, known := range awsClaudeRequestMembers {
		delete(all, known)
	}
	// Bedrock InvokeModel rejects a top-level cache_control, which Anthropic's
	// own endpoint accepts. It has never been modelled here, so drop it rather
	// than forward it as an unknown member. model and stream belong to the
	// caller and are removed again in buildAwsRequestBody.
	delete(all, "cache_control")
	delete(all, "model")
	delete(all, "stream")
	if len(all) > 0 {
		r.Extra = all
	}
	return nil
}

func (r AwsClaudeRequest) MarshalJSON() ([]byte, error) {
	type requestFields AwsClaudeRequest
	data, err := common.Marshal(requestFields(r))
	if err != nil {
		return nil, err
	}
	if len(r.Extra) == 0 {
		return data, nil
	}
	var modelledFields map[string]json.RawMessage
	if err := common.Unmarshal(data, &modelledFields); err != nil {
		return nil, err
	}
	ordered, err := mergedClaudeRequestFields(modelledFields, awsForwardableExtra(r.Extra), awsClaudeRequestMembers)
	if err != nil {
		return nil, err
	}
	return ordered, nil
}

// awsForwardableExtra drops the members Bedrock InvokeModel must never see,
// even when a caller copied them into Extra by hand. UnmarshalJSON already
// removes them from a client body; this guards the constructed path, where
// ClaudeRequest.Extra is passed through without that decode.
func awsForwardableExtra(extra map[string]json.RawMessage) map[string]json.RawMessage {
	if len(extra) == 0 {
		return extra
	}
	filtered := make(map[string]json.RawMessage, len(extra))
	for name, value := range extra {
		switch name {
		case "cache_control", "model", "stream":
			continue
		}
		filtered[name] = value
	}
	return filtered
}

// mergedClaudeRequestFields writes the modelled members in their declared
// order and every extra member after them. model and stream are members of the
// caller's request rather than of this struct, so a cleared field of the
// struct never hides them.
func mergedClaudeRequestFields(modelled, extra map[string]json.RawMessage, order []string) ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	first := true
	writeMember := func(name string, value json.RawMessage) error {
		if !first {
			out.WriteByte(',')
		}
		first = false
		encodedName, err := common.Marshal(name)
		if err != nil {
			return err
		}
		out.Write(encodedName)
		out.WriteByte(':')
		out.Write(value)
		return nil
	}
	for _, name := range order {
		value, ok := modelled[name]
		if !ok {
			continue
		}
		if err := writeMember(name, value); err != nil {
			return nil, err
		}
	}
	names := make([]string, 0, len(extra))
	for name := range extra {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := writeMember(name, extra[name]); err != nil {
			return nil, err
		}
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

func formatRequest(requestBody io.Reader, requestHeader http.Header) (*AwsClaudeRequest, error) {
	var awsClaudeRequest AwsClaudeRequest
	err := common.DecodeJson(requestBody, &awsClaudeRequest)
	if err != nil {
		return nil, err
	}
	awsClaudeRequest.AnthropicVersion = "bedrock-2023-05-31"

	// check header anthropic-beta
	var betas []string
	for beta := range strings.SplitSeq(requestHeader.Get("anthropic-beta"), ",") {
		if beta = strings.TrimSpace(beta); beta != "" {
			betas = append(betas, beta)
		}
	}
	if len(betas) > 0 {
		betaJson, err := common.Marshal(betas)
		if err != nil {
			return nil, err
		}
		awsClaudeRequest.AnthropicBeta = betaJson
	}
	logger.LogJson(context.Background(), "json", awsClaudeRequest)
	return &awsClaudeRequest, nil
}

// NovaMessage Nova模型使用messages-v1格式
type NovaMessage struct {
	Role    string        `json:"role"`
	Content []NovaContent `json:"content"`
}

type NovaContent struct {
	Text string `json:"text"`
}

type NovaRequest struct {
	SchemaVersion   string               `json:"schemaVersion"`             // 请求版本，例如 "1.0"
	Messages        []NovaMessage        `json:"messages"`                  // 对话消息列表
	InferenceConfig *NovaInferenceConfig `json:"inferenceConfig,omitempty"` // 推理配置，可选
}

type NovaInferenceConfig struct {
	MaxTokens     int      `json:"maxTokens,omitempty"`     // 最大生成的 token 数
	Temperature   float64  `json:"temperature,omitempty"`   // 随机性 (默认 0.7, 范围 0-1)
	TopP          float64  `json:"topP,omitempty"`          // nucleus sampling (默认 0.9, 范围 0-1)
	TopK          int      `json:"topK,omitempty"`          // 限制候选 token 数 (默认 50, 范围 0-128)
	StopSequences []string `json:"stopSequences,omitempty"` // 停止生成的序列
}

// ConverseRequest is the SDK-independent JSON shape of a Bedrock Converse or
// ConverseStream request. The model identifier belongs to the SDK input.
type ConverseRequest struct {
	Messages                     []ConverseMessage        `json:"messages"`
	System                       []ConverseSystemContent  `json:"system,omitempty"`
	InferenceConfig              *ConverseInferenceConfig `json:"inferenceConfig,omitempty"`
	ToolConfig                   *ConverseToolConfig      `json:"toolConfig,omitempty"`
	AdditionalModelRequestFields map[string]any           `json:"additionalModelRequestFields,omitempty"`
}

type ConverseMessage struct {
	Role    string            `json:"role"`
	Content []ConverseContent `json:"content"`
}

type ConverseSystemContent struct {
	Text       *string             `json:"text,omitempty"`
	CachePoint *ConverseCachePoint `json:"cachePoint,omitempty"`
}

type ConverseContent struct {
	Text       *string             `json:"text,omitempty"`
	Image      *ConverseImage      `json:"image,omitempty"`
	ToolUse    *ConverseToolUse    `json:"toolUse,omitempty"`
	ToolResult *ConverseToolResult `json:"toolResult,omitempty"`
	CachePoint *ConverseCachePoint `json:"cachePoint,omitempty"`
}

type ConverseImage struct {
	Format string              `json:"format"`
	Source ConverseImageSource `json:"source"`
}

type ConverseImageSource struct {
	Bytes string `json:"bytes"`
}

type ConverseToolUse struct {
	ToolUseID string          `json:"toolUseId"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
}

type ConverseToolResult struct {
	ToolUseID string                      `json:"toolUseId"`
	Content   []ConverseToolResultContent `json:"content"`
	Status    string                      `json:"status,omitempty"`
}

type ConverseToolResultContent struct {
	Text  *string        `json:"text,omitempty"`
	Image *ConverseImage `json:"image,omitempty"`
}

type ConverseCachePoint struct {
	Type string `json:"type"`
	TTL  string `json:"ttl,omitempty"`
}

type ConverseInferenceConfig struct {
	MaxTokens     *int     `json:"maxTokens,omitempty"`
	Temperature   *float64 `json:"temperature,omitempty"`
	TopP          *float64 `json:"topP,omitempty"`
	StopSequences []string `json:"stopSequences,omitempty"`
}

type ConverseToolConfig struct {
	Tools      []ConverseTool      `json:"tools"`
	ToolChoice *ConverseToolChoice `json:"toolChoice,omitempty"`
}

type ConverseTool struct {
	ToolSpec   *ConverseToolSpec   `json:"toolSpec,omitempty"`
	CachePoint *ConverseCachePoint `json:"cachePoint,omitempty"`
}

type ConverseToolSpec struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	InputSchema struct {
		JSON json.RawMessage `json:"json"`
	} `json:"inputSchema"`
	Strict *bool `json:"strict,omitempty"`
}

type ConverseToolChoice struct {
	Auto *struct{}                `json:"auto,omitempty"`
	Any  *struct{}                `json:"any,omitempty"`
	Tool *ConverseNamedToolChoice `json:"tool,omitempty"`
}

type ConverseNamedToolChoice struct {
	Name string `json:"name"`
}

type ConverseResponse struct {
	Output     ConverseOutput `json:"output"`
	StopReason string         `json:"stopReason"`
	Usage      ConverseUsage  `json:"usage"`
	Metrics    *struct {
		LatencyMs int64 `json:"latencyMs"`
	} `json:"metrics,omitempty"`
}

type ConverseOutput struct {
	Message ConverseMessage `json:"message"`
}

type ConverseUsage struct {
	InputTokens           int `json:"inputTokens"`
	OutputTokens          int `json:"outputTokens"`
	TotalTokens           int `json:"totalTokens,omitempty"`
	CacheReadInputTokens  int `json:"cacheReadInputTokens,omitempty"`
	CacheWriteInputTokens int `json:"cacheWriteInputTokens,omitempty"`
}

type ConverseStreamEvent struct {
	MessageStart      *ConverseMessageStart      `json:"messageStart,omitempty"`
	ContentBlockStart *ConverseContentBlockStart `json:"contentBlockStart,omitempty"`
	ContentBlockDelta *ConverseContentBlockDelta `json:"contentBlockDelta,omitempty"`
	ContentBlockStop  *ConverseContentBlockStop  `json:"contentBlockStop,omitempty"`
	MessageStop       *ConverseMessageStop       `json:"messageStop,omitempty"`
	Metadata          *ConverseStreamMetadata    `json:"metadata,omitempty"`
}

type ConverseMessageStart struct {
	Role string `json:"role"`
}

type ConverseContentBlockStart struct {
	ContentBlockIndex int                             `json:"contentBlockIndex"`
	Start             *ConverseContentBlockStartValue `json:"start,omitempty"`
}

type ConverseContentBlockStartValue struct {
	ToolUse *ConverseToolUseStart `json:"toolUse,omitempty"`
}

type ConverseToolUseStart struct {
	ToolUseID string `json:"toolUseId"`
	Name      string `json:"name"`
}

type ConverseContentBlockDelta struct {
	ContentBlockIndex int                  `json:"contentBlockIndex"`
	Delta             ConverseContentDelta `json:"delta"`
}

type ConverseContentDelta struct {
	Text    *string               `json:"text,omitempty"`
	ToolUse *ConverseToolUseDelta `json:"toolUse,omitempty"`
}

type ConverseToolUseDelta struct {
	Input string `json:"input"`
}

type ConverseContentBlockStop struct {
	ContentBlockIndex int `json:"contentBlockIndex"`
}

type ConverseMessageStop struct {
	StopReason string `json:"stopReason"`
}

type ConverseStreamMetadata struct {
	Usage ConverseUsage `json:"usage"`
}

// 转换OpenAI请求为Nova格式
func convertToNovaRequest(req *dto.GeneralOpenAIRequest) *NovaRequest {
	novaMessages := make([]NovaMessage, len(req.Messages))
	for i, msg := range req.Messages {
		novaMessages[i] = NovaMessage{
			Role:    msg.Role,
			Content: []NovaContent{{Text: msg.StringContent()}},
		}
	}

	novaReq := &NovaRequest{
		SchemaVersion: "messages-v1",
		Messages:      novaMessages,
	}

	// 设置推理配置
	if (req.MaxTokens != nil && *req.MaxTokens != 0) || (req.Temperature != nil && *req.Temperature != 0) || (req.TopP != nil && *req.TopP != 0) || (req.TopK != nil && *req.TopK != 0) || req.Stop != nil {
		novaReq.InferenceConfig = &NovaInferenceConfig{}
		if req.MaxTokens != nil && *req.MaxTokens != 0 {
			novaReq.InferenceConfig.MaxTokens = int(*req.MaxTokens)
		}
		if req.Temperature != nil && *req.Temperature != 0 {
			novaReq.InferenceConfig.Temperature = *req.Temperature
		}
		if req.TopP != nil && *req.TopP != 0 {
			novaReq.InferenceConfig.TopP = *req.TopP
		}
		if req.TopK != nil && *req.TopK != 0 {
			novaReq.InferenceConfig.TopK = *req.TopK
		}
		if req.Stop != nil {
			if stopSequences := parseStopSequences(req.Stop); len(stopSequences) > 0 {
				novaReq.InferenceConfig.StopSequences = stopSequences
			}
		}
	}

	return novaReq
}

// parseStopSequences 解析停止序列，支持字符串或字符串数组
func parseStopSequences(stop any) []string {
	if stop == nil {
		return nil
	}

	switch v := stop.(type) {
	case string:
		if v != "" {
			return []string{v}
		}
	case []string:
		return v
	case []any:
		var sequences []string
		for _, item := range v {
			if str, ok := item.(string); ok && str != "" {
				sequences = append(sequences, str)
			}
		}
		return sequences
	}
	return nil
}
