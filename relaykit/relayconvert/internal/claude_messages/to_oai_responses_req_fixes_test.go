package claudemessages

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func responsesRequestFor(t *testing.T, ctx context.Context, request dto.ClaudeRequest) (*dto.OpenAIResponsesRequest, []types.ConversionDiagnostic) {
	t.Helper()
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, collector := convdiag.WithCollector(ctx)
	request.Model = "claude-test"
	if request.MaxTokens == nil {
		request.MaxTokens = lo.ToPtr(uint(64))
	}
	converted, err := ClaudeMessagesRequestToOpenAIResponses(ctx, request, &convmeta.Values{})
	require.NoError(t, err)
	return converted, collector.Diagnostics()
}

func hasDiagnostic(diagnostics []types.ConversionDiagnostic, code string) bool {
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == code {
			return true
		}
	}
	return false
}

// Reading a URL through the base64 branch would produce "data::base64,<url>";
// reading base64 through the URL branch would forward raw bytes as a URL.
func TestClaudeSourceURLBranchesOnSourceType(t *testing.T) {
	assert.Equal(t, "https://example.test/a.png", claudeSourceURL(&dto.ClaudeMessageSource{
		Type: "url", Url: "https://example.test/a.png",
	}))
	assert.Equal(t, "data:image/png;base64,AAAA", claudeSourceURL(&dto.ClaudeMessageSource{
		Type: "base64", MediaType: "image/png", Data: "AAAA",
	}))
	assert.Equal(t, "data:image/png;base64,AAAA", claudeSourceURL(&dto.ClaudeMessageSource{
		Type: "base64", MediaType: "image/png", Data: "data:image/png;base64,AAAA",
	}))
	// A Files API reference is an id, not bytes: it must not become a URL.
	assert.Empty(t, claudeSourceURL(&dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}))
	assert.Empty(t, claudeSourceURL(&dto.ClaudeMessageSource{Type: "text", Data: "hello"}))
}

// Responses input_file carries PDF bytes only, so a text document travels as
// input_text and anything else is refused with a reason instead of being
// forwarded as a file the upstream would reject.
func TestClaudeDocumentSourceToResponsesInputFile(t *testing.T) {
	inputFile, reason := claudeSourceToResponsesInputFile(&dto.ClaudeMessageSource{
		Type: "base64", MediaType: "application/pdf", Data: "JVBERi0=",
	})
	assert.Empty(t, reason)
	assert.Equal(t, map[string]any{
		"type": "input_file", "file_data": "data:application/pdf;base64,JVBERi0=",
	}, inputFile)

	for _, testCase := range []struct {
		name   string
		source *dto.ClaudeMessageSource
	}{
		{"text document", &dto.ClaudeMessageSource{Type: "text", Data: "hello"}},
		{"files api reference", &dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}},
		{"non-pdf base64", &dto.ClaudeMessageSource{Type: "base64", MediaType: "text/csv", Data: "AAA"}},
		{"base64 without data", &dto.ClaudeMessageSource{Type: "base64", MediaType: "application/pdf"}},
		{"no source", nil},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			inputFile, reason := claudeSourceToResponsesInputFile(testCase.source)
			assert.Nil(t, inputFile)
			assert.NotEmpty(t, reason)
		})
	}
}

// One block the part union cannot express must not drag the whole tool_result
// down with it: the expressible blocks stay in the parts array the model can
// read, and the dropped block is reported on its own. The JSON fallback is for
// a result with nothing left, not for one bad element.
func TestClaudeToolResultDropsOnlyTheUnrepresentableBlock(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "user", Content: "read it"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_use", Id: "toolu_1", Name: "read", Input: map[string]any{}},
		}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_result", ToolUseId: "toolu_1", Content: []dto.ClaudeMediaMessage{
				{Type: "text", Text: lo.ToPtr("page one")},
				{Type: "image", Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "image/png", Data: "AAAA"}},
				{Type: "image", Source: &dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}},
			}},
		}},
	}}
	converted, diagnostics := responsesRequestFor(t, nil, request)

	require.NoError(t, json.Unmarshal(converted.Input, &[]any{}))
	output := string(converted.Input)
	assert.Contains(t, output, `"type":"input_text"`, "the readable text must stay a part")
	assert.Contains(t, output, `"type":"input_image"`, "the expressible image must stay a part")
	assert.NotContains(t, output, "file_abc", "the unrepresentable image must not travel as a part")
	assert.NotContains(t, output, `\"type\":\"text\"`, "a single bad block must not stringify the whole result")
	require.True(t, hasDiagnostic(diagnostics, "unsupported_media_source"))
}

// When no block survives, there is no parts array to send, so the JSON text is
// the only shape left that keeps the result visible to the model.
func TestClaudeToolResultFallsBackToJSONTextWhenNothingIsExpressible(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "user", Content: "read it"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_use", Id: "toolu_1", Name: "read", Input: map[string]any{}},
		}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_result", ToolUseId: "toolu_1", Content: []dto.ClaudeMediaMessage{
				{Type: "image", Source: &dto.ClaudeMessageSource{Type: "file", Url: "file_abc"}},
			}},
		}},
	}}
	converted, diagnostics := responsesRequestFor(t, nil, request)

	require.NoError(t, json.Unmarshal(converted.Input, &[]any{}))
	output := string(converted.Input)
	assert.Contains(t, output, "function_call_output")
	assert.Contains(t, output, "file_abc", "the JSON fallback keeps every block visible")
	require.True(t, hasDiagnostic(diagnostics, "unsupported_media_source"))
}

// A tool_result whose every block maps must still travel as parts, so the
// fallback stays a fallback rather than swallowing expressible results.
func TestClaudeToolResultStaysPartsWhenEveryBlockMaps(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "user", Content: "screenshot"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_use", Id: "toolu_1", Name: "shot", Input: map[string]any{}},
		}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_result", ToolUseId: "toolu_1", Content: []dto.ClaudeMediaMessage{
				{Type: "text", Text: lo.ToPtr("done")},
				{Type: "image", Source: &dto.ClaudeMessageSource{Type: "base64", MediaType: "image/png", Data: "AAAA"}},
			}},
		}},
	}}
	converted, diagnostics := responsesRequestFor(t, nil, request)

	assert.Contains(t, string(converted.Input), `"type":"input_text"`)
	assert.Contains(t, string(converted.Input), `"type":"input_image"`)
	assert.False(t, hasDiagnostic(diagnostics, "unsupported_media_source"))
}

// An encrypted thinking block has no Responses input form and drops
// continuation state, which the caller must see rather than discover later.
// The data is exactly what Claude Code sends an assistant turn back as that
// turn's visible reasoning state.
func TestClaudeRedactedThinkingIsReportedAsContinuationLoss(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "thinking", Thinking: lo.ToPtr("checking the file")},
			{Type: "redacted_thinking", Data: "opaque"},
			{Type: "text", Text: lo.ToPtr("answer")},
		}},
	}}
	_, diagnostics := responsesRequestFor(t, nil, request)

	require.True(t, hasDiagnostic(diagnostics, "continuation_state_lost"))
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == "continuation_state_lost" {
			assert.Equal(t, types.ConversionDiagnosticError, diagnostic.Severity)
			assert.Contains(t, diagnostic.Path, "messages[1].content[1]")
		}
	}
}

// An unknown block type used to vanish without a trace; the conversion now
// says which block it could not carry.
func TestClaudeUnknownContentBlockIsReported(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "user", Content: []dto.ClaudeMediaMessage{
			{Type: "text", Text: lo.ToPtr("hi")},
			{Type: "mcp_tool_use", Id: "mcp_1"},
		}},
	}}
	_, diagnostics := responsesRequestFor(t, nil, request)

	require.True(t, hasDiagnostic(diagnostics, "unsupported_content_block"))
	for _, diagnostic := range diagnostics {
		if diagnostic.Code == "unsupported_content_block" {
			assert.Equal(t, types.ConversionDiagnosticWarning, diagnostic.Severity)
			assert.Contains(t, diagnostic.Message, "mcp_tool_use")
		}
	}
}

// Claude's output_format and the Responses text.format share a shape; without
// the mapping the schema constraint never reaches the upstream.
func TestOutputFormatBecomesResponsesTextFormat(t *testing.T) {
	request := dto.ClaudeRequest{
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputFormat: []byte(`{"type":"json_schema","schema":{"type":"object"},"strict":true}`),
	}
	converted, _ := responsesRequestFor(t, nil, request)

	require.NotEmpty(t, converted.Text)
	var text map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(converted.Text, &text))
	require.Contains(t, text, "format")
	assert.JSONEq(t, `{"type":"json_schema","schema":{"type":"object"},"strict":true,"name":"output"}`, string(text["format"]))
}

// A grammar-based output_format has no text.format equivalent and must be
// dropped with a diagnostic rather than forwarded as an unknown format.
func TestOutputFormatGrammarIsDroppedOnResponsesPath(t *testing.T) {
	request := dto.ClaudeRequest{
		Messages:     []dto.ClaudeMessage{{Role: "user", Content: "hi"}},
		OutputFormat: []byte(`{"type":"grammar","grammar":"root ::= x"}`),
	}
	converted, diagnostics := responsesRequestFor(t, nil, request)

	assert.Empty(t, converted.Text)
	require.True(t, hasDiagnostic(diagnostics, "output_format_unrepresentable"))
}

// A text document becomes input_text: input_file only carries PDF bytes, so
// the old mapping sent non-PDF content as a file the upstream rejects.
func TestClaudeTextDocumentBecomesInputText(t *testing.T) {
	request := dto.ClaudeRequest{Messages: []dto.ClaudeMessage{
		{Role: "user", Content: []dto.ClaudeMediaMessage{
			{Type: "document", Source: &dto.ClaudeMessageSource{Type: "text", Data: "quarterly numbers"}},
		}},
	}}
	converted, diagnostics := responsesRequestFor(t, nil, request)

	assert.Contains(t, string(converted.Input), `"type":"input_text"`)
	assert.Contains(t, string(converted.Input), "quarterly numbers")
	assert.False(t, hasDiagnostic(diagnostics, "unsupported_media_source"))
}
