package relayconvert

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Only the additional reasoning and cache members come from this fixture.
// Keep the captured tool IDs and results intact through each conversion.
func TestGoldenClientContinuation(t *testing.T) {
	data, err := os.ReadFile("testdata/clients/synthetic/continuation.json")
	require.NoError(t, err)
	examples := gjson.ParseBytes(data)
	require.Equal(t, "synthetic", examples.Get("origin").String())
	for _, name := range []string{"claude-code", "codex", "opencode", "gemini-cli"} {
		t.Run(name, func(t *testing.T) {
			client := readGoldenClient(t, name)
			require.Equal(t, "captured", client.Origin)
			example := examples.Get(name)
			input := client.request(t, client.MultiTurn)
			target := types.RelayFormat(types.RelayFormatOpenAI)
			switch request := input.(type) {
			case *dto.ClaudeRequest:
				blocks := request.Messages[1].Content.([]any)
				request.Messages[1].Content = append([]any{example.Value()}, blocks...)
			case *dto.OpenAIResponsesRequest:
				var items []json.RawMessage
				require.NoError(t, json.Unmarshal(request.Input, &items))
				items = slices.Insert(items, 1, json.RawMessage(example.Raw))
				encoded, err := json.Marshal(items)
				require.NoError(t, err)
				request.Input = encoded
				target = types.RelayFormatClaude
			case *dto.GeneralOpenAIRequest:
				request.Messages[1].ReasoningDetails = json.RawMessage(example.Get("reasoning_details").Raw)
				request.PromptCacheKey = example.Get("prompt_cache_key").String()
				converted, err := ConvertRequest(t.Context(), goldenInfo(), types.RelayFormatOpenAIResponses, request)
				require.NoError(t, err)
				require.JSONEq(t, `"palette-session"`, string(converted.Value.(*dto.OpenAIResponsesRequest).PromptCacheKey))
				target = types.RelayFormatClaude
			case *dto.GeminiChatRequest:
				addGeminiThought(t, request, example)
			}
			checkGoldenContinuation(t, client, target, input)
		})
	}
}

func addGeminiThought(t *testing.T, request *dto.GeminiChatRequest, example gjson.Result) {
	t.Helper()
	parts := request.Contents[1].Parts
	require.JSONEq(t, `"Zmlyc3Q="`, string(parts[0].ThoughtSignature))
	var thought dto.GeminiPart
	require.NoError(t, json.Unmarshal([]byte(example.Raw), &thought))
	request.Contents[1].Parts = append([]dto.GeminiPart{thought}, parts...)
}

func checkGoldenContinuation(t *testing.T, client goldenClient, target types.RelayFormat, input any) {
	t.Helper()
	info := goldenInfo()
	info.Options.Claude.DefaultMaxTokens = func(string) int { return 8192 }
	result, err := ConvertRequest(t.Context(), info, target, input)
	require.NoError(t, err)
	switch client.Format {
	case types.RelayFormatClaude:
		require.True(t, hasConversionDiagnosticCode(result.Diagnostics, "continuation_state_lost"))
	case types.RelayFormatOpenAIResponses:
		require.True(t, hasConversionDiagnosticCode(result.Diagnostics, "continuation_state_unsent"))
	case types.RelayFormatOpenAI:
		claude := result.Value.(*dto.ClaudeRequest)
		carrier, found := ClaudeCarrier(claude.Messages)
		require.True(t, found)
		require.Equal(t, "newapi:v2:opaque-palette", carrier)
		StripGatewayCarriers(claude)
	}
	wire, err := json.Marshal(result.Value)
	require.NoError(t, err)
	require.NotContains(t, string(wire), "opaque-palette")
	doc := gjson.ParseBytes(wire)
	if client.Format == types.RelayFormatGemini {
		require.Equal(t, "Check the file.", doc.Get(`messages.#(role=="assistant").reasoning_content`).String())
		require.NotContains(t, doc.Raw, "Zmlyc3Q=")
	}
	client.checkToolPair(t, target, doc)
}
