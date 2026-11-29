package claudemessages

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func claudeRequestWithSystem(t *testing.T, system any) *dto.GeneralOpenAIRequest {
	t.Helper()
	request, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		System:    system,
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, &convmeta.Values{})
	require.NoError(t, err)
	return request
}

// Reverting the strings.Join separator turns this into "first candies".
func TestSystemBlocksJoinWithBlankLine(t *testing.T) {
	request := claudeRequestWithSystem(t, []any{
		map[string]any{"type": "text", "text": "first"},
		map[string]any{"type": "text", "text": "candies"},
	})

	require.NotEmpty(t, request.Messages)
	assert.Equal(t, "system", request.Messages[0].Role)
	assert.Equal(t, "first\n\ncandies", request.Messages[0].StringContent())
}

// Reverting to the "abort the whole array on one unusable image" behaviour
// would emit the JSON form instead of the readable text plus the good image.
func TestToolResultSkipsUnrepresentableImageAndKeepsText(t *testing.T) {
	const goodImage = "iVBORw0KGgo="
	request, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "read it"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_use", Id: "toolu_1", Name: "read", Input: map[string]any{}},
			}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_result", ToolUseId: "toolu_1", Content: []dto.ClaudeMediaMessage{
					{Type: "text", Text: lo.ToPtr("page one")},
					{Type: "image", Source: &dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}},
					{Type: "image", Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "image/png", Data: goodImage}},
				}},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	tool := request.Messages[2]
	assert.Equal(t, "tool", tool.Role)
	assert.Equal(t, "page one", tool.StringContent(), "the file-source image must not force the JSON form")

	user := request.Messages[3]
	parts := user.ParseContent()
	require.Len(t, parts, 1)
	assert.Equal(t, dto.ContentTypeImageURL, parts[0].Type)
	assert.Equal(t, "data:image/png;base64,"+goodImage, parts[0].GetImageMedia().Url)
}

// Only OpenRouter's Claude surface accepts cache_control on content parts;
// reverting the single gate leaks the marker onto every Chat upstream.
func TestCacheControlReachesOnlyOpenRouterClaude(t *testing.T) {
	cacheControl := []byte(`{"type":"ephemeral"}`)
	system := []any{map[string]any{"type": "text", "text": "be terse", "cache_control": map[string]any{"type": "ephemeral"}}}

	plain := claudeRequestWithSystem(t, system)
	require.NotEmpty(t, plain.Messages)
	assert.Empty(t, plain.Messages[0].ParseContent()[0].CacheControl)

	openRouter := &convmeta.Values{
		ChannelMetaAttached: true,
		UpstreamModelName:   "anthropic/claude-sonnet-4",
		Options:             &convmeta.Options{OpenRouterDialect: true},
	}
	request, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		System:    system,
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, openRouter)
	require.NoError(t, err)
	require.NotEmpty(t, request.Messages)
	assert.JSONEq(t, string(cacheControl), string(request.Messages[0].ParseContent()[0].CacheControl))
}

// Reverting the mapping leaves response_format empty, so the upstream drops the
// schema constraint and returns free text.
func TestOutputFormatBecomesChatResponseFormat(t *testing.T) {
	request, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:        "claude-test",
		MaxTokens:    lo.ToPtr(uint(64)),
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputFormat: []byte(`{"type":"json_schema","schema":{"type":"object"},"name":"answer","strict":true}`),
	}, &convmeta.Values{})
	require.NoError(t, err)

	require.NotNil(t, request.ResponseFormat)
	assert.Equal(t, "json_schema", request.ResponseFormat.Type)
	assert.JSONEq(t, `{"schema":{"type":"object"},"name":"answer","strict":true}`, string(request.ResponseFormat.JsonSchema))
}

func TestOutputFormatUnknownTypeIsReported(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request, err := ClaudeMessagesRequestToOpenAIChat(ctx, dto.ClaudeRequest{
		Model:        "claude-test",
		MaxTokens:    lo.ToPtr(uint(64)),
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputFormat: []byte(`{"type":"grammar"}`),
	}, &convmeta.Values{})
	require.NoError(t, err)
	assert.Nil(t, request.ResponseFormat)

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "output_format_unrepresentable", diagnostics[0].Code)
}
