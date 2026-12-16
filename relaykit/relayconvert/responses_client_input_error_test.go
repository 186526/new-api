package relayconvert

import (
	"context"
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
