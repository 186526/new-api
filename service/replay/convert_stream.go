package replay

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
)

// All four fixtures describe the same tool call and end of stream. Never
// substitute a captured response. A digest detects differing fixture versions.
var toolStreams = map[string][]string{
	string(types.RelayFormatOpenAI): {
		`{"choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_test","type":"function","function":{"name":"test","arguments":"{"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"}"}}]}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17,"prompt_tokens_details":{"cached_tokens":3}}}`,
	},
	types.RelayFormatClaude: {
		`{"type":"message_start","message":{"id":"msg_test","role":"assistant","type":"message","content":[],"usage":{"input_tokens":9,"cache_read_input_tokens":3,"output_tokens":0}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_test","name":"test","input":{}}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{}"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5}}`,
		`{"type":"message_stop"}`,
	},
	types.RelayFormatGemini: {
		`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"id":"call_test","name":"test","args":{}}}]}}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":5,"totalTokenCount":17,"cachedContentTokenCount":3}}`,
	},
	types.RelayFormatOpenAIResponses: {
		`{"type":"response.created","response":{"id":"resp_test","model":"test","status":"in_progress"}}`,
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_test","name":"test","call_id":"call_test","arguments":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_test","delta":"{}"}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_test","name":"test","call_id":"call_test","arguments":"{}"}}`,
		`{"type":"response.completed","response":{"id":"resp_test","model":"test","status":"completed","output":[{"type":"function_call","id":"fc_test","call_id":"call_test","name":"test","arguments":"{}"}],"usage":{"input_tokens":12,"output_tokens":5,"total_tokens":17,"input_tokens_details":{"cached_tokens":3}}}}`,
	},
}

func fixtureID(protocol string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(toolStreams[protocol], "\n"))))
}

func streamChunk(protocol string) any {
	switch protocol {
	case types.RelayFormatClaude:
		return &dto.ClaudeResponse{}
	case types.RelayFormatGemini:
		return &dto.GeminiChatResponse{}
	case types.RelayFormatOpenAIResponses:
		return &dto.ResponsesStreamResponse{}
	default:
		return &dto.ChatCompletionsStreamResponse{}
	}
}

// Request and response conversion travel in opposite directions.
func syntheticStream(ctx context.Context, upstream, client string, options *convmeta.Options) (*StreamReport, error) {
	state, err := relayconvert.NewResponseStreamState(types.RelayFormat(upstream), types.RelayFormat(client),
		relayconvert.ResponseStreamOptions{ID: "stream_test", Model: "test", Created: 1700000000, IncludeUsage: true})
	if err != nil {
		return nil, err
	}
	meta := &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "test", IsStream: true, Options: options,
		ClaudeConvertInfo: &convmeta.ClaudeConvertInfo{LastMessagesType: convmeta.LastMessageTypeNone}}
	report := &StreamReport{Terminal: "missing"}
	for _, wire := range toolStreams[upstream] {
		chunk := streamChunk(upstream)
		if ctx.Err() != nil || json.Unmarshal([]byte(wire), chunk) != nil {
			return nil, ErrInvalid
		}
		events, err := relayconvert.ConvertStreamResponseChunk(ctx, meta, state, chunk)
		if err != nil || report.record(client, events) != nil {
			return nil, ErrInvalid
		}
	}
	final, err := relayconvert.FinalizeStreamResponse(ctx, meta, state)
	if err != nil || report.record(client, final) != nil {
		return nil, ErrInvalid
	}
	report.Diagnostics = diagnosticCodes(state.Diagnostics())
	if usage := state.Usage(); usage != nil {
		report.Usage = &StreamUsage{Input: usage.PromptTokens, Output: usage.CompletionTokens,
			Cached: usage.PromptTokensDetails.CachedTokens, Reasoning: usage.CompletionTokenDetails.ReasoningTokens}
	}
	return report, nil
}

func (report *StreamReport) record(protocol string, results []relayconvert.ResponseResult) error {
	for _, result := range results {
		data, err := json.Marshal(result.Value)
		if err != nil || len(report.Events) >= 32 {
			return ErrInvalid
		}
		frame := gjson.ParseBytes(data)
		if payload := frame.Get("Payload"); payload.IsObject() {
			frame = payload
		}
		report.Events = append(report.Events, report.classify(protocol, frame))
	}
	return nil
}

func (report *StreamReport) classify(protocol string, frame gjson.Result) string {
	event := frame.Get("type").Str
	switch protocol {
	case types.RelayFormatClaude:
		if frame.Get("content_block.type").Str == "tool_use" {
			report.ToolCall = true
		}
		if event == "message_stop" || event == "error" {
			report.Terminal = event
		}
	case types.RelayFormatOpenAIResponses:
		if frame.Get("item.type").Str == "function_call" || frame.Get(`response.output.#(type=="function_call")`).Exists() {
			report.ToolCall = true
		}
		switch event {
		case "response.completed", "response.incomplete", "response.failed", "response.cancelled":
			report.Terminal = event
		}
	case types.RelayFormatGemini:
		event = "candidates"
		if frame.Get("candidates.0.content.parts.#(functionCall)").Exists() {
			report.ToolCall = true
			event = "functionCall"
		}
		if finish := frame.Get("candidates.0.finishReason").Str; finish != "" {
			report.Terminal = finish
			event += ".finishReason"
		}
	default:
		event = "delta"
		if frame.Get("choices.0.delta.tool_calls.0").Exists() {
			report.ToolCall = true
			event = "delta.tool_calls"
		}
		if finish := frame.Get("choices.0.finish_reason").Str; finish != "" {
			report.Terminal = finish
			event = "finish_reason"
		} else if !frame.Get("choices.0").Exists() && frame.Get("usage").IsObject() {
			event = "usage"
		}
	}
	return event
}
