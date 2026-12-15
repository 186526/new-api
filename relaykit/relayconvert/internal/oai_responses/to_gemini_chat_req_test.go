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

// A Responses request Gemini cannot carry is the client's own invalid request:
// the marker makes the host answer 400 and keep the channel's health out of it.
func TestOpenAIResponsesRequestToGeminiChatMarksClientInputErrors(t *testing.T) {
	tests := []struct {
		name string
		req  *dto.OpenAIResponsesRequest
		want string
	}{
		{
			name: "unsupported input type",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`123`)},
			want: `unsupported responses input type "number"`,
		},
		{
			name: "malformed input array",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`[1]`)},
			want: "invalid responses input array",
		},
		{
			name: "malformed tools",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`"hi"`), Tools: json.RawMessage(`{"a":1}`)},
			want: "invalid tools",
		},
		{
			name: "malformed tool entry",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`"hi"`), Tools: json.RawMessage(`[123]`)},
			want: "invalid tools",
		},
		{
			name: "truncated instructions",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`"hi"`), Instructions: json.RawMessage(`"abc`)},
			want: "invalid instructions",
		},
		{
			name: "nameless function call",
			req: &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(
				`[{"type":"function_call","call_id":"call_1","arguments":"{}"}]`)},
			want: "function_call item is missing name",
		},
		{
			name: "nameless custom tool call",
			req: &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(
				`[{"type":"custom_tool_call","call_id":"call_1","input":"{}"}]`)},
			want: "custom_tool_call item is missing name",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), tt.req, &convmeta.Values{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tt.want)
			assert.True(t, reasoning.IsClientError(err))
		})
	}
}

// A media URL that cannot be read is not the client's body being wrong: the
// same request may succeed once the fetch works, so the marker stays off and
// the failure keeps its internal status.
func TestOpenAIResponsesRequestToGeminiChatLeavesMediaFailureUnmarked(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(context.Context, types.FileSource, ...string) (string, string, error) {
			return "", "", assert.AnError
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gemini-test",
		Input: json.RawMessage(
			`[{"role":"user","content":[{"type":"input_image","image_url":"https://example.com/a.png"}]}]`),
	}, &convmeta.Values{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "get file data from")
	assert.False(t, reasoning.IsClientError(err))
}

func TestOpenAIResponsesRequestToGeminiChatAcceptsReadableRequest(t *testing.T) {
	converted, err := OpenAIResponsesRequestToGeminiChat(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gemini-test",
		Input: json.RawMessage(`"hi"`),
		Tools: json.RawMessage(`[{"type":"function","name":"lookup"}]`),
	}, &convmeta.Values{})
	require.NoError(t, err)
	require.Len(t, converted.Contents, 1)
}
