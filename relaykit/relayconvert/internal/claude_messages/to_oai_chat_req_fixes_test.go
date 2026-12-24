package claudemessages

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/QuantumNous/new-api/relaykit/types"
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
	// The gate lives on the message-content path: the system path already
	// branches on OpenRouter before it copies the marker, so a system block
	// would pass whether or not the gate exists.
	textBlock := dto.ClaudeMediaMessage{
		Type:         "text",
		Text:         lo.ToPtr("be terse"),
		CacheControl: []byte(`{"type":"ephemeral"}`),
	}
	request := func(t *testing.T, info *convmeta.Values) *dto.GeneralOpenAIRequest {
		t.Helper()
		converted, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
			Model:     "claude-test",
			MaxTokens: lo.ToPtr(uint(64)),
			Messages:  []dto.ClaudeMessage{{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock}}},
		}, info)
		require.NoError(t, err)
		require.NotEmpty(t, converted.Messages)
		return converted
	}

	plain := request(t, &convmeta.Values{})
	assert.Empty(t, plain.Messages[0].ParseContent()[0].CacheControl)

	openRouter := request(t, &convmeta.Values{
		ChannelMetaAttached: true,
		UpstreamModelName:   "anthropic/claude-sonnet-4",
		Options:             &convmeta.Options{OpenRouterDialect: true},
	})
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(openRouter.Messages[0].ParseContent()[0].CacheControl))

	// A non-Claude model on the OpenRouter dialect also rejects the marker.
	otherModel := request(t, &convmeta.Values{
		ChannelMetaAttached: true,
		UpstreamModelName:   "openai/gpt-5",
		Options:             &convmeta.Options{OpenRouterDialect: true},
	})
	assert.Empty(t, otherModel.Messages[0].ParseContent()[0].CacheControl)
}

// Claude Code writes its session id into metadata.user_id; without the
// derivation the second turn of a conversation never hits the upstream cache.
func TestPromptCacheKeyDerivedFromMetadataSession(t *testing.T) {
	converted, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Metadata:  json.RawMessage(`{"user_id":"{\"device_id\":\"dev\",\"session_id\":\"sess-123\"}"}`),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, &convmeta.Values{})
	require.NoError(t, err)
	assert.Equal(t, "sess-123", converted.PromptCacheKey)

	// A plain user id names a user, not a conversation.
	plain, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Metadata:  json.RawMessage(`{"user_id":"user-9"}`),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, &convmeta.Values{})
	require.NoError(t, err)
	assert.Empty(t, plain.PromptCacheKey)

	// Claude Code has also written the session id as the tail of a compound
	// user id, and it sends a top-level metadata.session_id beside it.
	compound, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Metadata:  json.RawMessage(`{"user_id":"user_0784b260bff170af_account_261d5434-c8c2-431f-b07d-2e480cd4622f_session_b4e5aaaa-9a3e-47c4-84ad-3a70f38c676e"}`),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, &convmeta.Values{})
	require.NoError(t, err)
	assert.Equal(t, "b4e5aaaa-9a3e-47c4-84ad-3a70f38c676e", compound.PromptCacheKey)

	topLevel, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Metadata:  json.RawMessage(`{"session_id":"top-level-session","user_id":{"device_id":"dev"}}`),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, &convmeta.Values{})
	require.NoError(t, err)
	assert.Equal(t, "top-level-session", topLevel.PromptCacheKey)

	long, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Metadata:  json.RawMessage(`{"user_id":"{\"session_id\":\"` + strings.Repeat("s", 80) + `\"}"}`),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
	}, &convmeta.Values{})
	require.NoError(t, err)
	assert.Len(t, long.PromptCacheKey, 64)
}

// A channel whose upstream accepts the breakpoint turns the marker on for any
// model name; leaving it off keeps the marker local to OpenRouter's Claude.
func TestCacheControlPassthroughChannelSetting(t *testing.T) {
	textBlock := dto.ClaudeMediaMessage{
		Type:         "text",
		Text:         lo.ToPtr("be terse"),
		CacheControl: []byte(`{"type":"ephemeral"}`),
	}
	converted, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Messages:  []dto.ClaudeMessage{{Role: "user", Content: []dto.ClaudeMediaMessage{textBlock}}},
	}, &convmeta.Values{
		ChannelMetaAttached: true,
		UpstreamModelName:   "claude-test",
		Options:             &convmeta.Options{CacheControlPassthrough: true},
	})
	require.NoError(t, err)
	require.NotEmpty(t, converted.Messages)
	assert.JSONEq(t, `{"type":"ephemeral"}`, string(converted.Messages[0].ParseContent()[0].CacheControl))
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

// Claude's output_format has no name unless the caller sets one, but Chat's
// response_format.json_schema.name is required; leaving it out makes the
// upstream reject the request. Both the Chat and the Responses conversion must
// fill the same default.
func TestOutputFormatWithoutNameFillsBothRoutes(t *testing.T) {
	const format = `{"type":"json_schema","schema":{"type":"object"},"strict":true}`

	chat, err := ClaudeMessagesRequestToOpenAIChat(context.Background(), dto.ClaudeRequest{
		Model:        "claude-test",
		MaxTokens:    lo.ToPtr(uint(64)),
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputFormat: []byte(format),
	}, &convmeta.Values{})
	require.NoError(t, err)
	require.NotNil(t, chat.ResponseFormat)
	assert.JSONEq(t, `{"schema":{"type":"object"},"name":"output","strict":true}`, string(chat.ResponseFormat.JsonSchema))

	responses, _ := responsesRequestFor(t, nil, dto.ClaudeRequest{
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputFormat: []byte(format),
	})
	var text map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(responses.Text, &text))
	require.Contains(t, text, "format")
	assert.JSONEq(t, `{"type":"json_schema","schema":{"type":"object"},"name":"output","strict":true}`, string(text["format"]))
}

// A block Chat cannot carry used to disappear without a trace; the conversion
// now names the block it dropped. Thinking has no request-side Chat part, and
// mcp_tool_use belongs to a Responses-only surface.
func TestUnsupportedContentBlocksAreReportedOnChatPath(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	_, err := ClaudeMessagesRequestToOpenAIChat(ctx, dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Messages: []dto.ClaudeMessage{
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{
				{Type: "thinking", Thinking: lo.ToPtr("considering")},
				{Type: "mcp_tool_use", Id: "mcp_1", Name: "mcp_server"},
				{Type: "text", Text: lo.ToPtr("hi")},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 2)
	for index, blockType := range []string{"thinking", "mcp_tool_use"} {
		assert.Equal(t, "unsupported_content_block", diagnostics[index].Code)
		assert.Equal(t, types.ConversionDiagnosticWarning, diagnostics[index].Severity)
		assert.Equal(t, fmt.Sprintf("messages[0].content[%d]", index), diagnostics[index].Path)
		assert.Contains(t, diagnostics[index].Message, blockType)
	}
}

// The same redacted_thinking block loses encrypted continuation state on
// either target, so both routes must describe the loss with the same code and
// the same severity. Reporting it as a warning here let the two routes tell
// different stories about one request.
//
// This test covers the diagnostic shape only. Neither route rejects the
// request under the safe policy today: the only production call to
// types.RejectConversionLoss sits in toolconv/encode.go and sees the tool
// set's diagnostics, not the token-level collector these two paths write to.
func TestRedactedThinkingLossIsReportedIdenticallyOnBothRoutes(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "redacted_thinking", Data: "encrypted-state"},
			{Type: "text", Text: lo.ToPtr("hi")},
		}},
	}}

	chatCtx, chatCollector := convdiag.WithCollector(context.Background())
	_, err := ClaudeMessagesRequestToOpenAIChat(chatCtx, dto.ClaudeRequest{
		Model:     request.Model,
		MaxTokens: lo.ToPtr(uint(64)),
		Messages:  request.Messages,
	}, &convmeta.Values{})
	require.NoError(t, err)
	chatDiagnostics := chatCollector.Diagnostics()

	_, responsesDiagnostics := responsesRequestFor(t, nil, request)

	require.Len(t, chatDiagnostics, 1)
	require.Len(t, responsesDiagnostics, 1)
	for _, diagnostics := range [][]types.ConversionDiagnostic{chatDiagnostics, responsesDiagnostics} {
		assert.Equal(t, "continuation_state_lost", diagnostics[0].Code)
		assert.Equal(t, types.ConversionDiagnosticError, diagnostics[0].Severity)
		assert.Equal(t, "messages[0].content[0]", diagnostics[0].Path)
	}
}

// A tool_result image Chat cannot reference used to disappear with no record,
// so the consume log showed no conversion loss on the Chat route while the
// Responses route reported one for the same input. The drop is now reported
// under the code and severity the content-level image path uses.
func TestToolResultReportsUnrepresentableImage(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	_, err := ClaudeMessagesRequestToOpenAIChat(ctx, dto.ClaudeRequest{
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
				}},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_media_source", diagnostics[0].Code)
	assert.Equal(t, types.ConversionDiagnosticError, diagnostics[0].Severity)
	assert.Equal(t, "messages[2].content[0].content.source", diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, "file")
}

// A tool_result with nothing but an image Chat cannot reference still reaches
// the model: the original blocks are stringified into the tool message. The
// diagnostic has to say so. Claiming the image "was omitted" would send an
// operator looking upstream for a picture that is inside that JSON text.
func TestToolResultKeepsImageInsideStringifiedResult(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request, err := ClaudeMessagesRequestToOpenAIChat(ctx, dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "read it"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_use", Id: "toolu_1", Name: "read", Input: map[string]any{}},
			}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_result", ToolUseId: "toolu_1", Content: []dto.ClaudeMediaMessage{
					{Type: "image", Source: &dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}},
				}},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	// The image is still there, inside the stringified result.
	tool := request.Messages[2]
	require.Equal(t, "tool", tool.Role)
	assert.Contains(t, tool.StringContent(), "file_abc", "the JSON form must keep the original block")

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_media_source", diagnostics[0].Code)
	assert.Equal(t, types.ConversionDiagnosticError, diagnostics[0].Severity)
	assert.Equal(t, "messages[2].content[0].content.source", diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, `image with source type "file"`)
	assert.NotContains(t, diagnostics[0].Message, "was omitted", "the image travelled in the JSON text, not nowhere")
	assert.Contains(t, diagnostics[0].Message, "sent as JSON text")
}

// A block type outside the text/image mapping stringifies the whole result.
// An image without a Chat part had already been collected by then, so the
// report must still happen: dropping it would leave the image inside the JSON
// text with nothing in the consume log saying so.
func TestToolResultReportsImageAlongsideUnmappedBlock(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request, err := ClaudeMessagesRequestToOpenAIChat(ctx, dto.ClaudeRequest{
		Model:     "claude-test",
		MaxTokens: lo.ToPtr(uint(64)),
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "read it"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_use", Id: "toolu_1", Name: "read", Input: map[string]any{}},
			}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{
				{Type: "tool_result", ToolUseId: "toolu_1", Content: []dto.ClaudeMediaMessage{
					{Type: "image", Source: &dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}},
					{Type: "document", Source: &dto.ClaudeMessageSource{Type: "text", Data: "hello"}},
				}},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	assert.Contains(t, request.Messages[2].StringContent(), "file_abc", "the image travels inside the JSON text")

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_media_source", diagnostics[0].Code)
	assert.Equal(t, types.ConversionDiagnosticError, diagnostics[0].Severity)
	assert.True(t, strings.HasSuffix(diagnostics[0].Path, ".source"), "path was %q", diagnostics[0].Path)
	assert.Contains(t, diagnostics[0].Message, `image with source type "file"`)
	assert.Contains(t, diagnostics[0].Message, "sent as JSON text")
}

// The same unmapped block can appear next to a text block, so the report for
// that branch must not claim no text survived. It names only the outcome.
func TestToolResultReportsImageAlongsideUnmappedBlockWithText(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	_, err := ClaudeMessagesRequestToOpenAIChat(ctx, dto.ClaudeRequest{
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
					{Type: "document", Source: &dto.ClaudeMessageSource{Type: "text", Data: "hello"}},
				}},
			}},
		},
	}, &convmeta.Values{})
	require.NoError(t, err)

	diagnostics := collector.Diagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_media_source", diagnostics[0].Code)
	assert.NotContains(t, diagnostics[0].Message, "no text survived", "text is present in this array")
	assert.Contains(t, diagnostics[0].Message, "sent as JSON text")
}
