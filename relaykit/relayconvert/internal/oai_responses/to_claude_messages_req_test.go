package oairesponses

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	relaymedia "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/media"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A Responses request Claude cannot carry is the client's own invalid request:
// the marker makes the host answer 400 and keep the channel's health out of it.
func TestOpenAIResponsesRequestToClaudeMessagesMarksClientInputErrors(t *testing.T) {
	maxTokens := uint(64)
	tests := []struct {
		name string
		req  *dto.OpenAIResponsesRequest
		want string
	}{
		{
			name: "unsupported input type",
			req:  &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(`123`)},
			want: `unsupported responses input type "number"`,
		},
		{
			name: "malformed input array",
			req:  &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(`[1]`)},
			want: "invalid responses input array",
		},
		{
			name: "malformed tools",
			req:  &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(`"hi"`), Tools: json.RawMessage(`{"a":1}`)},
			want: "invalid tools",
		},
		{
			name: "malformed tool entry",
			req:  &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(`"hi"`), Tools: json.RawMessage(`[123]`)},
			want: "invalid tools",
		},
		{
			name: "truncated instructions",
			req:  &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(`"hi"`), Instructions: json.RawMessage(`"abc`)},
			want: "invalid instructions",
		},
		{
			name: "nameless custom tool call",
			req: &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(
				`[{"type":"custom_tool_call","call_id":"call_1","input":"{}"}]`)},
			want: "custom_tool_call item is missing name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.req.MaxOutputTokens = &maxTokens
			_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, tt.req)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.True(t, reasoning.IsClientError(err))
		})
	}
}

// A media URL that cannot be read is not the client's body being wrong: the
// same request may succeed once the fetch works, so the marker stays off and
// the failure keeps its internal status.
func TestOpenAIResponsesRequestToClaudeMessagesLeavesMediaFailureUnmarked(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(context.Context, types.FileSource, ...string) (string, string, error) {
			return "", "", assert.AnError
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	maxTokens := uint(64)
	_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: &maxTokens,
		Input: json.RawMessage(
			`[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]}]`),
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get file data failed")
	assert.False(t, reasoning.IsClientError(err))
}

func TestOpenAIResponsesRequestToClaudeMessagesAcceptsReadableRequest(t *testing.T) {
	maxTokens := uint(64)
	converted, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: &maxTokens,
		Input:           json.RawMessage(`"hi"`),
		Tools:           json.RawMessage(`[{"type":"function","name":"lookup"}]`),
	})
	require.NoError(t, err)
	require.Len(t, converted.Tools, 1)
}
