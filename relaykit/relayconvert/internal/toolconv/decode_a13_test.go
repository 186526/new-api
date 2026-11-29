package toolconv

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func geminiToolRequest(t *testing.T, tools any) *dto.GeminiChatRequest {
	t.Helper()
	rawTools, err := kitutil.Marshal(tools)
	require.NoError(t, err)
	return &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "weather?"}}}},
		Tools:    rawTools,
	}
}

func weatherDeclaration() []any {
	return []any{map[string]any{
		"name":        "get_weather",
		"description": "Get weather by city",
		"parameters": map[string]any{
			"type":       "object",
			"properties": map[string]any{"city": map[string]any{"type": "string"}},
			"required":   []string{"city"},
		},
	}}
}

// TestGeminiBareObjectToolsDecodeLikeSingleElementList pins that a Gemini
// request writing tools as one object decodes the same way as the equivalent
// one-element list. The direct Gemini path reads that shape through
// dto.GeminiChatRequest.GetTools, so the converter used to reject a request the
// channel accepts.
func TestGeminiBareObjectToolsDecodeLikeSingleElementList(t *testing.T) {
	for name, tools := range map[string]any{
		"bare object": map[string]any{"functionDeclarations": weatherDeclaration()},
		"list":        []any{map[string]any{"functionDeclarations": weatherDeclaration()}},
	} {
		t.Run(name, func(t *testing.T) {
			_, set, err := ExtractRequest(types.RelayFormatGemini, geminiToolRequest(t, tools))
			require.NoError(t, err)
			require.Len(t, set.Definitions, 1)
			assert.Equal(t, KindFunction, set.Definitions[0].Kind)
			assert.Equal(t, "get_weather", set.Definitions[0].Name)
			assert.Equal(t, 0, set.Definitions[0].Group)
		})
	}
}

// TestGeminiBareObjectToolsReachTheOpenAITarget drives the same shape through
// a full attach, where the old error surfaced.
func TestGeminiBareObjectToolsReachTheOpenAITarget(t *testing.T) {
	tools := map[string]any{"functionDeclarations": weatherDeclaration()}
	_, set, err := ExtractRequest(types.RelayFormatGemini, geminiToolRequest(t, tools))
	require.NoError(t, err)

	target := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "weather?"}}}
	out, diagnostics, err := AttachRequest(types.RelayFormatOpenAI, target, set, &convmeta.Options{})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
	attached, ok := out.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Len(t, attached.Tools, 1)
	assert.Equal(t, "get_weather", attached.Tools[0].Function.Name)
}

// TestGeminiToolListRejectsOtherJsonTypes keeps the error for a tools member
// that is neither an object nor an array.
func TestGeminiToolListRejectsOtherJsonTypes(t *testing.T) {
	_, _, err := ExtractRequest(types.RelayFormatGemini, geminiToolRequest(t, "not tools"))
	require.ErrorContains(t, err, "invalid Gemini tools")
}

// TestGeminiNullToolsConvertWithNoTools pins that a request writing
// "tools": null converts instead of failing. Marshalling a nil tools member
// writes null, and unmarshalling null into a slice yields an empty one, so the
// member means no tools rather than a malformed request.
func TestGeminiNullToolsConvertWithNoTools(t *testing.T) {
	request := &dto.GeminiChatRequest{
		Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "weather?"}}}},
		Tools:    json.RawMessage("null"),
	}
	_, set, err := ExtractRequest(types.RelayFormatGemini, request)
	require.NoError(t, err)
	assert.Empty(t, set.Definitions)

	target := &dto.GeneralOpenAIRequest{Messages: []dto.Message{{Role: "user", Content: "weather?"}}}
	out, diagnostics, err := AttachRequest(types.RelayFormatOpenAI, target, set, &convmeta.Options{})
	require.NoError(t, err)
	assert.Empty(t, diagnostics)
	attached, ok := out.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	assert.Empty(t, attached.Tools)
}
