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
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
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
		{
			name: "nameless function call",
			req: &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(
				`[{"type":"function_call","call_id":"call_1","arguments":"{}"}]`)},
			want: "function_call item is missing name",
		},
		{
			name: "function call with blank name",
			req: &dto.OpenAIResponsesRequest{Model: "claude-test", Input: json.RawMessage(
				`[{"type":"function_call","call_id":"call_1","name":"   ","arguments":"{}"}]`)},
			want: "function_call item is missing name",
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

// A media read now reports two causes with one message. Inline base64 the
// client encoded wrongly cannot be fixed by retrying, so it is the client's
// invalid request; a URL that could not be fetched may work on another attempt
// and must keep its internal status.
func TestOpenAIResponsesRequestToClaudeMessagesMediaReadSplitsBase64FromFetch(t *testing.T) {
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
		_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, body("data:image/png;base64,!!!"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "failed to decode base64 data")
		assert.True(t, reasoning.IsClientError(err))
	})

	t.Run("url fetch failure", func(t *testing.T) {
		_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, body("https://example.com/a.png"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dial tcp")
		assert.False(t, reasoning.IsClientError(err))
	})
}

// Claude has no error for an unsupported mime: the block is dropped and the
// request continues, so marking this path would hide work that still succeeds.
// The diagnostic is the only trace, and it is checked so the behavior the
// review asked about stays pinned.
func TestOpenAIResponsesRequestToClaudeMessagesOmitsUnsupportedMimeWithDiagnostic(t *testing.T) {
	relaymedia.SetMediaResolver(relaymedia.MediaResolver{
		GetBase64Data: func(context.Context, types.FileSource, ...string) (string, string, error) {
			return "AAAA", "image/bmp", nil
		},
	})
	t.Cleanup(func() { relaymedia.SetMediaResolver(relaymedia.MediaResolver{}) })

	ctx, collector := convdiag.WithCollector(context.Background())
	maxTokens := uint(64)
	converted, err := OpenAIResponsesRequestToClaudeMessages(ctx, &convmeta.Values{}, &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: &maxTokens,
		Input: json.RawMessage(
			`[{"role":"user","content":[{"type":"input_image","image_url":"data:image/bmp;base64,AAAA"}]}]`),
	})
	require.NoError(t, err)
	require.NotNil(t, converted)

	diagnostics := collector.Diagnostics()
	require.NotEmpty(t, diagnostics)
	assert.Equal(t, "unsupported_media_type", diagnostics[0].Code)
}

// The classification follows the source: an inline body Claude cannot read is
// the client's error even when the resolver reports it as an opaque failure,
// while the same opaque failure on a URL keeps the request retryable. The
// second case is the one that must not regress into a 400, because a timeout or
// a 5xx on the other end is not the client's body.
func TestOpenAIResponsesRequestToClaudeMessagesClassifiesMediaFailureBySource(t *testing.T) {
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
		_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, body("data:image/png;base64,AAAA"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unexpected end of inline payload")
		assert.True(t, reasoning.IsClientError(err))
	})

	t.Run("url source keeps its retryable status", func(t *testing.T) {
		_, err := OpenAIResponsesRequestToClaudeMessages(context.Background(), &convmeta.Values{}, body("https://example.com/a.png"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "dial tcp")
		assert.False(t, reasoning.IsClientError(err))
	})
}

// A Responses reasoning summary has no signature, and a Claude thinking block
// without one is rejected by a native upstream. The summary is reported as
// unsent rather than replayed as an unsigned block.
func TestReasoningSummaryIsNotReplayedAsUnsignedThinking(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	maxTokens := uint(64)
	request := &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: &maxTokens,
		Input: json.RawMessage(`[
			{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"thought"}]},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}
		]`),
	}
	converted, err := OpenAIResponsesRequestToClaudeMessages(ctx, &convmeta.Values{}, request)
	require.NoError(t, err)
	for _, message := range converted.Messages {
		for _, block := range claudeTestBlocks(t, message) {
			assert.NotEqual(t, "thinking", block.Type, "an unsigned thinking block would be rejected by a native upstream")
		}
	}
	var codes []string
	for _, diagnostic := range collector.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "reasoning_summary_unsent")
}

// An encrypted reasoning item is never written into the Claude history as a
// thinking block either; it waits for the carry sidecar.
func TestEncryptedReasoningIsNotWrittenAsUnsignedThinking(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	maxTokens := uint(64)
	request := &dto.OpenAIResponsesRequest{
		Model:           "claude-test",
		MaxOutputTokens: &maxTokens,
		Input: json.RawMessage(`[
			{"type":"reasoning","id":"rs_1","encrypted_content":"opaque"},
			{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}]}
		]`),
	}
	converted, err := OpenAIResponsesRequestToClaudeMessages(ctx, &convmeta.Values{}, request)
	require.NoError(t, err)
	for _, message := range converted.Messages {
		for _, block := range claudeTestBlocks(t, message) {
			assert.NotEqual(t, "thinking", block.Type)
		}
	}
	var codes []string
	for _, diagnostic := range collector.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "continuation_state_unsent")
}

func claudeTestBlocks(t *testing.T, message dto.ClaudeMessage) []dto.ClaudeMediaMessage {
	t.Helper()
	if message.IsStringContent() {
		return nil
	}
	blocks, err := message.ParseContent()
	require.NoError(t, err)
	return blocks
}
