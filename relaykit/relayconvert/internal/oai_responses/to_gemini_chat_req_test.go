package oairesponses

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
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
		{
			name: "numeric tool_choice",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`"hi"`), ToolChoice: json.RawMessage(`123`)},
			want: "invalid tool_choice",
		},
		{
			name: "stateful previous_response_id",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`"hi"`), PreviousResponseID: "resp_1"},
			want: "does not support stateful fields",
		},
		{
			// This is the only entry that reaches the text config on a
			// conversion path: the Claude converter never reads req.Text.
			name: "malformed text config",
			req:  &dto.OpenAIResponsesRequest{Model: "gemini-test", Input: json.RawMessage(`"hi"`), Text: json.RawMessage(`[1]`)},
			want: "invalid text config",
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

// A media read now reports two causes with one message. Inline base64 the
// client encoded wrongly cannot be fixed by retrying, so it is the client's
// invalid request; a URL that could not be fetched may work on another attempt
// and must keep its internal status.
func TestOpenAIResponsesRequestToGeminiChatMediaReadSplitsBase64FromFetch(t *testing.T) {
	_, decodeErr := base64.StdEncoding.DecodeString("!!!")
	require.Error(t, decodeErr)

	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(_ context.Context, source types.FileSource, _ ...string) (string, string, error) {
			if source.IsURL() {
				return "", "", errors.New("dial tcp: connection refused")
			}
			return "", "", fmt.Errorf("failed to decode base64 data: %w", decodeErr)
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	maxTokens := uint(64)
	body := func(imageURL string) *dto.OpenAIResponsesRequest {
		return &dto.OpenAIResponsesRequest{
			Model:           "test-model",
			MaxOutputTokens: &maxTokens,
			Input:           json.RawMessage(`[{"role":"user","content":[{"type":"input_image","image_url":"` + imageURL + `"}]}]`),
		}
	}

	t.Run("malformed base64", func(t *testing.T) {
		_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), body("data:image/png;base64,!!!"), &convmeta.Values{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to decode base64 data")
		assert.True(t, reasoning.IsClientError(err))
	})

	t.Run("url fetch failure", func(t *testing.T) {
		_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), body("https://example.com/a.png"), &convmeta.Values{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dial tcp")
		assert.False(t, reasoning.IsClientError(err))
	})
}

// An unsupported mime is read from the client's own field, so no upstream
// change can make the same body succeed: it is the client's invalid request.
func TestOpenAIResponsesRequestToGeminiChatMarksUnsupportedMime(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(context.Context, types.FileSource, ...string) (string, string, error) {
			return "AAAA", "image/svg+xml", nil
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), &dto.OpenAIResponsesRequest{
		Model: "gemini-test",
		Input: json.RawMessage(
			`[{"role":"user","content":[{"type":"input_image","image_url":"data:image/svg+xml;base64,AAAA"}]}]`),
	}, &convmeta.Values{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mime type is not supported by Gemini: 'image/svg+xml'")
	assert.True(t, reasoning.IsClientError(err))
}

// Gemini reaches the same classifier through its own call site, so an inline
// body it cannot read is the client's error even when the resolver reports an
// opaque failure, and a URL failure keeps its retryable status.
func TestOpenAIResponsesRequestToGeminiChatClassifiesMediaFailureBySource(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(_ context.Context, source types.FileSource, _ ...string) (string, string, error) {
			if source.IsURL() {
				return "", "", errors.New("dial tcp: connection refused")
			}
			return "", "", errors.New("unexpected end of inline payload")
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	maxTokens := uint(64)
	body := func(imageURL string) *dto.OpenAIResponsesRequest {
		return &dto.OpenAIResponsesRequest{
			Model:           "test-model",
			MaxOutputTokens: &maxTokens,
			Input:           json.RawMessage(`[{"role":"user","content":[{"type":"input_image","image_url":"` + imageURL + `"}]}]`),
		}
	}

	t.Run("inline source is the client's error", func(t *testing.T) {
		_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), body("data:image/png;base64,AAAA"), &convmeta.Values{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected end of inline payload")
		assert.True(t, reasoning.IsClientError(err))
	})

	t.Run("url source keeps its retryable status", func(t *testing.T) {
		_, err := OpenAIResponsesRequestToGeminiChat(context.Background(), body("https://example.com/a.png"), &convmeta.Values{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dial tcp")
		assert.False(t, reasoning.IsClientError(err))
	})
}
