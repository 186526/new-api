package oaichat

import (
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestResponseOpenAI2GeminiMapsTextToolFinishReasonAndUsage(t *testing.T) {
	msg := dto.Message{
		Role:    "assistant",
		Content: "hello",
	}
	msg.SetToolCalls([]dto.ToolCallRequest{
		{
			ID:   "call_1",
			Type: "function",
			Function: dto.FunctionRequest{
				Name:      "lookup",
				Arguments: `{"q":"x"}`,
			},
		},
	})

	resp := ResponseOpenAI2Gemini(&dto.OpenAITextResponse{
		Model: "gpt-test",
		Choices: []dto.OpenAITextResponseChoice{
			{
				Index:        2,
				Message:      msg,
				FinishReason: "length",
			},
		},
		Usage: dto.Usage{
			PromptTokens:     11,
			CompletionTokens: 5,
			TotalTokens:      16,
		},
	}, nil)

	assert.Equal(t, 11, resp.UsageMetadata.PromptTokenCount)
	assert.Equal(t, 5, resp.UsageMetadata.CandidatesTokenCount)
	assert.Equal(t, 16, resp.UsageMetadata.TotalTokenCount)
	require.NotNil(t, resp.UsageMetadata.BillingUsage)
	require.NotNil(t, resp.UsageMetadata.BillingUsage.OpenAIUsage)
	assert.Equal(t, dto.BillingUsageSourceOAIChat, resp.UsageMetadata.BillingUsage.Source)
	assert.Equal(t, dto.BillingUsageSemanticOpenAI, resp.UsageMetadata.BillingUsage.Semantic)
	assert.Equal(t, 11, resp.UsageMetadata.BillingUsage.OpenAIUsage.PromptTokens)
	assert.Equal(t, 5, resp.UsageMetadata.BillingUsage.OpenAIUsage.CompletionTokens)
	assert.Equal(t, 16, resp.UsageMetadata.BillingUsage.OpenAIUsage.TotalTokens)
	assert.Nil(t, resp.UsageMetadata.BillingUsage.OpenAIUsage.BillingUsage)
	require.Len(t, resp.Candidates, 1)
	assert.Equal(t, int64(2), resp.Candidates[0].Index)
	require.NotNil(t, resp.Candidates[0].FinishReason)
	assert.Equal(t, "MAX_TOKENS", *resp.Candidates[0].FinishReason)
	require.Len(t, resp.Candidates[0].Content.Parts, 2)
	assert.Equal(t, "hello", resp.Candidates[0].Content.Parts[0].Text)
	require.NotNil(t, resp.Candidates[0].Content.Parts[1].FunctionCall)
	assert.Equal(t, "lookup", resp.Candidates[0].Content.Parts[1].FunctionCall.FunctionName)
	assert.Equal(t, map[string]any{"q": "x"}, resp.Candidates[0].Content.Parts[1].FunctionCall.Arguments)
}

func TestStreamResponseOpenAI2GeminiMapsToolCallFinishReasonAndUsage(t *testing.T) {
	resp := StreamResponseOpenAI2Gemini(&dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{
			{
				Index:        1,
				FinishReason: geminiRespPtr("tool_calls"),
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{
					ToolCalls: []dto.ToolCallResponse{
						{
							Type: "function",
							Function: dto.FunctionResponse{
								Name:      "lookup",
								Arguments: `{"q":"x"}`,
							},
						},
					},
				},
			},
		},
		Usage: &dto.Usage{
			PromptTokens:     13,
			CompletionTokens: 8,
			TotalTokens:      21,
		},
	}, &convmeta.Values{})

	require.NotNil(t, resp)
	assert.Equal(t, 13, resp.UsageMetadata.PromptTokenCount)
	assert.Equal(t, 8, resp.UsageMetadata.CandidatesTokenCount)
	assert.Equal(t, 21, resp.UsageMetadata.TotalTokenCount)
	require.NotNil(t, resp.UsageMetadata.BillingUsage)
	require.NotNil(t, resp.UsageMetadata.BillingUsage.OpenAIUsage)
	assert.Equal(t, 13, resp.UsageMetadata.BillingUsage.OpenAIUsage.PromptTokens)
	assert.Equal(t, 8, resp.UsageMetadata.BillingUsage.OpenAIUsage.CompletionTokens)
	require.Len(t, resp.Candidates, 1)
	assert.Equal(t, int64(1), resp.Candidates[0].Index)
	require.NotNil(t, resp.Candidates[0].FinishReason)
	assert.Equal(t, "STOP", *resp.Candidates[0].FinishReason)
	require.Len(t, resp.Candidates[0].Content.Parts, 1)
	require.NotNil(t, resp.Candidates[0].Content.Parts[0].FunctionCall)
	assert.Equal(t, "lookup", resp.Candidates[0].Content.Parts[0].FunctionCall.FunctionName)
	assert.Equal(t, map[string]any{"q": "x"}, resp.Candidates[0].Content.Parts[0].FunctionCall.Arguments)
}

func geminiRespPtr[T any](value T) *T {
	return &value
}

// TestResponseOpenAI2GeminiCarriesTheAnswerVerbatim pins that a JSON answer
// reaches the Gemini candidate exactly as the model wrote it. The candidate
// text is the model's answer document, never a re-wrapped envelope or an echo
// of the conversation, which is what an application/json client parses.
func TestResponseOpenAI2GeminiCarriesTheAnswerVerbatim(t *testing.T) {
	const answer = `{"result":"可用"}`
	resp := ResponseOpenAI2Gemini(&dto.OpenAITextResponse{
		Choices: []dto.OpenAITextResponseChoice{{
			Message:      dto.Message{Role: "assistant", Content: answer},
			FinishReason: "stop",
		}},
	}, nil)

	require.Len(t, resp.Candidates, 1)
	require.Len(t, resp.Candidates[0].Content.Parts, 1)
	assert.Equal(t, answer, resp.Candidates[0].Content.Parts[0].Text)

	encoded, err := kitutil.Marshal(resp.Candidates[0].Content.Parts[0])
	require.NoError(t, err)
	assert.JSONEq(t, `{"text":"{\"result\":\"可用\"}"}`, string(encoded), "the part holds the answer string once, not a second JSON layer")
	assert.NotContains(t, string(encoded), `\"messages\"`)
	assert.NotContains(t, string(encoded), `只回复两个字`)
}

// TestStreamResponseOpenAI2GeminiCarriesJSONFragmentsVerbatim pins the stream
// half: Gemini concatenates a candidate's part texts, so each fragment is
// forwarded unchanged and the client receives one parseable document.
func TestStreamResponseOpenAI2GeminiCarriesJSONFragmentsVerbatim(t *testing.T) {
	fragments := []string{`{"result":`, `"可用"`, `}`}
	combined := ""
	for _, fragment := range fragments {
		resp := StreamResponseOpenAI2Gemini(&dto.ChatCompletionsStreamResponse{
			Choices: []dto.ChatCompletionsStreamResponseChoice{{
				Delta: dto.ChatCompletionsStreamResponseChoiceDelta{Content: geminiRespPtr(fragment)},
			}},
		}, nil)
		require.NotNil(t, resp)
		require.Len(t, resp.Candidates, 1)
		require.Len(t, resp.Candidates[0].Content.Parts, 1)
		combined += resp.Candidates[0].Content.Parts[0].Text
	}
	assert.Equal(t, `{"result":"可用"}`, combined)
}

func geminiStreamChatChunk(content string, finishReason *string, usage *dto.Usage) *dto.ChatCompletionsStreamResponse {
	chunk := &dto.ChatCompletionsStreamResponse{Usage: usage}
	if content == "" && finishReason == nil {
		return chunk
	}
	delta := dto.ChatCompletionsStreamResponseChoiceDelta{}
	if content != "" {
		delta.SetContentString(content)
	}
	chunk.Choices = []dto.ChatCompletionsStreamResponseChoice{{
		Index:        0,
		FinishReason: finishReason,
		Delta:        delta,
	}}
	return chunk
}

// A frame that ends the choice reports the counts the stream accumulated, even
// when its own chunk carries no usage. Middle frames report no counts at all.
func TestChatToGeminiStreamStateTerminalFrameCarriesAccumulatedUsage(t *testing.T) {
	info := &convmeta.Values{EstimatePromptTokens: 42}
	state := NewChatToGeminiStreamState()

	frames, err := state.ConvertChunk(geminiStreamChatChunk("Hello", nil, nil), info)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	// The flag states that the frame carries the usageMetadata member, which is
	// non-optional in this client format, so a middle frame sets it too. What a
	// middle frame must not do is claim counts, which the assertions below and
	// the wire-shape check pin.
	assert.True(t, frames[0].HasUsageMetadata)
	assert.Zero(t, frames[0].UsageMetadata.PromptTokenCount)
	assert.Zero(t, frames[0].UsageMetadata.CandidatesTokenCount)
	assert.Zero(t, frames[0].UsageMetadata.TotalTokenCount)

	// usageMetadata is a required member of the Gemini wire shape (the field has
	// no omitempty and HasUsageMetadata is json:"-"), so a middle frame still
	// serializes the object — pinned here so a future change cannot start
	// writing counts into it unnoticed.
	middleJSON, err := kitutil.Marshal(frames[0])
	require.NoError(t, err)
	middle := gjson.ParseBytes(middleJSON)
	require.True(t, middle.Get("usageMetadata").Exists(), "the member stays on the wire:\n%s", middleJSON)
	for _, count := range []string{"promptTokenCount", "candidatesTokenCount", "totalTokenCount"} {
		assert.Zero(t, middle.Get("usageMetadata."+count).Int(), "%s of a middle frame stays zero:\n%s", count, middleJSON)
	}

	// Usage arrives before the choice ends; nothing is emitted for it yet.
	frames, err = state.ConvertChunk(geminiStreamChatChunk("", nil, &dto.Usage{
		PromptTokens:     6,
		CompletionTokens: 100,
		TotalTokens:      106,
	}), info)
	require.NoError(t, err)
	require.Empty(t, frames)

	frames, err = state.ConvertChunk(geminiStreamChatChunk(" world", geminiRespPtr("stop"), nil), info)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	require.Len(t, frames[0].Candidates, 1)
	require.NotNil(t, frames[0].Candidates[0].FinishReason)
	assert.Equal(t, "STOP", *frames[0].Candidates[0].FinishReason)
	assert.True(t, frames[0].HasUsageMetadata)
	assert.Equal(t, 6, frames[0].UsageMetadata.PromptTokenCount)
	assert.Equal(t, 100, frames[0].UsageMetadata.CandidatesTokenCount)
	assert.Equal(t, 106, frames[0].UsageMetadata.TotalTokenCount)
}

// Upstreams that follow OpenAI send usage on a final chunk with no choices, so
// that chunk becomes the last event the client sees.
func TestChatToGeminiStreamStateTrailingUsageFrameEndsTheStream(t *testing.T) {
	info := &convmeta.Values{EstimatePromptTokens: 42}
	state := NewChatToGeminiStreamState()

	_, err := state.ConvertChunk(geminiStreamChatChunk("Hello", nil, nil), info)
	require.NoError(t, err)
	_, err = state.ConvertChunk(geminiStreamChatChunk("", geminiRespPtr("stop"), nil), info)
	require.NoError(t, err)

	frames, err := state.ConvertChunk(geminiStreamChatChunk("", nil, &dto.Usage{
		PromptTokens:     6,
		CompletionTokens: 100,
		TotalTokens:      106,
	}), info)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	assert.Empty(t, frames[0].Candidates)
	assert.Equal(t, 6, frames[0].UsageMetadata.PromptTokenCount)
	assert.Equal(t, 100, frames[0].UsageMetadata.CandidatesTokenCount)
	assert.Equal(t, 106, frames[0].UsageMetadata.TotalTokenCount)

	final, err := state.Finalize(info)
	require.NoError(t, err)
	assert.Empty(t, final)
}

// A later snapshot that omits a counter must not erase an earlier report.
func TestChatToGeminiStreamStateMergesPartialUsageSnapshots(t *testing.T) {
	state := NewChatToGeminiStreamState()
	info := &convmeta.Values{}

	_, err := state.ConvertChunk(geminiStreamChatChunk("Hello", nil, &dto.Usage{
		PromptTokens: 6,
		TotalTokens:  6,
	}), info)
	require.NoError(t, err)

	frames, err := state.ConvertChunk(geminiStreamChatChunk("", geminiRespPtr("stop"), &dto.Usage{
		CompletionTokens: 100,
		TotalTokens:      106,
	}), info)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	assert.Equal(t, 6, frames[0].UsageMetadata.PromptTokenCount)
	assert.Equal(t, 100, frames[0].UsageMetadata.CandidatesTokenCount)
	assert.Equal(t, 106, frames[0].UsageMetadata.TotalTokenCount)
}

// Renamed from ...WithoutUsageReportsNoCounts, which claimed more than this test
// covers. It calls ConvertChunk directly and never goes through SetUsage, so it
// proves only the converter's own behaviour: given a nil usage it writes no
// counts and does not substitute the host's prompt estimate.
//
func TestChatToGeminiStreamStateWritesNoCountsForANilUsage(t *testing.T) {
	info := &convmeta.Values{EstimatePromptTokens: 42}
	state := NewChatToGeminiStreamState()

	frames, err := state.ConvertChunk(geminiStreamChatChunk("Hello", nil, nil), info)
	require.NoError(t, err)
	require.Len(t, frames, 1)

	frames, err = state.ConvertChunk(geminiStreamChatChunk(" world", geminiRespPtr("stop"), nil), info)
	require.NoError(t, err)
	require.Len(t, frames, 1)
	assert.Equal(t, "STOP", *frames[0].Candidates[0].FinishReason)

	emitted := 2
	final, err := state.Finalize(info)
	require.NoError(t, err)
	emitted += len(final)

	assert.Equal(t, 2, emitted)
	for _, response := range append(frames, final...) {
		// HasUsageMetadata is true even here: the flag states that the frame
		// carries the usageMetadata member, which this client format cannot
		// leave out, not that counts were reported. A frame without counts
		// reads as an empty usage object on the wire, and the counts stay zero.
		assert.True(t, response.HasUsageMetadata,
			"the member is always present, so the flag cannot report the absence of counts")
		assert.Zero(t, response.UsageMetadata.PromptTokenCount)
		assert.Zero(t, response.UsageMetadata.CandidatesTokenCount)
		assert.Zero(t, response.UsageMetadata.TotalTokenCount)
	}
}

// An upstream may correct the totals after the frame that ended the choice, in
// a chunk with no choices of its own. That chunk has to become an event: the
// frame the client already read carries the earlier numbers, and if the choice
// ended with no usage at all the client would otherwise never read any.
func TestChatToGeminiStreamStateEmitsATerminalUsageChunkThatCarriesNewerCounts(t *testing.T) {
	cases := []struct {
		name            string
		finishUsage     *dto.Usage
		finishedPrompt  int
		finishedOutput  int
		expectEventFrom string
	}{
		{
			name:            "finish frame carries an earlier total",
			finishUsage:     &dto.Usage{PromptTokens: 6, CompletionTokens: 50, TotalTokens: 56},
			finishedPrompt:  6,
			finishedOutput:  50,
			expectEventFrom: "the corrected chunk",
		},
		{
			name:            "finish frame carries zero counts",
			finishUsage:     &dto.Usage{},
			finishedPrompt:  0,
			finishedOutput:  0,
			expectEventFrom: "the chunk that first reports the totals",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			info := &convmeta.Values{EstimatePromptTokens: 42}
			state := NewChatToGeminiStreamState()

			_, err := state.ConvertChunk(geminiStreamChatChunk("Hello", nil, nil), info)
			require.NoError(t, err)

			frames, err := state.ConvertChunk(geminiStreamChatChunk("", geminiRespPtr("stop"), tc.finishUsage), info)
			require.NoError(t, err)
			require.Len(t, frames, 1, "the frame that ends the choice")
			assert.Equal(t, tc.finishedPrompt, frames[0].UsageMetadata.PromptTokenCount)
			assert.Equal(t, tc.finishedOutput, frames[0].UsageMetadata.CandidatesTokenCount)

			frames, err = state.ConvertChunk(geminiStreamChatChunk("", nil, &dto.Usage{
				PromptTokens:     6,
				CompletionTokens: 100,
				TotalTokens:      106,
			}), info)
			require.NoError(t, err)
			require.Len(t, frames, 1, "%s must reach the client", tc.expectEventFrom)
			assert.Empty(t, frames[0].Candidates)
			assert.Equal(t, 6, frames[0].UsageMetadata.PromptTokenCount)
			assert.Equal(t, 100, frames[0].UsageMetadata.CandidatesTokenCount)
			assert.Equal(t, 106, frames[0].UsageMetadata.TotalTokenCount)

			final, err := state.Finalize(info)
			require.NoError(t, err)
			assert.Empty(t, final, "nothing follows the corrected event")
		})
	}
}

// An empty chunk that carries no usage of its own adds no event, even after a
// terminal frame reported the totals. This is the shape r1 broke by counting
// trailing empty chunks as usage reports.
func TestChatToGeminiStreamStateSkipsTrailingEmptyChunksAfterTheTotals(t *testing.T) {
	info := &convmeta.Values{EstimatePromptTokens: 42}
	state := NewChatToGeminiStreamState()

	_, err := state.ConvertChunk(geminiStreamChatChunk("Hello", nil, nil), info)
	require.NoError(t, err)
	_, err = state.ConvertChunk(geminiStreamChatChunk("", geminiRespPtr("stop"), &dto.Usage{
		PromptTokens:     6,
		CompletionTokens: 100,
		TotalTokens:      106,
	}), info)
	require.NoError(t, err)

	for range 3 {
		frames, err := state.ConvertChunk(geminiStreamChatChunk("", nil, nil), info)
		require.NoError(t, err)
		assert.Empty(t, frames, "an empty chunk without usage repeats nothing")
	}
}
