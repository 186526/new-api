package oaichat

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Claude requires the call and its result on opposite sides, so the same three
// history facts have a different shape here: the assistant message carries one
// tool_use block per call, and every tool result is its own tool_result block
// in the following user message. Reasoning text is not replayed as a thinking
// block, because a thinking block is signed state and the gateway has no
// signature to replay.
func TestOpenAIChatToClaudeReplaysToolRoundTrip(t *testing.T) {
	reasoning := "consider the weather"
	maxTokens := uint(64)
	request := dto.GeneralOpenAIRequest{
		Model:     "claude-test",
		MaxTokens: &maxTokens,
		Messages: []dto.Message{
			{Role: "user", Content: "Compare the weather in Paris and Rome."},
			{
				Role:             "assistant",
				ReasoningContent: &reasoning,
				ToolCalls:        nil,
			},
			{Role: "tool", ToolCallId: "call_paris", Content: "15 degrees"},
			{Role: "tool", ToolCallId: "call_rome", Content: "21 degrees"},
			{Role: "assistant", Content: "Paris is colder."},
		},
	}
	request.Messages[1] = toolCallMessage(nil,
		functionToolCall("call_paris", "weather", `{"city":"Paris"}`),
		functionToolCall("call_rome", "weather", `{"city":"Rome"}`),
	)
	request.Messages[1].ReasoningContent = &reasoning

	got, err := OpenAIChatRequestToClaudeMessages(context.Background(), nil, request)
	require.NoError(t, err)

	require.Len(t, got.Messages, 4)
	assert.Equal(t, "user", got.Messages[0].Role)

	assistant := got.Messages[1]
	assert.Equal(t, "assistant", assistant.Role)
	blocks, ok := assistant.Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, blocks, 3)
	// An assistant turn with no text is still a valid assistant message, so it
	// gets the placeholder Claude requires before the calls.
	assert.Equal(t, "text", blocks[0].Type)
	assert.Equal(t, "...", blocks[0].GetText())
	for index, want := range []struct{ id, city string }{
		{"call_paris", "Paris"},
		{"call_rome", "Rome"},
	} {
		block := blocks[index+1]
		assert.Equal(t, "tool_use", block.Type)
		assert.Equal(t, want.id, block.Id)
		assert.Equal(t, "weather", block.Name)
		assert.Equal(t, map[string]any{"city": want.city}, block.Input)
	}

	results := got.Messages[2]
	assert.Equal(t, "user", results.Role)
	resultBlocks, ok := results.Content.([]dto.ClaudeMediaMessage)
	require.True(t, ok)
	require.Len(t, resultBlocks, 2)
	for index, want := range []struct{ id, content string }{
		{"call_paris", "15 degrees"},
		{"call_rome", "21 degrees"},
	} {
		assert.Equal(t, "tool_result", resultBlocks[index].Type)
		assert.Equal(t, want.id, resultBlocks[index].ToolUseId)
		assert.Equal(t, want.content, resultBlocks[index].Content)
	}

	assert.Equal(t, "assistant", got.Messages[3].Role)
	assert.Equal(t, "Paris is colder.", got.Messages[3].Content)
}
