package geminichat

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// convdiagCollector returns a context that gathers the diagnostics a
// conversion emits, so a test can assert what the client is told.
func convdiagCollector() (context.Context, *convdiag.Collector) {
	return convdiag.WithCollector(context.Background())
}

// TestGeminiToChatStreamKeepsThoughtAndBodyOfOneChunk pins the per-part
// dispatch: a frame that carries a thought part and a body part publishes both.
// Building them in one buffer handed the whole frame to reasoning_content and
// the body was lost.
func TestGeminiToChatStreamKeepsThoughtAndBodyOfOneChunk(t *testing.T) {
	candidate := dto.GeminiChatCandidate{
		Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{
			{Text: "让我想想", Thought: true},
			{Text: "答案是 42。"},
		}},
	}

	event, _ := StreamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{candidate}})
	require.Len(t, event.Choices, 1)
	assert.Equal(t, "答案是 42。", event.Choices[0].Delta.GetContentString())
	assert.Equal(t, "让我想想", event.Choices[0].Delta.GetReasoningContent())

	state := NewGeminiToChatStreamState("chatcmpl-test", 1)
	chunks, err := state.ConvertChunk(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{candidate}}, "gemini-test", nil)
	require.NoError(t, err)
	require.NotEmpty(t, chunks)
	assert.Equal(t, "答案是 42。", chunks[0].Choices[0].Delta.GetContentString())
	assert.Equal(t, "让我想想", chunks[0].Choices[0].Delta.GetReasoningContent())
}

// TestGeminiToChatStreamKeepsThoughtOnlyFrameAsReasoning guards the shape the
// golden gemini_to_openai snapshot pins: a frame with only a thought part is
// still reasoning_content with no content.
func TestGeminiToChatStreamKeepsThoughtOnlyFrameAsReasoning(t *testing.T) {
	candidate := dto.GeminiChatCandidate{
		Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{
			{Text: "先想", Thought: true},
			{Text: "再想", Thought: true},
		}},
	}

	event, _ := StreamResponseGeminiChat2OpenAI(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{candidate}})
	require.Len(t, event.Choices, 1)
	assert.Empty(t, event.Choices[0].Delta.GetContentString())
	assert.Equal(t, "先想再想", event.Choices[0].Delta.GetReasoningContent())
}

// TestGeminiToChatNonStreamJoinsEveryThoughtPart pins the non-stream half of
// the same rule: the parts accumulate instead of the last one overwriting the
// rest.
func TestGeminiToChatNonStreamJoinsEveryThoughtPart(t *testing.T) {
	response := ResponseGeminiChat2OpenAI("chatcmpl-test", 1, &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{{
		Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{
			{Text: "第一步", Thought: true},
			{Text: "第二步", Thought: true},
			{Text: "答案"},
		}},
		FinishReason: kitutil.GetPointer("STOP"),
	}}})

	require.Len(t, response.Choices, 1)
	assert.Equal(t, "第一步\n第二步", response.Choices[0].Message.GetReasoningContent())
	assert.Equal(t, "答案", response.Choices[0].Message.StringContent())
}

// TestGeminiChatToolCallStaysWithItsOwnCandidate pins the per-candidate
// isToolCall: a call on candidate 0 used to force every later candidate to
// finish_reason tool_calls while carrying no tool_calls of its own.
func TestGeminiChatToolCallStaysWithItsOwnCandidate(t *testing.T) {
	response := ResponseGeminiChat2OpenAI("chatcmpl-test", 1, &dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{
		{
			Index:        0,
			Content:      dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{FunctionCall: &dto.FunctionCall{ID: "call_weather", FunctionName: "get_weather", Arguments: map[string]any{"city": "Paris"}}}}},
			FinishReason: kitutil.GetPointer("STOP"),
		},
		{
			Index:        1,
			Content:      dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "plain answer"}}},
			FinishReason: kitutil.GetPointer("STOP"),
		},
	}})

	require.Len(t, response.Choices, 2)
	assert.Equal(t, types.FinishReasonToolCalls, response.Choices[0].FinishReason)
	assert.Len(t, response.Choices[0].Message.ParseToolCalls(), 1)
	assert.Equal(t, types.FinishReasonStop, response.Choices[1].FinishReason)
	assert.Empty(t, response.Choices[1].Message.ParseToolCalls())
}

// TestGeminiToChatStreamLeavesUsageOffAFrameWithoutMetadata pins the usage
// gate: the caller's prompt estimate must not enter the first frame, because
// downstream converters read the first frame's usage as the reported truth.
func TestGeminiToChatStreamLeavesUsageOffAFrameWithoutMetadata(t *testing.T) {
	state := NewGeminiToChatStreamState("chatcmpl-test", 1)
	estimated := &dto.Usage{PromptTokens: 120, TotalTokens: 120}
	chunks, err := state.ConvertChunk(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{
		{Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "hi"}}}},
	}}, "gemini-test", estimated)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	assert.Nil(t, chunks[0].Usage)

	reported := &dto.Usage{PromptTokens: 7, CompletionTokens: 2, TotalTokens: 9}
	chunks, err = state.ConvertChunk(&dto.GeminiChatResponse{
		Candidates:    []dto.GeminiChatCandidate{{Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "there"}}}}},
		UsageMetadata: dto.GeminiUsageMetadata{PromptTokenCount: 7, CandidatesTokenCount: 2, TotalTokenCount: 9},
	}, "gemini-test", reported)
	require.NoError(t, err)
	require.Len(t, chunks, 1)
	require.NotNil(t, chunks[0].Usage)
	assert.Equal(t, 7, chunks[0].Usage.PromptTokens)
}

// TestGeminiToChatStreamLeavesUsageOffAZeroCountFrame keeps the stateful lane
// in step with the stateless one. A frame that carries an explicit
// usageMetadata object with only zero counts reported no usage, so the
// caller's prompt estimate must stay out of it — and out of the terminal chunk
// the state publishes afterwards, which records its own copy for that purpose.
func TestGeminiToChatStreamLeavesUsageOffAZeroCountFrame(t *testing.T) {
	zeroCountFrame := func(finishReason *string) *dto.GeminiChatResponse {
		return &dto.GeminiChatResponse{
			Candidates: []dto.GeminiChatCandidate{{
				Content:      dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "hi"}}},
				FinishReason: finishReason,
			}},
			UsageMetadata:    dto.GeminiUsageMetadata{},
			HasUsageMetadata: true,
		}
	}

	t.Run("content frame only", func(t *testing.T) {
		state := NewGeminiToChatStreamState("chatcmpl-test", 1)
		chunks, err := state.ConvertChunk(zeroCountFrame(nil), "gemini-test", &dto.Usage{PromptTokens: 120, TotalTokens: 120})
		require.NoError(t, err)
		require.Len(t, chunks, 1)
		assert.Nil(t, chunks[0].Usage)

		// The stateless lane must agree on the same frame.
		event, _ := StreamResponseGeminiChat2OpenAI(zeroCountFrame(nil))
		assert.Nil(t, event.Usage)
	})

	t.Run("stop frame publishes a terminal chunk", func(t *testing.T) {
		state := NewGeminiToChatStreamState("chatcmpl-test", 1)
		chunks, err := state.ConvertChunk(zeroCountFrame(kitutil.GetPointer("STOP")), "gemini-test", &dto.Usage{PromptTokens: 120, TotalTokens: 120})
		require.NoError(t, err)
		require.Len(t, chunks, 2, "the content frame, then the terminal chunk")
		assert.Nil(t, chunks[0].Usage)
		assert.Nil(t, chunks[1].Usage, "the terminal chunk must not carry the caller's estimate either")
	})

	t.Run("finalize publishes the terminal chunk", func(t *testing.T) {
		state := NewGeminiToChatStreamState("chatcmpl-test", 1)
		_, err := state.ConvertChunk(zeroCountFrame(nil), "gemini-test", &dto.Usage{PromptTokens: 120, TotalTokens: 120})
		require.NoError(t, err)

		final, err := state.Finalize("gemini-test")
		require.NoError(t, err)
		require.Len(t, final, 1)
		assert.Nil(t, final[0].Usage, "the finalize path must not carry the caller's estimate either")
	})
}

// TestGeminiToChatTerminalChunkAnswersEveryCandidate pins the terminal chunk
// covering candidateCount > 1: candidate 1 used to never receive a
// finish_reason at all.
func TestGeminiToChatTerminalChunkAnswersEveryCandidate(t *testing.T) {
	state := NewGeminiToChatStreamState("chatcmpl-test", 1)
	for _, candidate := range []dto.GeminiChatCandidate{
		{Index: 0, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "first"}}}},
		{Index: 1, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "second"}}}},
	} {
		_, err := state.ConvertChunk(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{candidate}}, "gemini-test", nil)
		require.NoError(t, err)
	}

	final, err := state.Finalize("gemini-test")
	require.NoError(t, err)
	require.Len(t, final, 1)
	require.Len(t, final[0].Choices, 2)
	assert.Equal(t, 0, final[0].Choices[0].Index)
	require.NotNil(t, final[0].Choices[0].FinishReason)
	assert.Equal(t, types.FinishReasonStop, *final[0].Choices[0].FinishReason)
	assert.Equal(t, 1, final[0].Choices[1].Index)
	require.NotNil(t, final[0].Choices[1].FinishReason)
	assert.Equal(t, types.FinishReasonStop, *final[0].Choices[1].FinishReason)
}

// TestGeminiToChatTerminalChunkCoversCandidatesSeenInOneFrame keeps the
// fallback honest for a stream that reports both candidates on one frame.
func TestGeminiToChatTerminalChunkCoversCandidatesSeenInOneFrame(t *testing.T) {
	state := NewGeminiToChatStreamState("chatcmpl-test", 1)
	_, err := state.ConvertChunk(&dto.GeminiChatResponse{Candidates: []dto.GeminiChatCandidate{
		{Index: 0, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "first"}}}},
		{Index: 2, Content: dto.GeminiChatContent{Role: "model", Parts: []dto.GeminiPart{{Text: "third"}}}},
	}}, "gemini-test", nil)
	require.NoError(t, err)

	final, err := state.Finalize("gemini-test")
	require.NoError(t, err)
	require.Len(t, final, 1)
	require.Len(t, final[0].Choices, 2)
	assert.Equal(t, 0, final[0].Choices[0].Index)
	assert.Equal(t, 2, final[0].Choices[1].Index)
}

// TestGeminiChatRequestMapsStructuredOutput pins responseMimeType and
// responseSchema reaching the Chat request: the whole configuration used to be
// dropped, so the upstream answered free text a JSON client cannot parse.
func TestGeminiChatRequestMapsStructuredOutput(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}}
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}},
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "application/json",
			ResponseSchema:   schema,
		},
	}, nil)
	require.NoError(t, err)

	require.NotNil(t, request.ResponseFormat)
	assert.Equal(t, "json_schema", request.ResponseFormat.Type)
	var wrapped struct {
		Name   string         `json:"name"`
		Schema map[string]any `json:"schema"`
	}
	require.NoError(t, kitutil.Unmarshal(request.ResponseFormat.JsonSchema, &wrapped))
	assert.Equal(t, "response", wrapped.Name)
	assert.Equal(t, schema, wrapped.Schema)
}

// TestGeminiChatRequestMapsMimeWithoutSchemaToJsonObject keeps the weaker
// statement honest: a mime type with no schema becomes json_object.
func TestGeminiChatRequestMapsMimeWithoutSchemaToJsonObject(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{ResponseMimeType: "application/json"},
	}, nil)
	require.NoError(t, err)
	require.NotNil(t, request.ResponseFormat)
	assert.Equal(t, "json_object", request.ResponseFormat.Type)
	assert.Empty(t, request.ResponseFormat.JsonSchema)
}

// TestGeminiChatRequestLeavesResponseFormatUnsetForText keeps a plain request
// unchanged.
func TestGeminiChatRequestLeavesResponseFormatUnsetForText(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{ResponseMimeType: "text/plain"},
	}, nil)
	require.NoError(t, err)
	assert.Nil(t, request.ResponseFormat)
}

// TestGeminiChatRequestTruncatesStopSequencesWithDiagnostic pins that the fifth
// stop sequence is reported instead of dropping silently.
func TestGeminiChatRequestTruncatesStopSequencesWithDiagnostic(t *testing.T) {
	ctx, collector := convdiagCollector()
	request, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{StopSequences: []string{"a", "b", "c", "d", "e"}},
	}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"a", "b", "c", "d"}, request.Stop)
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "stop_sequences_truncated", collector.Diagnostics()[0].Code)
}

// TestGeminiChatRequestDegradesOrphanFunctionResponse pins the (id, matched)
// contract: a result naming a call the history never issued must not become a
// tool message whose tool_call_id points at nothing.
func TestGeminiChatRequestDegradesOrphanFunctionResponse(t *testing.T) {
	ctx, collector := convdiagCollector()
	request, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{
			Role: "user",
			Parts: []dto.GeminiPart{{
				FunctionResponse: &dto.GeminiFunctionResponse{
					Name:     "get_weather",
					Response: map[string]any{"result": "15 degrees"},
				},
			}},
		}},
	}, nil)
	require.NoError(t, err)

	require.Len(t, request.Messages, 1)
	assert.Equal(t, "user", request.Messages[0].Role)
	assert.Empty(t, request.Messages[0].ToolCallId)
	assert.Contains(t, request.Messages[0].StringContent(), "15 degrees")
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "function_response_without_call", collector.Diagnostics()[0].Code)
}

// TestGeminiChatRequestMatchesFunctionResponseByID keeps the matched path
// intact, so the degradation applies to orphans only.
func TestGeminiChatRequestMatchesFunctionResponseByID(t *testing.T) {
	ctx, collector := convdiagCollector()
	request, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{
			{
				Role: "model",
				Parts: []dto.GeminiPart{{
					FunctionCall: &dto.FunctionCall{ID: "call_weather", FunctionName: "get_weather", Arguments: map[string]any{"city": "Paris"}},
				}},
			},
			{
				Role: "user",
				Parts: []dto.GeminiPart{{
					FunctionResponse: &dto.GeminiFunctionResponse{
						Name:     "get_weather",
						Response: map[string]any{"result": "15 degrees"},
						ID:       []byte(`"call_weather"`),
					},
				}},
			},
		},
	}, nil)
	require.NoError(t, err)

	var toolMessages []dto.Message
	for _, message := range request.Messages {
		if message.Role == "tool" {
			toolMessages = append(toolMessages, message)
		}
	}
	require.Len(t, toolMessages, 1)
	assert.Equal(t, "call_weather", toolMessages[0].ToolCallId)
	assert.Empty(t, collector.Diagnostics())
}

// TestGeminiChatRequestPrefersResponseJsonSchema keeps the client's exact JSON
// Schema when the request carried one, so its property order survives.
func TestGeminiChatRequestPrefersResponseJsonSchema(t *testing.T) {
	request, err := GeminiGenerateContentRequestToOpenAIChat(nil, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType:   "application/json",
			ResponseSchema:     map[string]any{"type": "object", "properties": map[string]any{"typed": map[string]any{"type": "STRING"}}},
			ResponseJsonSchema: []byte(`{"type":"object","properties":{"raw":{"type":"string"}}}`),
		},
	}, nil)
	require.NoError(t, err)

	require.NotNil(t, request.ResponseFormat)
	assert.Equal(t, "json_schema", request.ResponseFormat.Type)
	var wrapped struct {
		Schema map[string]any `json:"schema"`
	}
	require.NoError(t, kitutil.Unmarshal(request.ResponseFormat.JsonSchema, &wrapped))
	properties, ok := wrapped.Schema["properties"].(map[string]any)
	require.True(t, ok)
	assert.Contains(t, properties, "raw", "the typed schema was encoded instead of the raw JSON Schema")
}

// TestGeminiChatRequestReportsUnrepresentableModalities pins that a non-text
// response modality is reported, not silently reduced to text.
func TestGeminiChatRequestReportsUnrepresentableModalities(t *testing.T) {
	ctx, collector := convdiagCollector()
	_, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType:   "application/json",
			ResponseModalities: []string{"TEXT", "IMAGE"},
		},
	}, nil)
	require.NoError(t, err)
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "unsupported_response_modalities", collector.Diagnostics()[0].Code)
}

// TestGeminiChatRequestReportsModalitiesWithoutMimeType pins that the
// diagnostic does not depend on a JSON mime type. responseModalities narrows
// what the model may return on its own, so a non-text request has to be
// reported even when responseMimeType is empty.
func TestGeminiChatRequestReportsModalitiesWithoutMimeType(t *testing.T) {
	for name, mimeType := range map[string]string{
		"no mime type":    "",
		"plain text mime": "text/plain",
	} {
		t.Run(name, func(t *testing.T) {
			ctx, collector := convdiagCollector()
			request, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
				GenerationConfig: dto.GeminiChatGenerationConfig{
					ResponseMimeType:   mimeType,
					ResponseModalities: []string{"TEXT", "IMAGE"},
				},
			}, nil)
			require.NoError(t, err)
			assert.Nil(t, request.ResponseFormat, "a non-JSON mime type leaves the response format unset")
			require.Len(t, collector.Diagnostics(), 1)
			assert.Equal(t, "unsupported_response_modalities", collector.Diagnostics()[0].Code)
		})
	}
}

// TestGeminiChatRequestRejectsGhostFunctionResponseID pins that an ID alone
// does not make a function response match. The history used to reserve every
// response ID, so a response naming an ID no call ever carried matched itself
// and produced a tool message whose tool_call_id pointed at nothing.
func TestGeminiChatRequestRejectsGhostFunctionResponseID(t *testing.T) {
	ctx, collector := convdiagCollector()
	request, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{
			Role: "user",
			Parts: []dto.GeminiPart{{
				FunctionResponse: &dto.GeminiFunctionResponse{
					Name:     "get_weather",
					Response: map[string]any{"result": "15 degrees"},
					ID:       []byte(`"call_ghost"`),
				},
			}},
		}},
	}, nil)
	require.NoError(t, err)

	require.Len(t, request.Messages, 1)
	assert.Equal(t, "user", request.Messages[0].Role)
	assert.Empty(t, request.Messages[0].ToolCallId)
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "function_response_without_call", collector.Diagnostics()[0].Code)
}

// TestGeminiChatRequestRejectsFunctionResponseBeforeItsCall pins that a
// response may only answer a call that has already been emitted. The history
// used to reserve IDs over the whole contents in one pass, so a response that
// named a call appearing later matched it and produced a tool message before
// the assistant message that defines it.
func TestGeminiChatRequestRejectsFunctionResponseBeforeItsCall(t *testing.T) {
	ctx, collector := convdiagCollector()
	request, err := GeminiGenerateContentRequestToOpenAIChat(ctx, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{
			{
				Role: "user",
				Parts: []dto.GeminiPart{{
					FunctionResponse: &dto.GeminiFunctionResponse{
						Name:     "get_weather",
						Response: map[string]any{"result": "15 degrees"},
						ID:       []byte(`"call_later"`),
					},
				}},
			},
			{
				Role: "model",
				Parts: []dto.GeminiPart{{
					FunctionCall: &dto.FunctionCall{ID: "call_later", FunctionName: "get_weather", Arguments: map[string]any{"city": "Paris"}},
				}},
			},
		},
	}, nil)
	require.NoError(t, err)

	// The dangling call keeps its placeholder tool message so the upstream
	// does not reject the history; the early response stays user text.
	require.Len(t, request.Messages, 3)
	assert.Equal(t, "user", request.Messages[0].Role)
	assert.Empty(t, request.Messages[0].ToolCallId)
	assert.Equal(t, "assistant", request.Messages[1].Role)
	require.NotEmpty(t, request.Messages[1].ParseToolCalls())
	assert.Equal(t, "call_later", request.Messages[1].ParseToolCalls()[0].ID)
	assert.Equal(t, "tool", request.Messages[2].Role)
	assert.Equal(t, "call_later", request.Messages[2].ToolCallId)
	require.NotEmpty(t, collector.Diagnostics())
	assert.Equal(t, "function_response_without_call", collector.Diagnostics()[0].Code)
}
