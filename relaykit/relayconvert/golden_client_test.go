package relayconvert

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// Origin describes only the two sanitized client request bodies. Replies
// come from the synthetic upstream fixtures below, never from a live provider.
type goldenClient struct {
	Client    string            `json:"client"`
	Format    types.RelayFormat `json:"format"`
	Origin    string            `json:"origin"`
	Version   string            `json:"version"`
	Source    string            `json:"source"`
	Notes     string            `json:"notes"`
	Plain     json.RawMessage   `json:"plain"`
	MultiTurn json.RawMessage   `json:"multi_turn"`
	Tool      string            `json:"tool"`
	CallID    string            `json:"call_id"`
}

func readGoldenClient(t *testing.T, filename string) goldenClient {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "clients", filename+".json"))
	require.NoError(t, err)
	var client goldenClient
	require.NoError(t, json.Unmarshal(data, &client))
	require.NotEmpty(t, client.Client)
	require.NotEmpty(t, client.Notes)
	require.Contains(t, []string{"captured", "synthetic"}, client.Origin)
	if client.Origin == "captured" {
		require.NotEmpty(t, client.Version)
		require.NotEmpty(t, client.Source)
	}
	return client
}

func (client goldenClient) request(t *testing.T, body json.RawMessage) any {
	t.Helper()
	var request any
	switch client.Format {
	case types.RelayFormatOpenAI:
		request = &dto.GeneralOpenAIRequest{}
	case types.RelayFormatOpenAIResponses:
		request = &dto.OpenAIResponsesRequest{}
	case types.RelayFormatClaude:
		request = &dto.ClaudeRequest{}
	case types.RelayFormatGemini:
		request = &dto.GeminiChatRequest{}
	default:
		t.Fatalf("unknown request format %q", client.Format)
	}
	require.NoError(t, json.Unmarshal(body, request))
	return request
}

func TestGoldenClientReplay(t *testing.T) {
	clients := map[types.RelayFormat]string{
		types.RelayFormatClaude:          "claude-code",
		types.RelayFormatOpenAIResponses: "codex",
		types.RelayFormatOpenAI:          "opencode",
		types.RelayFormatGemini:          "gemini-cli",
	}
	for _, format := range allFormats() {
		client := readGoldenClient(t, clients[format])
		require.Equal(t, format, client.Format)
		for _, target := range allFormats() {
			if target == format {
				continue
			}
			t.Run(fmt.Sprintf("%s/%s", clients[format], target), func(t *testing.T) {
				t.Run("plain", func(t *testing.T) {
					request := client.convert(t, target, client.Plain)
					require.Contains(t, request.Raw, "What is two plus two?")
					checkClientReply(t, target, format, "Four.")
				})
				t.Run("multi_turn", func(t *testing.T) {
					request := client.convert(t, target, client.MultiTurn)
					require.Contains(t, request.Raw, "Read palette.txt and report its color.")
					client.checkToolPair(t, target, request)
					checkClientReply(t, target, format, "Blue.")
				})
			})
		}
	}
}

func TestGoldenGeminiExplicitCache(t *testing.T) {
	client := readGoldenClient(t, filepath.Join("synthetic", "gemini-cli"))
	require.Equal(t, "synthetic", client.Origin)
	require.Equal(t, "cachedContents/palette", gjson.GetBytes(client.Plain, "cachedContent").String())
	for _, target := range allFormats() {
		if target != types.RelayFormatGemini {
			request := client.convert(t, target, client.Plain)
			require.NotContains(t, request.Raw, "cachedContents/palette")
		}
	}
}

func (client goldenClient) convert(t *testing.T, target types.RelayFormat, body json.RawMessage) gjson.Result {
	t.Helper()
	info := goldenInfo()
	// Codex omits max_output_tokens. The host supplies the mandatory
	// Claude limit through this hook without rewriting the captured body.
	info.Options.Claude.DefaultMaxTokens = func(string) int { return 8192 }
	result, err := ConvertRequest(t.Context(), info, target, client.request(t, body))
	require.NoError(t, err)
	require.Equal(t, client.Format, result.From)
	require.Equal(t, target, result.To)
	require.False(t, hasConversionDiagnosticCode(result.Diagnostics, "function_response_without_call"))
	encoded, err := json.Marshal(result.Value)
	require.NoError(t, err)
	request := gjson.ParseBytes(encoded)
	if target == types.RelayFormatOpenAI {
		switch client.Format {
		case types.RelayFormatOpenAIResponses:
			require.Equal(t, "palette-fixture", request.Get("prompt_cache_key").String())
			require.Equal(t, "high", request.Get("reasoning_effort").String())
		case types.RelayFormatGemini:
			require.Equal(t, "medium", request.Get("reasoning_effort").String())
			require.NotContains(t, request.Raw, "cachedContents/palette")
		case types.RelayFormatClaude:
			require.NotContains(t, request.Raw, "cache_control")
		}
	}
	return request
}

func (client goldenClient) checkToolPair(t *testing.T, target types.RelayFormat, request gjson.Result) {
	t.Helper()
	var call, output gjson.Result
	var callID, outputID, name, args, content string
	switch target {
	case types.RelayFormatOpenAI:
		call = request.Get(`messages.#(role=="assistant").tool_calls.0`)
		output = request.Get(`messages.#(role=="tool")`)
		callID, outputID, name, args, content = "id", "tool_call_id", "function.name", "function.arguments", "content"
	case types.RelayFormatOpenAIResponses:
		call = request.Get(`input.#(type=="function_call")`)
		output = request.Get(`input.#(type=="function_call_output")`)
		callID, outputID, name, args, content = "call_id", "call_id", "name", "arguments", "output"
	case types.RelayFormatClaude:
		blocks := request.Get("messages.#.content|@flatten")
		call = blocks.Get(`#(type=="tool_use")`)
		output = blocks.Get(`#(type=="tool_result")`)
		callID, outputID, name, args, content = "id", "tool_use_id", "name", "input", "content"
	case types.RelayFormatGemini:
		parts := request.Get("contents.#.parts|@flatten")
		call = parts.Get("#(functionCall).functionCall")
		output = parts.Get("#(functionResponse).functionResponse")
		callID, outputID, name, args, content = "id", "id", "name", "args", "response"
	}
	require.Equal(t, client.CallID, call.Get(callID).String())
	require.Equal(t, client.CallID, output.Get(outputID).String())
	require.Equal(t, client.Tool, call.Get(name).String())
	require.Contains(t, call.Get(args).String(), "palette.txt")
	require.Contains(t, output.Get(content).String(), "Blue.")
}

func TestGoldenClaudeCodeCacheControl(t *testing.T) {
	client := readGoldenClient(t, "claude-code")
	info := &convmeta.Values{
		ChannelMetaAttached: true,
		UpstreamModelName:   "anthropic/claude-sonnet-4-6",
		Options:             &convmeta.Options{OpenRouterDialect: true},
	}
	result, err := ConvertRequest(t.Context(), info, types.RelayFormatOpenAI, client.request(t, client.Plain))
	require.NoError(t, err)
	encoded, err := json.Marshal(result.Value)
	require.NoError(t, err)
	marker := gjson.GetBytes(encoded, `messages.#(role=="user").content.0.cache_control.type`)
	require.Equal(t, "ephemeral", marker.String())
}

func checkClientReply(t *testing.T, upstream, client types.RelayFormat, text string) {
	t.Helper()
	result, err := ConvertResponse(t.Context(), goldenInfo(), client, syntheticClientReply(upstream, text))
	require.NoError(t, err)
	require.Equal(t, upstream, result.From)
	require.Equal(t, client, result.To)
	checkGoldenUsage(t, upstream, result.Usage)
	wire, err := json.Marshal(result.Value)
	require.NoError(t, err)
	paths := map[types.RelayFormat]string{
		types.RelayFormatOpenAI:          "choices.0.message.content",
		types.RelayFormatOpenAIResponses: `output.#(type=="message").content.0.text`,
		types.RelayFormatClaude:          `content.#(type=="text").text`,
		types.RelayFormatGemini:          "candidates.0.content.parts.0.text",
	}
	require.Equal(t, text, gjson.GetBytes(wire, paths[client]).String())
}

func checkGoldenUsage(t *testing.T, upstream types.RelayFormat, usage *dto.Usage) {
	t.Helper()
	require.NotNil(t, usage)
	require.Equal(t, 12, usage.PromptTokens)
	require.Equal(t, 5, usage.CompletionTokens)
	require.Equal(t, 17, usage.TotalTokens)
	require.Equal(t, 2, usage.CompletionTokenDetails.ReasoningTokens)
	raw := usage.BillingUsage
	require.NotNil(t, raw)
	canonical, ok := raw.CanonicalUsage()
	require.True(t, ok)
	require.Equal(t, 3, canonical.PromptTokensDetails.CachedTokens)
	switch upstream {
	case types.RelayFormatOpenAI:
		require.Equal(t, dto.BillingUsageSourceOAIChat, raw.Source)
		require.Equal(t, 2, raw.OpenAIUsage.CompletionTokenDetails.ReasoningTokens)
	case types.RelayFormatOpenAIResponses:
		require.Equal(t, dto.BillingUsageSourceOAIResponses, raw.Source)
		require.NotNil(t, raw.OpenAIUsage.OutputTokensDetails)
		require.Equal(t, 2, raw.OpenAIUsage.OutputTokensDetails.ReasoningTokens)
	case types.RelayFormatClaude:
		require.Equal(t, dto.BillingUsageSourceClaudeMessages, raw.Source)
		require.Equal(t, 2, raw.ClaudeUsage.GetThinkingTokens())
	case types.RelayFormatGemini:
		require.Equal(t, dto.BillingUsageSourceGeminiChat, raw.Source)
		require.Equal(t, 2, raw.GeminiUsageMetadata.ThoughtsTokenCount)
	}
}

// Claude counts cache reads outside input_tokens. Gemini counts thoughts
// outside candidatesTokenCount. Each fixture represents 12 input and 5 output.
func syntheticClientReply(format types.RelayFormat, text string) any {
	switch format {
	case types.RelayFormatOpenAI:
		reply := &dto.OpenAITextResponse{}
		mustUnmarshalFixture(fmt.Sprintf(`{
            "id":"chatcmpl_qa","model":"gpt-test",
            "choices":[{"index":0,"message":{"role":"assistant","content":%q},"finish_reason":"stop"}],
            "usage":{"prompt_tokens":12,"completion_tokens":5,"total_tokens":17,"prompt_tokens_details":{"cached_tokens":3},"completion_tokens_details":{"reasoning_tokens":2}}
        }`, text), reply)
		return reply
	case types.RelayFormatOpenAIResponses:
		reply := &dto.OpenAIResponsesResponse{}
		mustUnmarshalFixture(fmt.Sprintf(`{
            "id":"resp_qa","model":"gpt-test","object":"response","status":"completed",
            "output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q}]}],
            "usage":{"input_tokens":12,"output_tokens":5,"total_tokens":17,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}
        }`, text), reply)
		return reply
	case types.RelayFormatClaude:
		return claudeStreamChunk(fmt.Sprintf(`{
            "id":"msg_qa","model":"claude-test","type":"message","role":"assistant","stop_reason":"end_turn",
            "content":[{"type":"text","text":%q}],
            "usage":{"input_tokens":9,"cache_read_input_tokens":3,"output_tokens":5,"output_tokens_details":{"thinking_tokens":2}}
        }`, text))
	case types.RelayFormatGemini:
		return geminiStreamChunk(fmt.Sprintf(`{
            "candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"text":%q}]}}],
            "usageMetadata":{"promptTokenCount":12,"candidatesTokenCount":3,"thoughtsTokenCount":2,"cachedContentTokenCount":3,"totalTokenCount":17}
        }`, text))
	}
	panic("unknown upstream format: " + format)
}
