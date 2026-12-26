package aws

import (
	"encoding/json"
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	bedrockruntime "github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	bedrockdocument "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	bedrockruntimeTypes "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"
)

// ConvertConverseJSONToClaude converts the non-streaming JSON representation
// of a Converse response, for fixture-driven tests and independent callers.
func ConvertConverseJSONToClaude(data []byte, model string) (*dto.ClaudeResponse, error) {
	var response ConverseResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, fmt.Errorf("decode Converse response: %w", err)
	}
	content := make([]dto.ClaudeMediaMessage, 0, len(response.Output.Message.Content))
	for _, item := range response.Output.Message.Content {
		converted, err := converseJSONContentToClaude(item)
		if err != nil {
			return nil, err
		}
		if converted != nil {
			content = append(content, *converted)
		}
	}
	return &dto.ClaudeResponse{
		Type: "message", Role: "assistant", Model: model, Content: content,
		StopReason: converseJSONToClaudeStopReason(response.StopReason),
		Usage: &dto.ClaudeUsage{
			InputTokens: response.Usage.InputTokens, OutputTokens: response.Usage.OutputTokens,
			CacheReadInputTokens:     response.Usage.CacheReadInputTokens,
			CacheCreationInputTokens: response.Usage.CacheWriteInputTokens,
		},
	}, nil
}

func converseJSONContentToClaude(item ConverseContent) (*dto.ClaudeMediaMessage, error) {
	switch {
	case item.Text != nil:
		return &dto.ClaudeMediaMessage{Type: "text", Text: item.Text}, nil
	case item.ToolUse != nil:
		var input any = map[string]any{}
		if len(item.ToolUse.Input) > 0 {
			if err := json.Unmarshal(item.ToolUse.Input, &input); err != nil {
				return nil, fmt.Errorf("decode tool input: %w", err)
			}
		}
		return &dto.ClaudeMediaMessage{
			Type: "tool_use", Id: item.ToolUse.ToolUseID,
			Name: item.ToolUse.Name, Input: input,
		}, nil
	case item.CachePoint != nil:
		return nil, nil
	default:
		return nil, fmt.Errorf("Converse output contains an unfamiliar content block")
	}
}

// ConvertConverseResponseToClaude converts a non-streaming Converse response.
func ConvertConverseResponseToClaude(response *bedrockruntime.ConverseOutput, model string) (*dto.ClaudeResponse, error) {
	if response == nil {
		return nil, fmt.Errorf("response is nil")
	}
	output, ok := response.Output.(*bedrockruntimeTypes.ConverseOutputMemberMessage)
	if !ok {
		return nil, fmt.Errorf("unsupported Converse output type %T", response.Output)
	}
	content := make([]dto.ClaudeMediaMessage, 0, len(output.Value.Content))
	for _, item := range output.Value.Content {
		converted, err := converseContentToClaude(item)
		if err != nil {
			return nil, err
		}
		if converted != nil {
			content = append(content, *converted)
		}
	}
	return &dto.ClaudeResponse{
		Type: "message", Role: "assistant", Model: model, Content: content,
		StopReason: converseToClaudeStopReason(response.StopReason),
		Usage:      converseUsageToClaude(response.Usage),
	}, nil
}

func converseContentToClaude(item bedrockruntimeTypes.ContentBlock) (*dto.ClaudeMediaMessage, error) {
	switch block := item.(type) {
	case *bedrockruntimeTypes.ContentBlockMemberText:
		return &dto.ClaudeMediaMessage{Type: "text", Text: stringPointer(block.Value)}, nil
	case *bedrockruntimeTypes.ContentBlockMemberToolUse:
		input, err := converseDocumentToJSON(block.Value.Input)
		if err != nil {
			return nil, fmt.Errorf("decode tool input: %w", err)
		}
		return &dto.ClaudeMediaMessage{
			Type: "tool_use", Id: valueOrEmpty(block.Value.ToolUseId),
			Name: valueOrEmpty(block.Value.Name), Input: input,
		}, nil
	case *bedrockruntimeTypes.ContentBlockMemberReasoningContent:
		return converseReasoningToClaude(block.Value)
	case *bedrockruntimeTypes.ContentBlockMemberCachePoint:
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported Converse output content block %T", item)
	}
}

func converseReasoningToClaude(content bedrockruntimeTypes.ReasoningContentBlock) (*dto.ClaudeMediaMessage, error) {
	switch reasoning := content.(type) {
	case *bedrockruntimeTypes.ReasoningContentBlockMemberReasoningText:
		text := valueOrEmpty(reasoning.Value.Text)
		return &dto.ClaudeMediaMessage{
			Type: "thinking", Thinking: stringPointer(text), Signature: valueOrEmpty(reasoning.Value.Signature),
		}, nil
	case *bedrockruntimeTypes.ReasoningContentBlockMemberRedactedContent:
		return &dto.ClaudeMediaMessage{Type: "redacted_thinking", Data: string(reasoning.Value)}, nil
	default:
		return nil, fmt.Errorf("unsupported Converse reasoning block %T", content)
	}
}

// BridgeConverseStream emits the Claude SSE events the native Claude lane
// emits. It returns once messageStop has been bridged, then closes the SDK
// stream; metadata is held until then because message_delta needs it as usage.
func BridgeConverseStream(stream *bedrockruntime.ConverseStreamEventStream, messageID, model string, write func(string, any) error) (*dto.ClaudeUsage, error) {
	return bridgeConverseStream(stream, messageID, model, nil, write)
}

func bridgeConverseStream(stream *bedrockruntime.ConverseStreamEventStream, messageID, model string, cacheRead func(*int32), write func(string, any) error) (*dto.ClaudeUsage, error) {
	if stream == nil {
		return nil, fmt.Errorf("Converse stream is nil")
	}
	defer stream.Close()
	usage := &dto.ClaudeUsage{}
	stopReason := "end_turn"
	started, stopped := false, false
	activeToolBlocks := make(map[int]bool)
	for event := range stream.Events() {
		switch value := event.(type) {
		case *bedrockruntimeTypes.ConverseStreamOutputMemberMessageStart:
			started = true
			if err := write("message_start", converseMessageStart(messageID, model, value.Value.Role)); err != nil {
				return usage, err
			}
		case *bedrockruntimeTypes.ConverseStreamOutputMemberContentBlockStart:
			index := int(valueOrZero(value.Value.ContentBlockIndex))
			block := map[string]any{"type": "text", "text": ""}
			if tool, ok := value.Value.Start.(*bedrockruntimeTypes.ContentBlockStartMemberToolUse); ok {
				activeToolBlocks[index] = true
				block = map[string]any{
					"type": "tool_use", "id": valueOrEmpty(tool.Value.ToolUseId),
					"name": valueOrEmpty(tool.Value.Name), "input": map[string]any{},
				}
			}
			if err := write("content_block_start", map[string]any{
				"type": "content_block_start", "index": index, "content_block": block,
			}); err != nil {
				return usage, err
			}
		case *bedrockruntimeTypes.ConverseStreamOutputMemberContentBlockDelta:
			index := int(valueOrZero(value.Value.ContentBlockIndex))
			if err := bridgeConverseDelta(index, value.Value.Delta, activeToolBlocks, write); err != nil {
				return usage, err
			}
		case *bedrockruntimeTypes.ConverseStreamOutputMemberContentBlockStop:
			index := int(valueOrZero(value.Value.ContentBlockIndex))
			delete(activeToolBlocks, index)
			if err := write("content_block_stop", map[string]any{
				"type": "content_block_stop", "index": index,
			}); err != nil {
				return usage, err
			}
		case *bedrockruntimeTypes.ConverseStreamOutputMemberMessageStop:
			stopped = true
			stopReason = converseToClaudeStopReason(value.Value.StopReason)
		case *bedrockruntimeTypes.ConverseStreamOutputMemberMetadata:
			if cacheRead != nil && value.Value.Usage != nil {
				cacheRead(value.Value.Usage.CacheReadInputTokens)
			}
			usage = converseUsageToClaude(value.Value.Usage)
		case *bedrockruntimeTypes.UnknownUnionMember:
			return usage, fmt.Errorf("unknown Converse stream event %q", value.Tag)
		default:
			return usage, fmt.Errorf("unsupported Converse stream event %T", event)
		}
	}
	if err := stream.Err(); err != nil {
		return usage, err
	}
	if !started {
		return usage, fmt.Errorf("Converse stream ended before messageStart")
	}
	if !stopped {
		return usage, fmt.Errorf("Converse stream ended before messageStop")
	}
	if err := write("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": claudeConverseUsage(usage),
	}); err != nil {
		return usage, err
	}
	if err := write("message_stop", map[string]any{"type": "message_stop"}); err != nil {
		return usage, err
	}
	return usage, nil
}

func bridgeConverseDelta(index int, delta bedrockruntimeTypes.ContentBlockDelta, toolBlocks map[int]bool, write func(string, any) error) error {
	var converted map[string]any
	switch value := delta.(type) {
	case *bedrockruntimeTypes.ContentBlockDeltaMemberText:
		converted = map[string]any{"type": "text_delta", "text": value.Value}
	case *bedrockruntimeTypes.ContentBlockDeltaMemberToolUse:
		converted = map[string]any{"type": "input_json_delta", "partial_json": valueOrEmpty(value.Value.Input)}
	case *bedrockruntimeTypes.ContentBlockDeltaMemberReasoningContent:
		if reasoning, ok := value.Value.(*bedrockruntimeTypes.ReasoningContentBlockDeltaMemberText); ok {
			converted = map[string]any{"type": "thinking_delta", "thinking": reasoning.Value}
		}
		if signature, ok := value.Value.(*bedrockruntimeTypes.ReasoningContentBlockDeltaMemberSignature); ok {
			converted = map[string]any{"type": "signature_delta", "signature": signature.Value}
		}
	}
	if converted == nil {
		return nil
	}
	if _, ok := toolBlocks[index]; ok && converted["type"] != "text_delta" {
		converted["type"] = "input_json_delta"
	}
	return write("content_block_delta", map[string]any{
		"type": "content_block_delta", "index": index, "delta": converted,
	})
}

// DecodeConverseStreamEvent decodes a JSON event used by SDK-independent tests
// and callers that already hold the event payload.
func DecodeConverseStreamEvent(payload []byte) (map[string]json.RawMessage, error) {
	var event map[string]json.RawMessage
	if err := json.Unmarshal(payload, &event); err != nil {
		return nil, err
	}
	return event, nil
}

// DecodeConverseError maps a Bedrock ValidationException or
// ThrottlingException body to a NewAPIError with its HTTP status.
func DecodeConverseError(statusCode int, body []byte) *types.NewAPIError {
	var envelope struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &envelope)
	message := envelope.Message
	if message == "" {
		message = fmt.Sprintf("Bedrock request failed with status %d", statusCode)
	}
	return types.NewOpenAIError(fmt.Errorf("%s", message), types.ErrorCodeAwsInvokeError, statusCode)
}

// NewConverseErrorFromAWSError maps an SDK exception by its serialized status.
func NewConverseErrorFromAWSError(err error) *types.NewAPIError {
	return types.NewOpenAIError(err, types.ErrorCodeAwsInvokeError, getAwsErrorStatusCode(err))
}

func converseMessageStart(messageID, model string, role bedrockruntimeTypes.ConversationRole) map[string]any {
	roleName := string(role)
	if roleName == "" {
		roleName = "assistant"
	}
	return converseClaudeMessageStart(messageID, model, roleName)
}

func converseUsageToClaude(usage *bedrockruntimeTypes.TokenUsage) *dto.ClaudeUsage {
	converted := &dto.ClaudeUsage{}
	if usage == nil {
		return converted
	}
	converted.InputTokens = int(valueOrZero(usage.InputTokens))
	converted.OutputTokens = int(valueOrZero(usage.OutputTokens))
	converted.CacheReadInputTokens = int(valueOrZero(usage.CacheReadInputTokens))
	converted.CacheCreationInputTokens = int(valueOrZero(usage.CacheWriteInputTokens))
	return converted
}

// StreamConverseEventsToClaude bridges decoded Converse event payloads. The
// callback receives Claude event names and JSON-shaped payloads ready for the
// native Claude SSE writer.
func StreamConverseEventsToClaude(payloads [][]byte, messageID, model string, write func(string, any) error) (*dto.ClaudeUsage, error) {
	if write == nil {
		return nil, fmt.Errorf("Converse stream writer is nil")
	}
	usage := &dto.ClaudeUsage{}
	stopReason := "end_turn"
	started := false
	for _, payload := range payloads {
		var event ConverseStreamEvent
		if err := json.Unmarshal(payload, &event); err != nil {
			return usage, fmt.Errorf("decode Converse stream event: %w", err)
		}
		if event.MessageStart != nil {
			started = true
			role := event.MessageStart.Role
			if role == "" {
				role = "assistant"
			}
			if err := write("message_start", converseClaudeMessageStart(messageID, model, role)); err != nil {
				return usage, err
			}
		}
		if event.ContentBlockStart != nil {
			block := map[string]any{"type": "text", "text": ""}
			if event.ContentBlockStart.Start != nil && event.ContentBlockStart.Start.ToolUse != nil {
				tool := event.ContentBlockStart.Start.ToolUse
				block = map[string]any{"type": "tool_use", "id": tool.ToolUseID, "name": tool.Name, "input": map[string]any{}}
			}
			if err := write("content_block_start", map[string]any{
				"type": "content_block_start", "index": event.ContentBlockStart.ContentBlockIndex, "content_block": block,
			}); err != nil {
				return usage, err
			}
		}
		if event.ContentBlockDelta != nil {
			delta := map[string]any{}
			if event.ContentBlockDelta.Delta.Text != nil {
				delta = map[string]any{"type": "text_delta", "text": *event.ContentBlockDelta.Delta.Text}
			}
			if event.ContentBlockDelta.Delta.ToolUse != nil {
				delta = map[string]any{"type": "input_json_delta", "partial_json": event.ContentBlockDelta.Delta.ToolUse.Input}
			}
			if err := write("content_block_delta", map[string]any{
				"type": "content_block_delta", "index": event.ContentBlockDelta.ContentBlockIndex, "delta": delta,
			}); err != nil {
				return usage, err
			}
		}
		if event.ContentBlockStop != nil {
			if err := write("content_block_stop", map[string]any{
				"type": "content_block_stop", "index": event.ContentBlockStop.ContentBlockIndex,
			}); err != nil {
				return usage, err
			}
		}
		if event.MessageStop != nil {
			stopReason = converseJSONToClaudeStopReason(event.MessageStop.StopReason)
		}
		if event.Metadata != nil {
			usage = &dto.ClaudeUsage{
				InputTokens: event.Metadata.Usage.InputTokens, OutputTokens: event.Metadata.Usage.OutputTokens,
				CacheReadInputTokens:     event.Metadata.Usage.CacheReadInputTokens,
				CacheCreationInputTokens: event.Metadata.Usage.CacheWriteInputTokens,
			}
		}
	}
	if !started {
		return usage, fmt.Errorf("Converse stream ended before messageStart")
	}
	if err := write("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": stopReason, "stop_sequence": nil},
		"usage": claudeConverseUsage(usage),
	}); err != nil {
		return usage, err
	}
	return usage, write("message_stop", map[string]any{"type": "message_stop"})
}

func converseClaudeMessageStart(messageID, model, role string) map[string]any {
	return map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id": messageID, "type": "message", "role": role, "model": model,
			"content": []any{}, "usage": map[string]int{
				"input_tokens": 0, "output_tokens": 0,
				"cache_read_input_tokens": 0, "cache_creation_input_tokens": 0,
			},
		},
	}
}

func claudeConverseUsage(usage *dto.ClaudeUsage) map[string]int {
	return map[string]int{
		"input_tokens": usage.InputTokens, "output_tokens": usage.OutputTokens,
		"cache_read_input_tokens":     usage.CacheReadInputTokens,
		"cache_creation_input_tokens": usage.CacheCreationInputTokens,
	}
}

func converseDocumentToJSON(value bedrockdocument.Interface) (any, error) {
	if value == nil {
		return map[string]any{}, nil
	}
	var decoded any
	if err := value.UnmarshalSmithyDocument(&decoded); err != nil {
		return nil, err
	}
	return decoded, nil
}

func converseToClaudeStopReason(reason bedrockruntimeTypes.StopReason) string {
	switch reason {
	case "", bedrockruntimeTypes.StopReasonEndTurn:
		return "end_turn"
	case bedrockruntimeTypes.StopReasonMaxTokens, bedrockruntimeTypes.StopReasonModelContextWindowExceeded:
		return "max_tokens"
	case bedrockruntimeTypes.StopReasonStopSequence:
		return "stop_sequence"
	case bedrockruntimeTypes.StopReasonToolUse:
		return "tool_use"
	case bedrockruntimeTypes.StopReasonContentFiltered, bedrockruntimeTypes.StopReasonGuardrailIntervened:
		return "refusal"
	case bedrockruntimeTypes.StopReasonMalformedModelOutput:
		return "error"
	case bedrockruntimeTypes.StopReasonMalformedToolUse:
		return "tool_use"
	default:
		return string(reason)
	}
}

func converseJSONToClaudeStopReason(reason string) string {
	switch reason {
	case "", "end_turn":
		return "end_turn"
	case "max_tokens", "model_context_window_exceeded":
		return "max_tokens"
	case "stop_sequence":
		return "stop_sequence"
	case "tool_use":
		return "tool_use"
	case "content_filtered", "guardrail_intervened", "refusal":
		return "refusal"
	case "malformed_model_output":
		return "error"
	case "malformed_tool_use":
		return "tool_use"
	default:
		return reason
	}
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func valueOrZero[T ~int | ~int32 | ~int64](value *T) T {
	if value == nil {
		var zero T
		return zero
	}
	return *value
}
