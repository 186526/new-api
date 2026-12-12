package toolconv

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// responsesInputRequest builds a Responses request whose input is the given
// JSON array. The input is written verbatim so a fixture can repeat a member.
func responsesInputRequest(t *testing.T, input string) *dto.OpenAIResponsesRequest {
	t.Helper()
	require.True(t, json.Valid([]byte(input)), "fixture input is not valid JSON")
	return &dto.OpenAIResponsesRequest{Model: "gpt-test", Input: json.RawMessage(input)}
}

// responsesInputMessages converts the request to Chat and returns the messages
// the conversion produced.
func responsesInputMessages(t *testing.T, request *dto.OpenAIResponsesRequest) []dto.Message {
	t.Helper()
	out, _, err := AttachRequest(types.RelayFormatOpenAI,
		&dto.GeneralOpenAIRequest{Model: "gpt-test"}, mustExtract(t, request), &convmeta.Options{})
	require.NoError(t, err)
	attached, ok := out.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	return attached.Messages
}

func mustExtract(t *testing.T, request *dto.OpenAIResponsesRequest) Set {
	t.Helper()
	_, set, err := ExtractRequest(types.RelayFormatOpenAIResponses, request)
	require.NoError(t, err)
	return set
}

// TestResponsesInputClassifiesHistoryByTheItemMap keeps a user message that
// spells its type member twice: the item map reads the last value, so the item
// stays in the input and no history item is produced.
func TestResponsesInputClassifiesHistoryByTheItemMap(t *testing.T) {
	t.Parallel()

	request := responsesInputRequest(t, `[`+
		`{"type":"message","Type":"web_search_call","role":"user","content":"hi"},`+
		`{"type":"message","role":"user","content":"again"}]`)
	set := mustExtract(t, request)

	assert.Empty(t, set.History)
	assert.False(t, hasDiagnosticCode(set.Diagnostics, "hosted_tool_history_unsupported"))

	extracted, ok := extractResponsesInput(t, request)
	require.True(t, ok)
	assert.JSONEq(t, `[{"type":"message","Type":"web_search_call","role":"user","content":"hi"},`+
		`{"type":"message","role":"user","content":"again"}]`, string(extracted))
}

// extractResponsesInput returns the input the extraction left on the cloned
// request, so the item that must stay in the input can be read back.
func extractResponsesInput(t *testing.T, request *dto.OpenAIResponsesRequest) (json.RawMessage, bool) {
	t.Helper()
	value, _, err := ExtractRequest(types.RelayFormatOpenAIResponses, request)
	require.NoError(t, err)
	extracted, ok := value.(*dto.OpenAIResponsesRequest)
	require.True(t, ok)
	return extracted.Input, true
}

// TestResponsesInputKeepsHistoryTheItemMapNames is the mirror case: a member
// written after the type names the history item, so the item becomes history
// and keeps its diagnostic.
func TestResponsesInputKeepsHistoryTheItemMapNames(t *testing.T) {
	t.Parallel()

	request := responsesInputRequest(t, `[{"type":"web_search_call","Type":"message","id":"ws_1","status":"completed"}]`)
	set := mustExtract(t, request)

	require.Len(t, set.History, 1)
	assert.Equal(t, "web_search_call", set.History[0].NativeType)

	_, diagnostics, err := AttachRequest(types.RelayFormatOpenAI,
		&dto.GeneralOpenAIRequest{Model: "gpt-test"}, set, &convmeta.Options{})
	require.NoError(t, err)
	assert.True(t, hasDiagnosticCode(diagnostics, "hosted_tool_history_unsupported"))
}

// TestResponsesInputRejectsUnreadableItem keeps the decode error for an item
// whose value no conversion can read.
func TestResponsesInputRejectsUnreadableItem(t *testing.T) {
	t.Parallel()

	request := responsesInputRequest(t, `[{"type":"message","extra":1e400}]`)
	_, _, err := ExtractRequest(types.RelayFormatOpenAIResponses, request)
	require.Error(t, err)
}

// TestAdditionalToolsDeclarationKeepsTheStructRules pins the two rules the
// declaration decode has always followed: the type and tools members match
// without regard to case, and a tools member that is not an array keeps the
// item in the input untouched.
func TestAdditionalToolsDeclarationKeepsTheStructRules(t *testing.T) {
	t.Parallel()

	t.Run("member spelled with a capital", func(t *testing.T) {
		request := responsesInputRequest(t, `[{"type":"additional_tools","Tools":[{"type":"function","name":"test"}]}]`)
		set := mustExtract(t, request)
		require.Len(t, set.Definitions, 1)
		assert.Equal(t, "test", set.Definitions[0].Name)
		assert.True(t, hasDiagnosticCode(set.Diagnostics, "additional_tools_flattened"))
	})

	t.Run("non-string type", func(t *testing.T) {
		request := responsesInputRequest(t, `[{"type":12,"type":"additional_tools","tools":[{"type":"function","name":"test"}]}]`)
		set := mustExtract(t, request)
		assert.Empty(t, set.Definitions)
		assert.Empty(t, set.Diagnostics)
	})
}

// TestDeclarationErrorOutranksUnreadableItem pins the error a request that
// carries both a broken declaration and an unreadable ordinary item has always
// returned: the declaration is checked first, so its tool path is the error the
// caller sees rather than the earlier item's decode failure.
func TestDeclarationErrorOutranksUnreadableItem(t *testing.T) {
	t.Parallel()

	request := responsesInputRequest(t, `[3,{"type":"additional_tools","tools":[{"type":"namespace"}]}]`)
	_, _, err := ExtractRequest(types.RelayFormatOpenAIResponses, request)
	require.EqualError(t, err, "input[1].tools[0]: namespace tool requires name")
}

// TestUnreadableItemStillReportedWithoutDeclarationErrors pins that the
// deferred ordinary-item error is still returned when every declaration in the
// input decodes.
func TestUnreadableItemStillReportedWithoutDeclarationErrors(t *testing.T) {
	t.Parallel()

	request := responsesInputRequest(t, `[3,{"type":"additional_tools","tools":[{"type":"function","name":"test"}]}]`)
	_, _, err := ExtractRequest(types.RelayFormatOpenAIResponses, request)
	require.EqualError(t, err, "input[0]: json: cannot unmarshal number into Go value of type map[string]interface {}")
}

// TestNamespaceFallbackKeepsTheToolPath pins that a namespace declaration the
// struct decode cannot read is decoded as an ordinary tool, which yields the
// unsupported-hosted-tool diagnostic rather than a decode error.
func TestNamespaceFallbackKeepsTheToolPath(t *testing.T) {
	t.Parallel()

	rawTools, err := kitutil.Marshal([]map[string]any{{"type": "namespace", "name": "test", "tools": "bad"}})
	require.NoError(t, err)
	_, set, err := ExtractRequest(types.RelayFormatOpenAIResponses, &dto.OpenAIResponsesRequest{Model: "gpt-test", Tools: rawTools})
	require.NoError(t, err)

	require.Len(t, set.Definitions, 1)
	assert.Equal(t, KindNative, set.Definitions[0].Kind)

	_, diagnostics, err := AttachRequest(types.RelayFormatOpenAI,
		&dto.GeneralOpenAIRequest{Model: "gpt-test"}, set, &convmeta.Options{})
	require.NoError(t, err)
	assert.True(t, hasDiagnosticCode(diagnostics, "unsupported_hosted_tool"))
}

// TestNullToolBooleansStayUnset pins that a null boolean member names no
// value: strict stays absent from the Chat tool and external_web_access raises
// no diagnostic.
func TestNullToolBooleansStayUnset(t *testing.T) {
	t.Parallel()

	rawTools, err := kitutil.Marshal([]map[string]any{
		{"type": "function", "name": "test", "strict": nil, "parameters": map[string]any{"type": "object"}},
		{"type": "web_search", "external_web_access": nil},
	})
	require.NoError(t, err)
	_, set, err := ExtractRequest(types.RelayFormatOpenAIResponses, &dto.OpenAIResponsesRequest{Model: "gpt-test", Tools: rawTools})
	require.NoError(t, err)

	require.Len(t, set.Definitions, 2)
	assert.Nil(t, set.Definitions[0].Function.Strict)
	assert.Nil(t, set.Definitions[1].WebSearch.ExternalWebAccess)

	out, diagnostics, err := AttachRequest(types.RelayFormatOpenAI,
		&dto.GeneralOpenAIRequest{Model: "gpt-test"}, set, &convmeta.Options{})
	require.NoError(t, err)
	assert.False(t, hasDiagnosticCode(diagnostics, "unsupported_search_controls"))

	attached, ok := out.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Len(t, attached.Tools, 1)
	function, err := kitutil.Any2Type[map[string]any](attached.Tools[0].Function)
	require.NoError(t, err)
	assert.NotContains(t, function, "strict")
}

// TestFunctionDescriptionIsKeptVerbatim pins that the description reaches the
// target exactly as written.
func TestFunctionDescriptionIsKeptVerbatim(t *testing.T) {
	t.Parallel()

	request := responsesInputRequest(t, `[{"type":"message","role":"user","content":"hi"}]`)
	rawTools, err := kitutil.Marshal([]map[string]any{
		{"type": "function", "name": "test", "description": "  test\n", "parameters": map[string]any{"type": "object"}},
	})
	require.NoError(t, err)
	request.Tools = rawTools

	out, _, err := AttachRequest(types.RelayFormatOpenAI, &dto.GeneralOpenAIRequest{Model: "gpt-test"}, mustExtract(t, request), &convmeta.Options{})
	require.NoError(t, err)
	attached, ok := out.(*dto.GeneralOpenAIRequest)
	require.True(t, ok)
	require.Len(t, attached.Tools, 1)
	function, err := kitutil.Any2Type[map[string]any](attached.Tools[0].Function)
	require.NoError(t, err)
	assert.Equal(t, "  test\n", function["description"])
}
