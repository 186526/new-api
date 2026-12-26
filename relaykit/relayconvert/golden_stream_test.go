package relayconvert

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Synthetic provider events. The source item ID differs from the call ID
// that the client must use to submit the next tool result.
func goldenToolStreams() map[types.RelayFormat][]any {
	return map[types.RelayFormat][]any{
		types.RelayFormatOpenAI: {
			chatStreamChunk(`{"choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Check file."}}]}`),
			chatStreamChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_palette","type":"function","function":{"name":"read_file","arguments":"{\"file_path\":"}}]}}]}`),
			chatStreamChunk(`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"palette.txt\"}"}}]}}]}`),
			chatStreamChunk(`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17,"prompt_tokens_details":{"cached_tokens":3},"completion_tokens_details":{"reasoning_tokens":2}}}`),
		},
		types.RelayFormatClaude: {
			claudeStreamChunk(`{"type":"message_start","message":{"id":"msg_palette","type":"message","role":"assistant","content":[],"usage":{"input_tokens":9,"cache_read_input_tokens":3,"output_tokens":0}}}`),
			claudeStreamChunk(`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`),
			claudeStreamChunk(`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"Check file."}}`),
			claudeStreamChunk(`{"type":"content_block_stop","index":0}`),
			claudeStreamChunk(`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_palette","name":"read_file","input":{}}}`),
			claudeStreamChunk(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"file_path\":"}}`),
			claudeStreamChunk(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"palette.txt\"}"}}`),
			claudeStreamChunk(`{"type":"content_block_stop","index":1}`),
			claudeStreamChunk(`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":5,"output_tokens_details":{"thinking_tokens":2}}}`),
			claudeStreamChunk(`{"type":"message_stop"}`),
		},
		types.RelayFormatGemini: {
			geminiStreamChunk(`{"candidates":[{"content":{"role":"model","parts":[{"thought":true,"text":"Check file."}]}}]}`),
			geminiStreamChunk(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"id":"call_palette","name":"read_file","args":{"file_path":"palette.txt"}}}]}}],"usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3,"thoughtsTokenCount":2,"totalTokenCount":17,"cachedContentTokenCount":3}}`),
		},
		types.RelayFormatOpenAIResponses: {
			responsesStreamChunk(`{"type":"response.created","response":{"id":"resp_palette","model":"gpt-test","status":"in_progress"}}`),
			responsesStreamChunk(`{"type":"response.reasoning_summary_text.delta","output_index":0,"item_id":"rs_palette","delta":"Check file."}`),
			responsesStreamChunk(`{"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_palette","name":"read_file","call_id":"call_palette","arguments":""}}`),
			responsesStreamChunk(`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_palette","delta":"{\"file_path\":"}`),
			responsesStreamChunk(`{"type":"response.function_call_arguments.delta","output_index":1,"item_id":"fc_palette","delta":"\"palette.txt\"}"}`),
			responsesStreamChunk(`{"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_palette","name":"read_file","call_id":"call_palette","arguments":"{\"file_path\":\"palette.txt\"}"}}`),
			responsesStreamChunk(`{"type":"response.completed","response":{"id":"resp_palette","model":"gpt-test","status":"completed","output":[{"type":"reasoning","id":"rs_palette","summary":[{"type":"summary_text","text":"Check file."}]},{"type":"function_call","id":"fc_palette","call_id":"call_palette","name":"read_file","arguments":"{\"file_path\":\"palette.txt\"}"}],"usage":{"input_tokens":12,"output_tokens":5,"total_tokens":17,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}}`),
		},
	}
}

func TestGoldenStreamToolUsage(t *testing.T) {
	streams := goldenToolStreams()
	runGoldenMatrix(t, "tools", func(t *testing.T, route goldenRoute) {
		events, state := replayGoldenStream(t, route, streams[route.from])
		t.Run("usage", func(t *testing.T) { checkGoldenUsage(t, route.from, state.Usage()) })
		require.Empty(t, state.Diagnostics())
		encoded, err := json.Marshal(events)
		require.NoError(t, err)
		wire := gjson.ParseBytes(encoded)
		t.Run("completion", func(t *testing.T) { checkToolCompletion(t, route.to, wire) })
		t.Run("call", func(t *testing.T) { checkStreamCall(t, route.to, wire) })
	})
}

func checkToolCompletion(t *testing.T, format types.RelayFormat, wire gjson.Result) {
	t.Helper()
	switch format {
	case types.RelayFormatOpenAI:
		require.Len(t, wire.Get(`#(choices.0.finish_reason=="tool_calls")#`).Array(), 1)
	case types.RelayFormatOpenAIResponses:
		require.Len(t, wire.Get(`#(Type=="response.completed")#`).Array(), 1)
		require.Equal(t, "completed", wire.Get(`#(Type=="response.completed").Payload.response.status`).String())
	case types.RelayFormatClaude:
		require.Len(t, wire.Get(`#(type=="message_stop")#`).Array(), 1)
		require.Equal(t, "tool_use", wire.Get(`#(type=="message_delta").delta.stop_reason`).String())
	case types.RelayFormatGemini:
		require.Len(t, wire.Get(`#(candidates.0.finishReason=="STOP")#`).Array(), 1)
	}
}

func checkStreamCall(t *testing.T, format types.RelayFormat, wire gjson.Result) {
	t.Helper()
	var id, name, args string
	switch format {
	case types.RelayFormatOpenAI:
		calls := wire.Get("#.choices.0.delta.tool_calls.0")
		id, name = calls.Get("0.id").String(), calls.Get("0.function.name").String()
		args = joinGoldenDeltas(calls, "#.function.arguments")
	case types.RelayFormatOpenAIResponses:
		call := wire.Get(`#(Type=="response.completed").Payload.response.output.#(type=="function_call")`)
		id, name, args = call.Get("call_id").String(), call.Get("name").String(), call.Get("arguments").String()
	case types.RelayFormatClaude:
		call := wire.Get(`#(content_block.type=="tool_use").content_block`)
		id, name = call.Get("id").String(), call.Get("name").String()
		args = joinGoldenDeltas(wire, "#.delta.partial_json")
	case types.RelayFormatGemini:
		parts := wire.Get("#.candidates.0.content.parts|@flatten")
		call := parts.Get("#(functionCall).functionCall")
		id, name, args = call.Get("id").String(), call.Get("name").String(), call.Get("args").String()
	}
	require.Equal(t, "call_palette", id)
	require.Equal(t, "read_file", name)
	require.JSONEq(t, `{"file_path":"palette.txt"}`, args)
}

func joinGoldenDeltas(events gjson.Result, path string) string {
	var text strings.Builder
	for _, delta := range events.Get(path).Array() {
		text.WriteString(delta.String())
	}
	return text.String()
}

func TestGoldenStreamDiagnostics(t *testing.T) {
	info := goldenInfo()
	state, err := NewResponseStreamState(types.RelayFormatOpenAIResponses, types.RelayFormatOpenAI, ResponseStreamOptions{})
	require.NoError(t, err)
	for _, source := range []string{
		`{"type":"response.file_search_call.in_progress"}`,
		`{"type":"response.file_search_call.completed"}`,
	} {
		results, err := ConvertStreamResponseChunk(t.Context(), info, state, responsesStreamChunk(source))
		require.NoError(t, err)
		require.Empty(t, results)
	}
	diagnostics := state.Diagnostics()
	require.Len(t, diagnostics, 1)
	require.Equal(t, "hosted_tool_event_unrepresentable", diagnostics[0].Code)
	require.Equal(t, "type", diagnostics[0].Path)
	require.Equal(t, types.ConversionDiagnosticError, diagnostics[0].Severity)
	require.Equal(t, state.From, diagnostics[0].From)
	require.Equal(t, state.To, diagnostics[0].To)

	// Deferred loss is reported on the next output only and remains on state.
	for _, text := range []string{"Hello", " world"} {
		chunk := responsesStreamChunk(`{"type":"response.output_text.delta"}`)
		chunk.Delta = text
		results, err := ConvertStreamResponseChunk(t.Context(), info, state, chunk)
		require.NoError(t, err)
		require.NotEmpty(t, results)
		for _, result := range results {
			require.Equal(t, diagnostics, result.Diagnostics)
			diagnostics = nil
		}
	}
	require.Len(t, state.Diagnostics(), 1)
}
