// Package oairesponses_test drives the Responses-to-Claude failure from
// outside the package: a native Responses upstream reports its output
// breakdown as output_tokens_details, and before usageFromResponsesUsage read
// that field every /v1/messages answer on this route reported
// thinking_tokens as zero.
//
// The external package is required, not stylistic: package oairesponses is
// imported by relayconvert, so an in-package test cannot drive the registry
// that the four numbered paths below run through.
package oairesponses_test

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testThinkingTokens = 40

// nativeResponsesUsage is the shape the Responses API actually sends: the
// reasoning breakdown sits in output_tokens_details, and
// completion_tokens_details stays zero.
func nativeResponsesUsage() *dto.Usage {
	return &dto.Usage{
		InputTokens:         100,
		OutputTokens:        testThinkingTokens,
		TotalTokens:         140,
		OutputTokensDetails: &dto.OutputTokenDetails{ReasoningTokens: testThinkingTokens},
	}
}

// chatShapedUsage is the control: the same count delivered the way a Chat
// upstream reports it, which already reached the Claude bridge before the fix.
func chatShapedUsage() *dto.Usage {
	return &dto.Usage{
		PromptTokens:           100,
		CompletionTokens:       testThinkingTokens,
		TotalTokens:            140,
		CompletionTokenDetails: dto.OutputTokenDetails{ReasoningTokens: testThinkingTokens},
	}
}

func testInfo() *convmeta.Values {
	return &convmeta.Values{ChannelMetaAttached: true, UpstreamModelName: "upstream-model"}
}

// thinkingTokensOf reads the number the client actually receives.
func thinkingTokensOf(t *testing.T, usage *dto.ClaudeUsage) int {
	t.Helper()
	require.NotNil(t, usage, "claude usage must be present")
	require.NotNil(t, usage.OutputTokensDetails, "output_tokens_details must reach the client")
	return usage.OutputTokensDetails.ThinkingTokens
}

// Path 1 (control): /v1/messages non-streaming over a Chat-shaped upstream.
func TestClaudeThinkingTokensFromChatNonStream(t *testing.T) {
	result, err := relayconvert.ConvertResponse(nil, testInfo(), types.RelayFormatClaude, &dto.OpenAITextResponse{
		Id:    "chatcmpl_1",
		Model: "upstream-model",
		Choices: []dto.OpenAITextResponseChoice{{
			Message:      dto.Message{Role: "assistant", Content: "final"},
			FinishReason: "stop",
		}},
		Usage: *chatShapedUsage(),
	})
	require.NoError(t, err)
	claude, ok := result.Value.(*dto.ClaudeResponse)
	require.True(t, ok)
	assert.Equal(t, testThinkingTokens, thinkingTokensOf(t, claude.Usage))
}

// Path 2 (control): /v1/messages streaming over a Chat-shaped upstream.
func TestClaudeThinkingTokensFromChatStream(t *testing.T) {
	state, err := relayconvert.NewResponseStreamState(
		types.RelayFormatOpenAI,
		types.RelayFormatClaude,
		relayconvert.ResponseStreamOptions{ID: "chatcmpl_1", Model: "upstream-model"},
	)
	require.NoError(t, err)

	var terminal *dto.ClaudeResponse
	for _, chunk := range []*dto.ChatCompletionsStreamResponse{
		{
			Id:      "chatcmpl_1",
			Model:   "upstream-model",
			Choices: []dto.ChatCompletionsStreamResponseChoice{{Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Content: strPtr("final")}}},
		},
		{
			Id:      "chatcmpl_1",
			Model:   "upstream-model",
			Choices: []dto.ChatCompletionsStreamResponseChoice{{FinishReason: strPtr("stop")}},
			Usage:   chatShapedUsage(),
		},
	} {
		results, err := relayconvert.ConvertStreamResponseChunk(nil, testInfo(), state, chunk)
		require.NoError(t, err)
		for _, r := range results {
			if c, ok := r.Value.(*dto.ClaudeResponse); ok && c.Type == "message_delta" {
				terminal = c
			}
		}
	}
	require.NotNil(t, terminal, "stream must end with a message_delta")
	assert.Equal(t, testThinkingTokens, thinkingTokensOf(t, terminal.Usage))
}

// Path 3: /v1/messages non-streaming over a native Responses upstream. This is
// the case the review caught: the Claude fill was correct but received a zero
// because usageFromResponsesUsage never read output_tokens_details. Removing
// the mapping in that function fails this test.
func TestClaudeThinkingTokensFromNativeResponsesNonStream(t *testing.T) {
	result, err := relayconvert.ConvertResponse(nil, testInfo(), types.RelayFormatClaude, &dto.OpenAIResponsesResponse{
		ID:    "resp_1",
		Model: "upstream-model",
		Output: []dto.ResponsesOutput{{
			Type: "message", Role: "assistant",
			Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "final"}},
		}},
		Usage: nativeResponsesUsage(),
	})
	require.NoError(t, err)
	claude, ok := result.Value.(*dto.ClaudeResponse)
	require.True(t, ok)
	assert.Equal(t, testThinkingTokens, thinkingTokensOf(t, claude.Usage))
}

// Path 4: /v1/messages streaming over a native Responses upstream.
func TestClaudeThinkingTokensFromNativeResponsesStream(t *testing.T) {
	state, err := relayconvert.NewResponseStreamState(
		types.RelayFormatOpenAIResponses,
		types.RelayFormatClaude,
		relayconvert.ResponseStreamOptions{ID: "resp_1", Model: "upstream-model"},
	)
	require.NoError(t, err)

	var terminal *dto.ClaudeResponse
	for _, event := range []*dto.ResponsesStreamResponse{
		{Type: "response.output_text.delta", Delta: "final"},
		{
			Type: "response.completed",
			Response: &dto.OpenAIResponsesResponse{
				ID:    "resp_1",
				Model: "upstream-model",
				Usage: nativeResponsesUsage(),
			},
		},
	} {
		results, err := relayconvert.ConvertStreamResponseChunk(nil, testInfo(), state, event)
		require.NoError(t, err)
		for _, r := range results {
			if c, ok := r.Value.(*dto.ClaudeResponse); ok && c.Type == "message_delta" {
				terminal = c
			}
		}
	}
	require.NotNil(t, terminal, "stream must end with a message_delta")
	assert.Equal(t, testThinkingTokens, thinkingTokensOf(t, terminal.Usage))
}

// The native dialect is authoritative for the Responses wire shape, so it
// replaces the Chat-shaped copy rather than merging into it. Both fields
// non-zero must still yield one count, never their sum.
func TestNativeResponsesUsageReplacesChatDialect(t *testing.T) {
	usage := relayconvert.UsageFromResponsesUsage(&dto.Usage{
		InputTokens:            100,
		OutputTokens:           50,
		CompletionTokenDetails: dto.OutputTokenDetails{ReasoningTokens: 7, TextTokens: 9},
		OutputTokensDetails:    &dto.OutputTokenDetails{ReasoningTokens: testThinkingTokens},
	})
	assert.Equal(t, testThinkingTokens, usage.CompletionTokenDetails.ReasoningTokens)
	assert.Zero(t, usage.CompletionTokenDetails.TextTokens, "one dialect wins wholesale")
}

// A provider that omits output_tokens_details keeps the Chat-shaped copy, so
// the fix cannot regress an upstream that only sends completion_tokens_details.
func TestResponsesUsageWithoutNativeDialectKeepsChatCopy(t *testing.T) {
	usage := relayconvert.UsageFromResponsesUsage(&dto.Usage{
		InputTokens:            100,
		OutputTokens:           50,
		CompletionTokenDetails: dto.OutputTokenDetails{ReasoningTokens: 7},
	})
	assert.Equal(t, 7, usage.CompletionTokenDetails.ReasoningTokens)
}

// The number must survive serialization as the nested object the client reads,
// not merely as a Go field.
func TestNativeResponsesThinkingTokensWireShape(t *testing.T) {
	result, err := relayconvert.ConvertResponse(nil, testInfo(), types.RelayFormatClaude, &dto.OpenAIResponsesResponse{
		ID:    "resp_1",
		Model: "upstream-model",
		Usage: nativeResponsesUsage(),
	})
	require.NoError(t, err)
	encoded, err := json.Marshal(result.Value)
	require.NoError(t, err)
	assert.Contains(t, string(encoded), `"output_tokens_details":{"thinking_tokens":40}`)
}

func strPtr(s string) *string { return &s }
