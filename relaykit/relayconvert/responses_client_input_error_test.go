package relayconvert

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The registry decodes a Responses request's tools, tool_choice and input
// before it hands the request to a format converter, and it returns that error
// ahead of the converter. A body it cannot decode is the client's own, so the
// error carries the client marker on every target: without it the host answers
// 500 for a request that no channel could have served.
func TestConvertRequestMarksUndecodableResponsesMembersAsClientErrors(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request *dto.OpenAIResponsesRequest
		want    string
	}{
		{
			name:    "tools of the wrong JSON type",
			request: &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: []byte(`"hi"`), Tools: []byte(`{"a":1}`)},
			want:    "invalid Responses tools",
		},
		{
			name:    "tool entry of the wrong JSON type",
			request: &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: []byte(`"hi"`), Tools: []byte(`[123]`)},
			want:    "tools[0]",
		},
		{
			name:    "tool_choice of the wrong JSON type",
			request: &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: []byte(`"hi"`), ToolChoice: []byte(`123`)},
			want:    "invalid Responses tool_choice",
		},
		{
			name:    "input entry of the wrong JSON type",
			request: &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: []byte(`[1]`)},
			want:    "input[0]",
		},
	} {
		for _, target := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatGemini, types.RelayFormatOpenAI} {
			t.Run(tc.name+"/"+string(target), func(t *testing.T) {
				info := &convmeta.Values{UpstreamModelName: "gpt-test", ChannelMetaAttached: true}
				_, err := ConvertRequest(context.Background(), info, target, tc.request)

				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
				assert.True(t, reasoning.IsClientError(err),
					"the registry rejected the client's own bytes, so every target answers 400")
			})
		}
	}
}

// A body every target can read must not carry the marker: the classification
// above would otherwise be true of any conversion failure at all.
func TestConvertRequestLeavesReadableResponsesBodyUnmarked(t *testing.T) {
	for _, target := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatGemini, types.RelayFormatOpenAI} {
		t.Run(string(target), func(t *testing.T) {
			info := &convmeta.Values{
				UpstreamModelName:   "gpt-test",
				ChannelMetaAttached: true,
				Options: &convmeta.Options{
					Claude: convmeta.ClaudeOptions{DefaultMaxTokens: func(string) int { return 1024 }},
				},
			}
			_, err := ConvertRequest(context.Background(), info, target, &dto.OpenAIResponsesRequest{
				Model: "gpt-test",
				Input: []byte(`"hi"`),
				Tools: []byte(`[{"type":"function","name":"lookup","parameters":{"type":"object"}}]`),
			})
			require.NoError(t, err)
		})
	}
}

// ExtractRequest strips tools out of the request before any format converter
// runs and AttachRequest writes them back afterwards, so every tool check that
// is neither a decision about the target nor a loss to report lives behind that
// second funnel. The bodies below are the client's own, and the target that
// rejects each one is a target a client reaches by choosing a channel, not by
// sending anything unusual.
func TestConvertRequestMarksAttachRequestRejectionAsClientError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request any
		target  types.RelayFormat
		want    string
	}{
		{
			// Claude needs a base object schema; a Response or Chat client may send
			// any JSON value as a function's parameters.
			name: "function parameters that are not a JSON object",
			request: &dto.OpenAIResponsesRequest{
				Model: "gpt-test",
				Input: []byte(`"hi"`),
				Tools: []byte(`[{"type":"function","name":"lookup","parameters":123}]`),
			},
			target: types.RelayFormatClaude,
			want:   "tools[0].input_schema",
		},
		{
			// Both cases below are rejected by decodeClaudeDefinition, not by
			// AttachRequest: that decoder refuses these conditions before any
			// definition reaches an encoder, so the encoder's mirror of both is
			// defensive. They stay because they cover the inbound half on a lane
			// other than Claude.
			name: "Claude web search with both domain filters",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				Tools:     json.RawMessage(`[{"type":"web_search_20250305","name":"web_search","allowed_domains":["a.example"],"blocked_domains":["b.example"]}]`),
			},
			target: types.RelayFormatGemini,
			want:   "allowed_domains and blocked_domains are mutually exclusive",
		},
		{
			name: "Claude web search asking for response inclusion on a version without it",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				Tools:     json.RawMessage(`[{"type":"web_search_20250305","name":"web_search","response_inclusion":"full"}]`),
			},
			target: types.RelayFormatGemini,
			want:   "response_inclusion requires Claude web_search_20260318",
		},
		{
			name: "Claude tool_choice that is not an object",
			request: &dto.ClaudeRequest{
				Model:      "claude-test",
				MaxTokens:  uintPointer(16),
				ToolChoice: json.RawMessage(`123`),
			},
			target: types.RelayFormatOpenAI,
			want:   "invalid Claude tool_choice",
		},
		{
			// extractClaudeRequest reads the tools member itself, so this is the
			// inbound half of the same blind spot: a Claude client's malformed
			// tools member answered 500 on every non-Claude lane before it was
			// marked.
			name: "Claude tools that are not an array",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				Tools:     json.RawMessage(`{"type":"web_search_20250305"}`),
			},
			target: types.RelayFormatOpenAI,
			want:   "invalid Claude tools",
		},
		{
			name: "Claude tool entry that is not an object",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				Tools:     json.RawMessage(`[123]`),
			},
			target: types.RelayFormatOpenAI,
			want:   "tools[0]",
		},
		{
			name: "Claude web search tool named something else",
			request: &dto.ClaudeRequest{
				Model:     "claude-test",
				MaxTokens: uintPointer(16),
				Tools:     json.RawMessage(`[{"type":"web_search_20250305","name":"search"}]`),
			},
			target: types.RelayFormatOpenAI,
			want:   `Claude web-search tool name must be "web_search"`,
		},
	} {
		t.Run(tc.name+"/"+string(tc.target), func(t *testing.T) {
			_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), tc.target, tc.request)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.True(t, reasoning.IsClientError(err),
				"the client's own tool declaration was rejected, so the host answers 400 instead of blaming the channel")
		})
	}
}

// A hosted-tool continuation item is the client's own text: each entry of the
// history is built from the request body, never from an upstream answer, so a
// member the encoder cannot read is a client error on the lane that reads it.
// Here a Claude server_tool_use carries a web-search action with an unknown
// type, and the Responses target is the lane that decodes it.
func TestConvertRequestMarksHostedHistoryRejectionAsClientError(t *testing.T) {
	for _, tc := range []struct {
		name    string
		request any
		target  types.RelayFormat
		want    string
	}{
		{
			name: "Claude web-search action type the Responses target cannot represent",
			request: func() any {
				request := &dto.ClaudeRequest{Model: "claude-test", MaxTokens: uintPointer(16)}
				require.NoError(t, json.Unmarshal([]byte(`[{"role":"assistant","content":[{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"type":"bogus"}}]}]`), &request.Messages))
				return request
			}(),
			target: types.RelayFormatOpenAIResponses,
			want:   `unsupported Responses web-search action type "bogus"`,
		},
	} {
		t.Run(tc.name+"/"+string(tc.target), func(t *testing.T) {
			_, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), tc.target, tc.request)

			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.True(t, reasoning.IsClientError(err),
				"the client's own hosted-tool history was rejected, so the host answers 400 instead of blaming the channel")
		})
	}
}

// The Gemini target passes a non-object parameters value through unchanged.
// That is the current behaviour, fixed here so a later decision to validate it
// starts from a recorded baseline instead of an assumption.
func TestConvertRequestForwardsNonObjectParametersToGemini(t *testing.T) {
	for _, shape := range []string{`123`, `"abc"`, `[1,2]`, `true`} {
		t.Run(shape, func(t *testing.T) {
			result, err := ConvertRequest(context.Background(), conversionTestInfo("gpt-test"), types.RelayFormatGemini,
				&dto.OpenAIResponsesRequest{
					Model: "gpt-test",
					Input: []byte(`"hi"`),
					Tools: []byte(`[{"type":"function","name":"lookup","parameters":` + shape + `}]`),
				})

			require.NoError(t, err)
			request, ok := result.Value.(*dto.GeminiChatRequest)
			require.True(t, ok)
			assert.Contains(t, string(request.Tools), `"parameters":`+shape,
				"the client's schema reaches the upstream as written, so Gemini decides whether it is acceptable")
		})
	}
}

// conversionTestInfo is the channel metadata every converter in these tests
// reads: a model name for capability checks, and a Claude default max_tokens so
// a Claude target has the one generation limit it requires.
func conversionTestInfo(model string) *convmeta.Values {
	return &convmeta.Values{
		UpstreamModelName:   model,
		ChannelMetaAttached: true,
		Options: &convmeta.Options{
			Claude: convmeta.ClaudeOptions{DefaultMaxTokens: func(string) int { return 1024 }},
		},
	}
}

func uintPointer(value uint) *uint {
	return &value
}
