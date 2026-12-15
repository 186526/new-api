package relayconvert

// The Claude assertions in this file are the second half of the chain M103
// starts: UsageFromOpenAI reads completion_tokens_details.reasoning_tokens and
// writes ClaudeUsage.OutputTokensDetails.thinking_tokens. A native Responses
// upstream reports the count as output_tokens_details.reasoning_tokens instead,
// so usageFromResponsesUsage must keep that object on the shared usage and hand
// its dialect to the Chat-shaped field before the Claude bridge can see it.
//
// The native-shape cases decode the usage object the Responses API itself
// sends, convert through the real registry, and read thinking_tokens back out
// of the serialized Claude body, which is the member the client receives.

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const responsesUsageReasoningTokens = 40

// responsesUsageAnswer is a minimal completed Responses answer whose usage is
// the one the test passes in, so each case differs only in the usage shape.
func responsesUsageAnswer(usage *dto.Usage) *dto.OpenAIResponsesResponse {
	return &dto.OpenAIResponsesResponse{
		ID:     "resp_thinking",
		Object: "response",
		Model:  "gpt-test",
		Status: []byte(`"completed"`),
		Output: []dto.ResponsesOutput{
			{
				Type:    "message",
				Role:    "assistant",
				Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "answer"}},
			},
		},
		Usage: usage,
	}
}

// responsesNativeUsageJSON decodes the usage object the Responses API itself
// sends, so the fixture stays on the same wire path production traffic takes.
func responsesNativeUsageJSON(t *testing.T) *dto.OpenAIResponsesResponse {
	t.Helper()
	var response dto.OpenAIResponsesResponse
	require.NoError(t, json.Unmarshal([]byte(`{
		"id": "resp_thinking",
		"object": "response",
		"model": "gpt-test",
		"status": "completed",
		"output": [
			{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "answer"}]}
		],
		"usage": {
			"input_tokens": 100,
			"output_tokens": 120,
			"total_tokens": 220,
			"output_tokens_details": {"reasoning_tokens": 40}
		}
	}`), &response))
	return &response
}

func thinkingTokensOf(t *testing.T, usage *dto.ClaudeUsage) int {
	t.Helper()
	require.NotNil(t, usage, "the Claude answer must carry usage")
	require.NotNil(t, usage.OutputTokensDetails, "output_tokens_details must reach the Claude wire")
	return usage.OutputTokensDetails.ThinkingTokens
}

// requireThinkingTokensOnWire reads the count back out of the serialized body,
// which is the member the client parses; a Go field the encoder omits would
// otherwise pass every assertion above. It returns the encoded JSON so a
// failing run shows what the client actually received.
func requireThinkingTokensOnWire(t *testing.T, body any, want int) string {
	t.Helper()
	encoded, err := json.Marshal(body)
	require.NoError(t, err)
	var wire struct {
		Usage struct {
			OutputTokensDetails *struct {
				ThinkingTokens int `json:"thinking_tokens"`
			} `json:"output_tokens_details"`
		} `json:"usage"`
	}
	require.NoError(t, json.Unmarshal(encoded, &wire))
	require.NotNil(t, wire.Usage.OutputTokensDetails,
		"the serialized body must carry usage.output_tokens_details: %s", encoded)
	require.Equal(t, want, wire.Usage.OutputTokensDetails.ThinkingTokens,
		"serialized thinking_tokens: %s", encoded)
	return string(encoded)
}

// convertResponsesStreamToClaude drives the real registry stream state and
// returns every Claude frame it produced, from the chunks and from finalize.
// The completing chunk emits message_delta, so collecting only the finalize
// output would miss the frame that carries usage.
func convertResponsesStreamToClaude(t *testing.T, answer *dto.OpenAIResponsesResponse) []*dto.ClaudeResponse {
	t.Helper()
	state, err := NewResponseStreamState(
		types.RelayFormatOpenAIResponses,
		types.RelayFormatClaude,
		ResponseStreamOptions{ID: "stream_fixed", Model: "gpt-test"},
	)
	require.NoError(t, err)
	info := goldenInfo()

	var outputs []*dto.ClaudeResponse
	collect := func(results []ResponseResult) {
		for _, result := range results {
			if claude, ok := result.Value.(*dto.ClaudeResponse); ok {
				outputs = append(outputs, claude)
			}
		}
	}
	for _, event := range []*dto.ResponsesStreamResponse{
		{Type: "response.created", Response: &dto.OpenAIResponsesResponse{ID: "resp_thinking"}},
		{Type: "response.output_text.delta", Delta: "answer"},
		{Type: "response.completed", Response: answer},
	} {
		results, err := ConvertStreamResponseChunk(nil, info, state, event)
		require.NoError(t, err)
		collect(results)
	}
	finalResults, err := FinalizeStreamResponse(nil, info, state)
	require.NoError(t, err)
	collect(finalResults)
	return outputs
}

func terminalMessageDelta(t *testing.T, outputs []*dto.ClaudeResponse) *dto.ClaudeResponse {
	t.Helper()
	var delta *dto.ClaudeResponse
	for _, output := range outputs {
		if output.Type == "message_delta" {
			delta = output
		}
	}
	require.NotNil(t, delta, "the stream must end with a message_delta carrying usage")
	return delta
}

// Responses-native usage, non-streaming, through the real registry. Without the
// mirror in usageFromResponsesUsage the Claude answer carries no
// output_tokens_details at all.
func TestRegistryResponsesNativeUsageCarriesClaudeThinkingNonStream(t *testing.T) {
	result, err := ConvertResponse(nil, goldenInfo(), types.RelayFormatClaude, responsesNativeUsageJSON(t))
	require.NoError(t, err)

	claude, ok := result.Value.(*dto.ClaudeResponse)
	require.True(t, ok, "expected a Claude message, got %T", result.Value)
	assert.Equal(t, responsesUsageReasoningTokens, thinkingTokensOf(t, claude.Usage))
	assert.Equal(t, 120, claude.Usage.OutputTokens)
	t.Logf("non-streaming client usage: %s",
		requireThinkingTokensOnWire(t, claude, responsesUsageReasoningTokens))

	// The registry reports the same usage it put on the body.
	require.NotNil(t, result.Usage)
	assert.Equal(t, responsesUsageReasoningTokens, result.Usage.CompletionTokenDetails.ReasoningTokens)
	require.NotNil(t, result.Usage.OutputTokensDetails)
	assert.Equal(t, responsesUsageReasoningTokens, result.Usage.OutputTokensDetails.ReasoningTokens)
}

// Responses-native usage, streaming, through the real registry. The native
// detail object arrives only on response.completed, so the terminal
// message_delta is the frame that can carry thinking_tokens.
func TestRegistryResponsesNativeUsageCarriesClaudeThinkingStream(t *testing.T) {
	outputs := convertResponsesStreamToClaude(t, responsesNativeUsageJSON(t))

	delta := terminalMessageDelta(t, outputs)
	assert.Equal(t, responsesUsageReasoningTokens, thinkingTokensOf(t, delta.Usage))
	assert.Equal(t, 120, delta.Usage.OutputTokens)
	t.Logf("streaming terminal delta: %s",
		requireThinkingTokensOnWire(t, delta, responsesUsageReasoningTokens))
}

// The Chat-shaped usage an OpenAI-compatible upstream sends still round-trips
// through both entry points; the native mirror must not disturb it.
func TestRegistryChatShapedUsageStillCarriesClaudeThinking(t *testing.T) {
	answer := responsesUsageAnswer(&dto.Usage{
		InputTokens:  100,
		OutputTokens: 120,
		TotalTokens:  220,
		CompletionTokenDetails: dto.OutputTokenDetails{
			ReasoningTokens: responsesUsageReasoningTokens,
			TextTokens:      80,
		},
	})

	result, err := ConvertResponse(nil, goldenInfo(), types.RelayFormatClaude, answer)
	require.NoError(t, err)
	claude, ok := result.Value.(*dto.ClaudeResponse)
	require.True(t, ok)
	assert.Equal(t, responsesUsageReasoningTokens, thinkingTokensOf(t, claude.Usage))

	delta := terminalMessageDelta(t, convertResponsesStreamToClaude(t, answer))
	assert.Equal(t, responsesUsageReasoningTokens, thinkingTokensOf(t, delta.Usage))
}

// Both shapes present with different counts: the native Responses dialect is
// authoritative on this route and replaces the Chat copy wholesale, so the
// Claude wire reports the native count rather than merging or preferring the
// Chat field. The precedence is decided in usageFromResponsesUsage; this test
// pins what the client actually reads on both entry points.
func TestRegistryBothUsageShapesPreferNativeReasoningTokens(t *testing.T) {
	const chatReasoningTokens = 33
	answer := responsesUsageAnswer(&dto.Usage{
		InputTokens:            100,
		OutputTokens:           120,
		TotalTokens:            220,
		OutputTokensDetails:    &dto.OutputTokenDetails{ReasoningTokens: responsesUsageReasoningTokens},
		CompletionTokenDetails: dto.OutputTokenDetails{ReasoningTokens: chatReasoningTokens},
	})

	result, err := ConvertResponse(nil, goldenInfo(), types.RelayFormatClaude, answer)
	require.NoError(t, err)
	claude, ok := result.Value.(*dto.ClaudeResponse)
	require.True(t, ok)
	assert.Equal(t, responsesUsageReasoningTokens, thinkingTokensOf(t, claude.Usage))

	require.NotNil(t, result.Usage)
	assert.Equal(t, responsesUsageReasoningTokens, result.Usage.CompletionTokenDetails.ReasoningTokens,
		"the native dialect replaces the Chat copy on this route")
	require.NotNil(t, result.Usage.OutputTokensDetails)
	assert.Equal(t, responsesUsageReasoningTokens, result.Usage.OutputTokensDetails.ReasoningTokens,
		"the native field keeps its own value")

	delta := terminalMessageDelta(t, convertResponsesStreamToClaude(t, answer))
	assert.Equal(t, responsesUsageReasoningTokens, thinkingTokensOf(t, delta.Usage))
}
