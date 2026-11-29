package relayconvert

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func claudeChunk(t *testing.T, raw string) *dto.ClaudeResponse {
	t.Helper()
	var chunk dto.ClaudeResponse
	require.NoError(t, json.Unmarshal([]byte(raw), &chunk))
	return &chunk
}

// A client reading output_tokens must see the same count as one reading
// completion_tokens; reverting the field assignment leaves output_tokens 0.
func TestClaudeUsageFillsBothOutputTokenFields(t *testing.T) {
	usage := UsageFromClaudeAPIUsage(&dto.ClaudeUsage{InputTokens: 10, OutputTokens: 5})

	assert.Equal(t, 5, usage.CompletionTokens)
	assert.Equal(t, 5, usage.OutputTokens)
	assert.Equal(t, 10, usage.PromptTokens)
	assert.Equal(t, 15, usage.TotalTokens)
}

// An Anthropic stream reports input tokens on message_start and only output
// tokens on message_delta. Converting each chunk in isolation would emit
// prompt_tokens 0 on the terminal chunk and bill the whole stream as output.
func TestClaudeStreamChunkKeepsPromptTokensFromMessageStart(t *testing.T) {
	info := &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "claude-test"}
	state, err := NewResponseStreamState(
		types.RelayFormatClaude,
		types.RelayFormatOpenAI,
		ResponseStreamOptions{ID: "chatcmpl-fixed", Created: 1700000000},
	)
	require.NoError(t, err)

	start := claudeChunk(t, `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`)
	delta := claudeChunk(t, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`)

	startResults, err := ConvertStreamResponseChunk(nil, info, state, start)
	require.NoError(t, err)
	require.Len(t, startResults, 1)
	require.NotNil(t, startResults[0].Usage)
	assert.Equal(t, 4, startResults[0].Usage.PromptTokens)

	deltaResults, err := ConvertStreamResponseChunk(nil, info, state, delta)
	require.NoError(t, err)
	require.NotEmpty(t, deltaResults)

	// The chunk converter returns the accumulated usage, and the chunk that
	// carried usage repeats it on the wire for clients that only look there.
	terminalChunk := deltaResults[0].Value.(*dto.ChatCompletionsStreamResponse)
	require.NotNil(t, terminalChunk.Usage)
	assert.Equal(t, 4, terminalChunk.Usage.PromptTokens)
	assert.Equal(t, 2, terminalChunk.Usage.CompletionTokens)
	assert.Equal(t, 6, terminalChunk.Usage.TotalTokens)

	accumulated := state.Usage()
	require.NotNil(t, accumulated)
	assert.Equal(t, 4, accumulated.PromptTokens)
	assert.Equal(t, 2, accumulated.CompletionTokens)
}

// A chunk that carried no usage must not grow a usage object; otherwise every
// stream event would carry a full usage snapshot.
func TestClaudeStreamChunkWithoutUsageOmitsUsageObject(t *testing.T) {
	info := &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "claude-test"}
	state, err := NewResponseStreamState(
		types.RelayFormatClaude,
		types.RelayFormatOpenAI,
		ResponseStreamOptions{ID: "chatcmpl-fixed", Created: 1700000000},
	)
	require.NoError(t, err)

	start := claudeChunk(t, `{"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`)
	_, err = ConvertStreamResponseChunk(nil, info, state, start)
	require.NoError(t, err)

	textDelta := claudeChunk(t, `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`)
	results, err := ConvertStreamResponseChunk(nil, info, state, textDelta)
	require.NoError(t, err)
	require.Len(t, results, 1)

	chunk := results[0].Value.(*dto.ChatCompletionsStreamResponse)
	assert.Nil(t, chunk.Usage)
}

func newClaudeToResponsesStreamState(t *testing.T) *ResponseStreamState {
	t.Helper()
	state, err := NewResponseStreamState(
		types.RelayFormatClaude,
		types.RelayFormatOpenAIResponses,
		ResponseStreamOptions{ID: "resp-fixed", Created: 1700000000},
	)
	require.NoError(t, err)
	return state
}

func streamEventTypes(events []ChatToResponsesStreamEvent) []string {
	eventTypes := make([]string, 0, len(events))
	for _, event := range events {
		eventTypes = append(eventTypes, event.Type)
	}
	return eventTypes
}

func hostedToolStartChunk(t *testing.T) *dto.ClaudeResponse {
	return claudeChunk(t, `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"code_execution","input":{}}}`)
}

// Under the safe and strict tool loss policies a hosted-tool block with no
// Responses mapping ends the stream with a protocol-native failed response.
// The outcome must be Terminated rather than Dropped: the caller that only
// skipped the frame would keep forwarding content after response.failed.
func TestClaudeHostedStreamSafePolicyEmitsFailedResponse(t *testing.T) {
	for _, policy := range []types.ConversionLossPolicy{types.ConversionLossPolicySafe, types.ConversionLossPolicyStrict} {
		t.Run(string(policy), func(t *testing.T) {
			state := newClaudeToResponsesStreamState(t)
			bridge := NewClaudeHostedStreamBridge(&convmeta.Options{ToolLossPolicy: policy})

			events, outcome, err := bridge.Convert(hostedToolStartChunk(t), state)
			require.NoError(t, err)
			assert.Equal(t, ClaudeHostedStreamTerminated, outcome)

			eventTypes := streamEventTypes(events)
			assert.Contains(t, eventTypes, "error")
			assert.Contains(t, eventTypes, "response.failed")
			for _, event := range events {
				if event.Type == "error" {
					assert.Equal(t, "unsupported_tool", event.Payload.Code)
				}
				if event.Type == "response.failed" {
					require.NotNil(t, event.Payload.Response)
					assert.JSONEq(t, `"failed"`, string(event.Payload.Response.Status))
				}
			}
		})
	}
}

// The default allow policy keeps the block out of the stream and reports an
// ordinary error so the caller decides how to surface it.
func TestClaudeHostedStreamAllowPolicyReturnsError(t *testing.T) {
	state := newClaudeToResponsesStreamState(t)
	bridge := NewClaudeHostedStreamBridge(&convmeta.Options{ToolLossPolicy: types.ConversionLossPolicyAllow})

	events, outcome, err := bridge.Convert(hostedToolStartChunk(t), state)
	assert.Equal(t, ClaudeHostedStreamDropped, outcome)
	assert.Empty(t, events)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "code_execution")
}

// A hosted tool whose mapping does exist keeps streaming through the bridge,
// so the policy gates only the unmappable case.
func TestClaudeHostedStreamMappableToolStreamsUnderRestrictivePolicy(t *testing.T) {
	state := newClaudeToResponsesStreamState(t)
	bridge := NewClaudeHostedStreamBridge(&convmeta.Options{ToolLossPolicy: types.ConversionLossPolicyStrict})

	start := claudeChunk(t, `{"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"type":"search","query":"golang"}}}`)
	events, outcome, err := bridge.Convert(start, state)
	require.NoError(t, err)
	assert.Equal(t, ClaudeHostedStreamDropped, outcome)
	assert.Empty(t, events)

	stop := claudeChunk(t, `{"type":"content_block_stop","index":0}`)
	events, outcome, err = bridge.Convert(stop, state)
	require.NoError(t, err)
	assert.Equal(t, ClaudeHostedStreamDropped, outcome)
	assert.NotEmpty(t, events)
}

// An unknown Anthropic stop reason must not reach an OpenAI client verbatim;
// before the default was normalised the raw provider token was forwarded.
func TestStopReasonClaudeToOpenAILeavesNoProviderToken(t *testing.T) {
	assert.Equal(t, "stop", StopReasonClaudeToOpenAI("end_turn"))
	assert.Equal(t, "length", StopReasonClaudeToOpenAI("max_tokens"))
	assert.Equal(t, "tool_calls", StopReasonClaudeToOpenAI("tool_use"))
	assert.Equal(t, "stop", StopReasonClaudeToOpenAI("some_vendor_specific_reason"))
	assert.Equal(t, "stop", StopReasonClaudeToOpenAI(""))
}

// A message_delta that carries stop_sequence must keep it after the chunk is
// re-encoded; dropping the field loses the exact sequence that ended the turn.
func TestClaudeMessageDeltaKeepsStopSequence(t *testing.T) {
	chunk := claudeChunk(t, `{"type":"message_delta","delta":{"stop_reason":"stop_sequence","stop_sequence":"END"},"usage":{"output_tokens":2}}`)

	require.NotNil(t, chunk.Delta)
	require.NotNil(t, chunk.Delta.StopSequence)
	assert.Equal(t, "END", *chunk.Delta.StopSequence)

	encoded, err := json.Marshal(chunk)
	require.NoError(t, err)
	assert.JSONEq(t, `{"type":"message_delta","delta":{"stop_reason":"stop_sequence","stop_sequence":"END"},"usage":{"input_tokens":0,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":2,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}}`, string(encoded))
}

// Anthropic reports model_context_window_exceeded when the context window, not
// the caller's max_tokens, ended generation. Treating it as an unknown reason
// used to reach a Responses client as "completed", so the client retried the
// same oversized prompt instead of trimming it.
func TestContextWindowStopReasonIsIncomplete(t *testing.T) {
	assert.Equal(t, "length", StopReasonClaudeToOpenAI("model_context_window_exceeded"))

	status, details := ResponsesStatusFromChatFinishReason(StopReasonClaudeToOpenAI("model_context_window_exceeded"))
	assert.Equal(t, "incomplete", status)
	require.NotNil(t, details)
	assert.Equal(t, "max_output_tokens", details.Reason)

	converted, err := ConvertResponse(nil, &convmeta.Values{}, types.RelayFormatOpenAIResponses, &dto.ClaudeResponse{
		Type:       "message",
		Role:       "assistant",
		StopReason: "model_context_window_exceeded",
		Content:    []dto.ClaudeMediaMessage{{Type: "text", Text: func() *string { s := "partial"; return &s }()}},
	})
	require.NoError(t, err)
	responses := converted.Value.(*dto.OpenAIResponsesResponse)
	assert.JSONEq(t, `"incomplete"`, string(responses.Status))
	require.NotNil(t, responses.IncompleteDetails)
	assert.Equal(t, "max_output_tokens", responses.IncompleteDetails.Reason)
}
