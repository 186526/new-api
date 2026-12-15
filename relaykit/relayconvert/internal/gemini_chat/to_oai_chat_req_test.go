package geminichat_test

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// convertForChat drives the production Gemini-to-Chat request route, including
// the tool extraction and the converter dispatch that the relay uses.
func convertForChat(t *testing.T, request *dto.GeminiChatRequest) *dto.GeneralOpenAIRequest {
	t.Helper()
	result, err := relayconvert.ConvertRequest(nil, nil, types.RelayFormatOpenAI, request)
	require.NoError(t, err)
	converted, ok := result.Value.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	return converted
}

// TestGeminiSchemaLessJSONTellsTheModelToAnswerInJSON pins the instruction that
// makes an application/json answer carry the answer. Chat's json_object only
// constrains the document, so without instruction the upstream answers with the
// echoed conversation, a {"text": ...} envelope, or {} — none of which is what
// Gemini's responseMimeType asks for.
func TestGeminiSchemaLessJSONTellsTheModelToAnswerInJSON(t *testing.T) {
	request := convertForChat(t, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "只回复两个字：可用"}}}},
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "application/json",
		},
	})

	require.NotNil(t, request.ResponseFormat)
	assert.Equal(t, "json_object", request.ResponseFormat.Type)

	require.NotEmpty(t, request.Messages)
	system := request.Messages[0]
	require.Equal(t, "system", system.Role)
	systemText := system.StringContent()
	assert.True(t, strings.HasPrefix(systemText, "Answer the user's latest message with a single valid JSON document."), "the instruction leads the system message: %q", systemText)
	assert.Contains(t, systemText, "holds your answer to that message")
	assert.Contains(t, systemText, "never restate the conversation")

	require.Len(t, request.Messages, 2)
	assert.Equal(t, "user", request.Messages[1].Role)
	assert.Equal(t, "只回复两个字：可用", request.Messages[1].StringContent(), "the client's own text must reach the upstream unchanged")
}

// TestGeminiSchemaLessJSONKeepsTheClientSystemInstruction pins that the
// instruction is added to the existing system turn rather than replacing it or
// opening a second one, which would be a second system message Chat accepts
// only some of.
func TestGeminiSchemaLessJSONKeepsTheClientSystemInstruction(t *testing.T) {
	request := convertForChat(t, &dto.GeminiChatRequest{
		SystemInstructions: &dto.GeminiChatContent{Parts: []dto.GeminiPart{{Text: "Answer in Chinese."}}},
		Contents:           []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}},
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "APPLICATION/JSON",
		},
	})

	require.Len(t, request.Messages, 2)
	systemText := request.Messages[0].StringContent()
	assert.Equal(t, "system", request.Messages[0].Role)
	assert.True(t, strings.HasPrefix(systemText, "Answer the user's latest message with a single valid JSON document."), "the instruction leads the system message: %q", systemText)
	assert.True(t, strings.HasSuffix(systemText, "\nAnswer in Chinese."), "the client's instruction stays whole, on its own line: %q", systemText)
}

// TestGeminiStructuredOutputKeepsTheSchemaWithoutInstruction pins the other
// half: a schema already names the document, so json_schema goes out and no
// instruction is added.
func TestGeminiStructuredOutputKeepsTheSchemaWithoutInstruction(t *testing.T) {
	schema := map[string]any{"type": "object", "properties": map[string]any{"answer": map[string]any{"type": "string"}}}
	request := convertForChat(t, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}},
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "application/json",
			ResponseSchema:   schema,
		},
	})

	require.NotNil(t, request.ResponseFormat)
	assert.Equal(t, "json_schema", request.ResponseFormat.Type)
	var wrapped struct {
		Name   string         `json:"name"`
		Schema map[string]any `json:"schema"`
	}
	require.NoError(t, kitutil.Unmarshal(request.ResponseFormat.JsonSchema, &wrapped))
	assert.Equal(t, schema, wrapped.Schema)

	require.Len(t, request.Messages, 1)
	assert.Equal(t, "user", request.Messages[0].Role, "a schema names the document, so no instruction is added")
}

// TestGeminiWithoutMimeTypeSendsTheSameRequestAsBefore pins byte-level
// compatibility for a request that does not ask for JSON: the Chat body is
// exactly what the converter wrote before the instruction existed.
func TestGeminiWithoutMimeTypeSendsTheSameRequestAsBefore(t *testing.T) {
	request := convertForChat(t, &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "hi"}}}},
		GenerationConfig: dto.GeminiChatGenerationConfig{
			ResponseMimeType: "text/plain",
			Temperature:      kitutil.GetPointer(0.2),
		},
	})

	encoded, err := kitutil.Marshal(request)
	require.NoError(t, err)
	assert.JSONEq(t, `{
		"stream": false,
		"messages": [{"role": "user", "content": "hi"}],
		"temperature": 0.2
	}`, string(encoded))
	assert.NotContains(t, string(encoded), "JSON document")
}

// TestGeminiSchemaLessJSONConvertsTheSameRequestIdentically pins that the
// outbound body depends only on the request: a client that repeats one call
// sends the upstream the same bytes every time, so any difference in the answer
// comes from the model and not from the conversion.
func TestGeminiSchemaLessJSONConvertsTheSameRequestIdentically(t *testing.T) {
	build := func() *dto.GeminiChatRequest {
		return &dto.GeminiChatRequest{
			Contents:         []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "只回复两个字：可用"}}}},
			GenerationConfig: dto.GeminiChatGenerationConfig{ResponseMimeType: "application/json"},
		}
	}

	first, err := kitutil.Marshal(convertForChat(t, build()))
	require.NoError(t, err)
	second, err := kitutil.Marshal(convertForChat(t, build()))
	require.NoError(t, err)
	assert.Equal(t, string(first), string(second))
	assert.NotContains(t, string(first), `"messages":[]`)
}

// TestGeminiStreamCarriesTheJSONAnswerFragmentsVerbatim drives the streaming
// route the relay registers for an OpenAI-backed Gemini client: one stateful
// chunk converter for the whole answer. Gemini concatenates a candidate's part
// texts, so each fragment has to arrive unchanged for the client to parse one
// document; a wrapper or an echoed turn would leave it with unparseable text.
func TestGeminiStreamCarriesTheJSONAnswerFragmentsVerbatim(t *testing.T) {
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAI, types.RelayFormatGemini, relayconvert.ResponseStreamOptions{ID: "chatcmpl-m115", Model: "upstream-model"})
	require.NoError(t, err)

	chunk := func(text string, finishReason *string) *dto.ChatCompletionsStreamResponse {
		content := text
		return &dto.ChatCompletionsStreamResponse{Choices: []dto.ChatCompletionsStreamResponseChoice{{
			Delta:        dto.ChatCompletionsStreamResponseChoiceDelta{Content: &content},
			FinishReason: finishReason,
		}}}
	}
	stop := "stop"

	combined := ""
	finishReasons := 0
	for _, fragment := range []*dto.ChatCompletionsStreamResponse{chunk(`{"result":`, nil), chunk(`"可用"`, nil), chunk(`}`, &stop)} {
		results, err := relayconvert.ConvertStreamResponseChunk(nil, nil, state, fragment)
		require.NoError(t, err)
		for _, result := range results {
			response, ok := result.Value.(*dto.GeminiChatResponse)
			require.True(t, ok)
			for _, candidate := range response.Candidates {
				for _, part := range candidate.Content.Parts {
					combined += part.Text
				}
				if candidate.FinishReason != nil {
					finishReasons++
				}
			}
		}
	}
	assert.Equal(t, `{"result":"可用"}`, combined)
	assert.Equal(t, 1, finishReasons, "the terminal frame keeps its finish reason")
}
