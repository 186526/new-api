package oaichat

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func toolCallMessage(content any, calls ...dto.ToolCallRequest) dto.Message {
	message := dto.Message{Role: "assistant", Content: content}
	message.SetToolCalls(calls)
	return message
}

func functionToolCall(id, name, arguments string) dto.ToolCallRequest {
	return dto.ToolCallRequest{
		ID:       id,
		Type:     "function",
		Function: dto.FunctionRequest{Name: name, Arguments: arguments},
	}
}

// A replayed tool round trip keeps the entry shapes apart: the model entry
// carries the functionCall with the client's call id, the tool result is a
// separate user entry whose functionResponse back-references that id, and the
// reasoning text comes back as a thought part on the Antigravity path.
func TestOpenAIChatToGeminiReplaysToolRoundTrip(t *testing.T) {
	reasoning := "I should look up the weather."
	maxTokens := uint(64)
	request := dto.GeneralOpenAIRequest{
		Model:     "gemini-test",
		MaxTokens: &maxTokens,
		Messages: []dto.Message{
			{Role: "user", Content: "What is the weather in Paris?"},
			{
				Role:    "assistant",
				Content: "Checking.",
			},
			{Role: "tool", ToolCallId: "call_weather", Content: `{"degrees":15}`},
			{Role: "assistant", Content: "It is 15 degrees."},
		},
	}
	request.Messages[1] = toolCallMessage(request.Messages[1].Content, functionToolCall("call_weather", "get_weather", `{"city":"Paris"}`))
	request.Messages[1].ReasoningContent = &reasoning
	info := &convmeta.Values{Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{ReplayReasoningAsThought: true}}}

	got, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), request, info)
	require.NoError(t, err)

	require.Len(t, got.Contents, 4)
	assert.Equal(t, "user", got.Contents[0].Role)
	assert.Equal(t, "model", got.Contents[1].Role)

	model := got.Contents[1].Parts
	require.Len(t, model, 3)
	assert.Equal(t, "I should look up the weather.", model[0].Text)
	assert.True(t, model[0].Thought)
	assert.Empty(t, model[0].ThoughtSignature)
	require.NotNil(t, model[1].FunctionCall)
	assert.Equal(t, "call_weather", model[1].FunctionCall.ID)
	assert.Equal(t, "get_weather", model[1].FunctionCall.FunctionName)
	assert.Equal(t, map[string]any{"city": "Paris"}, model[1].FunctionCall.Arguments)
	assert.Equal(t, "Checking.", model[2].Text)

	assert.Equal(t, "user", got.Contents[2].Role)
	require.Len(t, got.Contents[2].Parts, 1)
	response := got.Contents[2].Parts[0].FunctionResponse
	require.NotNil(t, response)
	assert.Equal(t, "get_weather", response.Name)
	assert.Equal(t, map[string]any{"degrees": float64(15)}, response.Response)
	assert.JSONEq(t, `"call_weather"`, string(response.ID))

	assert.Equal(t, "model", got.Contents[3].Role)
	require.Len(t, got.Contents[3].Parts, 1)
	assert.Equal(t, "It is 15 degrees.", got.Contents[3].Parts[0].Text)
}

// Parallel results land in one Content, as Gemini requires, and each part keeps
// its own call id.
func TestOpenAIChatToGeminiKeepsParallelToolResultsInOneContent(t *testing.T) {
	request := dto.GeneralOpenAIRequest{
		Model: "gemini-test",
		Messages: []dto.Message{
			{Role: "user", Content: "Compare a and b."},
			toolCallMessage(nil,
				functionToolCall("call_a", "lookup_a", `{}`),
				functionToolCall("call_b", "lookup_b", `{}`),
			),
			{Role: "tool", ToolCallId: "call_a", Content: `{"value":"a"}`},
			{Role: "tool", ToolCallId: "call_b", Content: `{"value":"b"}`},
		},
	}

	got, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), request, &convmeta.Values{})
	require.NoError(t, err)

	require.Len(t, got.Contents, 3)
	assert.Equal(t, "user", got.Contents[0].Role)

	require.Len(t, got.Contents[1].Parts, 2)
	assert.Equal(t, "call_a", got.Contents[1].Parts[0].FunctionCall.ID)
	assert.Equal(t, "call_b", got.Contents[1].Parts[1].FunctionCall.ID)

	results := got.Contents[2]
	assert.Equal(t, "user", results.Role)
	require.Len(t, results.Parts, 2)
	for index, want := range []struct{ id, name string }{
		{"call_a", "lookup_a"},
		{"call_b", "lookup_b"},
	} {
		require.NotNil(t, results.Parts[index].FunctionResponse)
		assert.Equal(t, want.name, results.Parts[index].FunctionResponse.Name)
		assert.JSONEq(t, `"`+want.id+`"`, string(results.Parts[index].FunctionResponse.ID))
	}
}

// A tool result without a preceding model turn still opens its own user entry,
// and every result after it joins that entry rather than starting a new turn.
func TestOpenAIChatToGeminiGroupsToolResultsWithoutAModelTurn(t *testing.T) {
	request := dto.GeneralOpenAIRequest{
		Model: "gemini-test",
		Messages: []dto.Message{
			{Role: "tool", ToolCallId: "call_a", Content: "a"},
			{Role: "tool", ToolCallId: "call_b", Content: "b"},
		},
	}

	got, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), request, &convmeta.Values{})
	require.NoError(t, err)

	require.Len(t, got.Contents, 1)
	assert.Equal(t, "user", got.Contents[0].Role)
	require.Len(t, got.Contents[0].Parts, 2)
}

// The gateway has no signature from the original turn, so a replayed assistant
// entry never gains one on the thought part, even when the bypass option is on;
// the visible text part keeps the bypass signature as before.
func TestOpenAIChatToGeminiDoesNotFabricateThoughtSignatureForHistory(t *testing.T) {
	reasoning := "consider it"
	request := dto.GeneralOpenAIRequest{
		Model: "gemini-test",
		Messages: []dto.Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi", ReasoningContent: &reasoning},
		},
	}
	info := &convmeta.Values{Options: &convmeta.Options{Gemini: convmeta.GeminiOptions{
		FunctionCallThoughtSignatureEnabled: true,
		ReplayReasoningAsThought:            true,
	}}}

	got, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), request, info)
	require.NoError(t, err)

	require.Len(t, got.Contents, 2)
	parts := got.Contents[1].Parts
	require.Len(t, parts, 2)
	assert.True(t, parts[0].Thought)
	assert.Empty(t, parts[0].ThoughtSignature, "the replayed thought part never carries a signature")
	assert.Equal(t, "hi", parts[1].Text)
	assert.NotEmpty(t, parts[1].ThoughtSignature, "the visible text part keeps the bypass signature")
}

// Public Gemini and Vertex do not set ReplayReasoningAsThought, because they
// bill a thought part as input tokens without using it, so replayed reasoning
// stays out of their request.
func TestOpenAIChatToGeminiDropsReplayedReasoningByDefault(t *testing.T) {
	reasoning := "consider it"
	request := dto.GeneralOpenAIRequest{
		Model: "gemini-test",
		Messages: []dto.Message{
			{Role: "user", Content: "hello"},
			{Role: "assistant", Content: "hi", ReasoningContent: &reasoning},
		},
	}

	got, err := OpenAIChatRequestToGeminiGenerateContent(context.Background(), request, &convmeta.Values{})
	require.NoError(t, err)

	require.Len(t, got.Contents, 2)
	require.Len(t, got.Contents[1].Parts, 1)
	assert.Equal(t, "hi", got.Contents[1].Parts[0].Text)
	assert.False(t, got.Contents[1].Parts[0].Thought)
}
