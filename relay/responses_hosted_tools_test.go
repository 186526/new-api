package relay

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// responsesUpstreamCapture answers any Responses request with a minimal body
// and keeps the bytes the relay actually wrote, so a test asserts on the wire
// document rather than on an intermediate struct.
type responsesUpstreamCapture struct {
	path string
	body string
}

func (c *responsesUpstreamCapture) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		c.path, c.body = r.URL.Path, string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"resp_1","object":"response","created_at":1,"status":"completed","model":"deepseek-v4-pro","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`)
	}))
}

// channelKeyFor is the key an attempt needs on a channel whose header setup
// parses it. Codex reads its OAuth access token and account id out of a JSON
// key, so a plain string key fails there before the request is even sent.
func channelKeyFor(channelType int) string {
	if channelType == constant.ChannelTypeCodex {
		return `{"access_token":"fixture-token","account_id":"fixture-account"}`
	}
	return "fixture-key"
}

// runResponsesAttempt drives one /v1/responses request through ResponsesHelper
// on the given channel type and returns the captured upstream bytes.
func runResponsesAttempt(t *testing.T, channelType int, payload string) (*responsesUpstreamCapture, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	// The settlement write needs the batch path; a direct database write would
	// fault with no initialised store.
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	capture := &responsesUpstreamCapture{}
	upstream := capture.server(t)
	t.Cleanup(upstream.Close)

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(channelType))
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-v4-pro")

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)

	require.Nil(t, ResponsesHelper(c, info), "the attempt must finish")
	return capture, info
}

// diagnosticCodes lists the codes the attempt reported, so a test names the
// diagnostic it expects instead of indexing a struct.
func diagnosticCodes(info *relaycommon.RelayInfo) []string {
	codes := make([]string, 0, len(info.ConversionDiagnostics()))
	for _, diagnostic := range info.ConversionDiagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	return codes
}

// stripChannel is a channel whose native Responses upstream cannot run a hosted
// tool. Xinference is an inference server for open-weight models that the relay
// reaches through the OpenAI adaptor; nothing in the tree binds it to a hosted
// search or fetch, so a hosted tool definition has no executor behind the
// endpoint and is removed and reported instead.
const stripChannel = constant.ChannelTypeXinference

// TestNativeResponsesUpstreamNeverReceivesAHostedTool pins the production stop
// for the reported 500: a channel that forwards /v1/responses natively sent the
// hosted tool straight through, and the upstream rejected the whole request, so
// every retry exhausted and the relay answered 500. The web_search definition
// must be gone from the wire body while the function tool survives intact.
func TestNativeResponsesUpstreamNeverReceivesAHostedTool(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","description":"d","strict":true,"parameters":{"type":"object","properties":{}}},
		{"type":"web_search"},
		{"type":"function","name":"other","parameters":{"type":"object","properties":{}}}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "the native lane is what this test covers; a bridge would prove nothing")
	assert.NotContains(t, capture.body, `"web_search"`, "the upstream rejected the whole request when it saw this tool")
	assert.Contains(t, capture.body, `"lookup"`)
	assert.Contains(t, capture.body, `"other"`)
	assert.Contains(t, capture.body, `"strict":true`, "a surviving function tool keeps its strict flag")

	var wire struct {
		Tools []map[string]any `json:"tools"`
	}
	require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
	require.Len(t, wire.Tools, 2)
	for _, tool := range wire.Tools {
		assert.Equal(t, "function", tool["type"], "only function tools may reach the upstream")
	}

	var codes []string
	for _, diagnostic := range info.ConversionDiagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "unsupported_hosted_tool", "the drop must be reported, not silent")
}

// TestNativeResponsesStripsEveryHostedTypeTheChatLaneStrips pins P2-1: the two
// lanes read one list. A type the Chat lane removes but the native lane kept
// would reach an upstream through the other path, so every entry the shared
// list names must go. The test iterates the shared list itself, so a type added
// to it is covered here without a second edit, and asserts a representative
// sample so an emptied list cannot pass vacuously.
func TestNativeResponsesStripsEveryHostedTypeTheChatLaneStrips(t *testing.T) {
	hosted := relayconvert.ResponsesHostedToolTypes()
	assert.GreaterOrEqual(t, len(hosted), 14, "the shared list is the one both lanes read")
	for _, toolType := range []string{
		"web_search", "web_search_2025_08_26", "web_fetch_20250910",
		"file_search", "code_interpreter", "image_generation",
		"computer_use", "mcp", "local_shell", "apply_patch",
	} {
		assert.Contains(t, hosted, toolType, "the shared list must still name this hosted type")
	}
	for _, toolType := range hosted {
		t.Run(toolType, func(t *testing.T) {
			payload := `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"` + toolType + `"}]}`

			capture, info := runResponsesAttempt(t, stripChannel, payload)

			assert.NotContains(t, capture.body, `"`+toolType+`"`, "the shared hosted list names this type")
			assert.Contains(t, capture.body, `"lookup"`)

			var codes []string
			for _, diagnostic := range info.ConversionDiagnostics() {
				codes = append(codes, diagnostic.Code)
			}
			assert.Contains(t, codes, "unsupported_hosted_tool")
		})
	}
}

// TestNativeResponsesOnlyStripsKnownHostedTypes pins the boundary of the strip.
// A compatible upstream may execute a tool this relay does not know (the
// reported conformance run accepted the client's namespace tools), so an
// unrecognised type stays in the body; only a type the relay already knows to be
// hosted is removed, and the departure is reported so an operator sees it.
func TestNativeResponsesOnlyStripsKnownHostedTypes(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},
		{"type":"web_search"},
		{"type":"frobnicate"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Contains(t, capture.body, `"frobnicate"`, "an unknown type is left for the upstream to judge")
	assert.NotContains(t, capture.body, `"web_search"`)

	var codes []string
	for _, diagnostic := range info.ConversionDiagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "unknown_tool_type_kept", "keeping an unrecognised type is a deliberate departure and must be reported")
}

// TestNativeResponsesDiagnosticsNameTheOriginalToolIndex pins the path of both
// diagnostics: each one addresses a tool by the index the client wrote it at.
// A kept tool is reported from the filtered slice, so a stripped tool ahead of
// it must not shift its index — with one hosted tool removed, the third tool
// stays tools[2] and only the hosted one answers to tools[1].
func TestNativeResponsesDiagnosticsNameTheOriginalToolIndex(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},
		{"type":"web_search"},
		{"type":"frobnicate"}]}`

	_, info := runResponsesAttempt(t, stripChannel, payload)

	paths := make(map[string]string, len(info.ConversionDiagnostics()))
	for _, diagnostic := range info.ConversionDiagnostics() {
		paths[diagnostic.Code] = diagnostic.Path
	}
	assert.Equal(t, "tools[1]", paths["unsupported_hosted_tool"], "web_search is the second tool the client sent")
	assert.Equal(t, "tools[2]", paths["unknown_tool_type_kept"], "frobnicate keeps its original index after web_search is removed")
}

// TestNativeResponsesKeepsTheClientsToolBytes pins the byte invariant: a tool
// the strip keeps must reach the upstream byte for byte as the client wrote it.
// A decode into map[string]any would sort the schema's property names and route
// the integer through float64, which rounds it; both break the invariant
// relaykit/dto/openai_request.go:438-440 states.
func TestNativeResponsesKeepsTheClientsToolBytes(t *testing.T) {
	const clientTool = `{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"zeta":{"type":"integer","maximum":9007199254740993},"alpha":{"type":"string"}}}}`
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{` + `"type":"function","name":"lookup","parameters":{"type":"object","properties":{"zeta":{"type":"integer","maximum":9007199254740993},"alpha":{"type":"string"}}}},{"type":"web_search"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	assert.Contains(t, capture.body, clientTool, "the surviving tool must reach the upstream unchanged")
	t.Logf("client tool: %s", clientTool)
	t.Logf("wire body:   %s", capture.body)

	// Spell the two failures out, so a regression names the cause.
	assert.Contains(t, capture.body, `9007199254740993`, "the integer must not be rounded through float64")
	assert.Less(t, strings.Index(capture.body, `"zeta"`), strings.Index(capture.body, `"alpha"`), "the client's property order must survive")
}

// TestOpenAIResponsesUpstreamKeepsItsHostedWebSearch pins the other side: OpenAI
// executes the hosted search itself, so the same request must keep the tool.
// Without this case a strip that ignored the channel would still pass.
func TestOpenAIResponsesUpstreamKeepsItsHostedWebSearch(t *testing.T) {
	const payload = `{"model":"gpt-test","input":"hi","tools":[{"type":"web_search"}]}`

	capture, _ := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

	assert.Contains(t, capture.body, `"web_search"`, "OpenAI serves the hosted tool, so it must survive")
}

// TestHostedToolExecutorsCoverTheChannelsThatProveIt pins the channel gate on
// concrete channels rather than replaying the registry's own answer. The truth
// is pkg/toolcatalog: a channel that appears there with a search contract or a
// managed search accepts the hosted tool, and a channel the registry does not
// list does not. Each expectation is written out, so a registry edit that
// changes who searches reddens this test instead of silently moving the gate.
func TestHostedToolExecutorsCoverTheChannelsThatProveIt(t *testing.T) {
	for _, testCase := range []struct {
		channelType int
		name        string
		runsSearch  bool
	}{
		{constant.ChannelTypeOpenAI, "OpenAI serves hosted search under the Responses dialect", true},
		{constant.ChannelTypeAzure, "Azure registers a hosted search provider", true},
		{constant.ChannelTypeAnthropic, "Claude runs web_search through its own Messages tools", true},
		{constant.ChannelTypeGemini, "Gemini runs googleSearch in its own protocol", true},
		{constant.ChannelTypeAli, "Ali registers a hosted search provider", true},
		{constant.ChannelTypeBaiduV2, "BaiduV2 manages search", true},
		{constant.ChannelTypeZhipu_v4, "Zhipu manages search and fetch", true},
		{constant.ChannelTypeMoonshot, "Moonshot manages search and fetch", true},
		{constant.ChannelTypePerplexity, "Perplexity manages search", true},
		{constant.ChannelTypeDeepSeek, "DeepSeek serves the tools/search contract", true},
		{constant.ChannelTypeXai, "xAI registers a hosted search provider", true},
		{constant.ChannelTypeCodex, "Codex serves the alpha/search contract", true},
		{constant.ChannelTypeNewAPI, "NewAPI shares the DeepSeek search contract", true},
		{constant.ChannelTypeSub2API, "Sub2API shares the DeepSeek search contract", true},
		{constant.ChannelTypeAntigravity, "Antigravity manages search through a fixed model", true},
		{constant.ChannelTypeOllama, "Ollama is not registered as a searching channel", false},
		{constant.ChannelTypeCustom, "Custom is not registered as a searching channel", false},
		{constant.ChannelTypeOpenRouter, "OpenRouter is not registered as a searching channel", false},
		{constant.ChannelCloudflare, "Cloudflare is not registered as a searching channel", false},
		{constant.ChannelTypeMistral, "Mistral is not registered as a searching channel", false},
		{constant.ChannelTypeVolcEngine, "VolcEngine is not registered as a searching channel", false},
		{constant.ChannelTypeXinference, "Xinference is not registered as a searching channel", false},
	} {
		assert.Equal(t, testCase.runsSearch, responsesHostedToolExecutors(testCase.channelType),
			"channel %d: %s", testCase.channelType, testCase.name)
	}

	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"web_search"}]}`
	for _, channelType := range []int{constant.ChannelTypeDeepSeek, constant.ChannelTypeAli, constant.ChannelTypeXai, constant.ChannelTypeCodex} {
		capture, _ := runResponsesAttempt(t, channelType, payload)
		assert.Contains(t, capture.body, `"web_search"`, "channel %d executes the tool, so the strip must leave it", channelType)
	}
}

// TestNativeResponsesDropsControlsLeftWithoutTools pins P2: once every tool is
// stripped, tool_choice and parallel_tool_calls have nothing to refer to, and
// upstreams reject either control in a request without tools.
func TestNativeResponsesDropsControlsLeftWithoutTools(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"web_search"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"web_search"`)
	assert.NotContains(t, capture.body, `"parallel_tool_calls"`, "the upstream rejects this control without tools")
	assert.NotContains(t, capture.body, `"tool_choice"`, "the upstream rejects this control without tools")
}

// TestNativeResponsesDropsToolChoiceNamingAStrippedType pins P2-2: a hosted
// tool_choice carries only a type, never a name, so matching on name alone left
// it pointing at a tool the strip had already removed.
func TestNativeResponsesDropsToolChoiceNamingAStrippedType(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tool_choice":{"type":"web_search"},"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"web_search"`, "the tool and the choice naming its type both go")
	assert.Contains(t, capture.body, `"lookup"`, "the surviving function tool stays")

	var wire struct {
		ToolChoice any `json:"tool_choice"`
	}
	require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
	assert.Nil(t, wire.ToolChoice, "a tool_choice naming a removed tool must not reach the upstream")
}

// TestNativeResponsesKeepsControlsWhenAnUnnamedToolSurvives pins the counter
// the cleanup reads: a surviving tool this layer passes through has no name,
// yet it is still a tool upstream, so tool_choice and parallel_tool_calls keep
// their referent. Only a request with no tool at all loses them.
func TestNativeResponsesKeepsControlsWhenAnUnnamedToolSurvives(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"web_search"},{"type":"namespace"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"web_search"`, "the hosted type is stripped")
	assert.Contains(t, capture.body, `"namespace"`, "an unnamed tool type survives")
	assert.Contains(t, capture.body, `"parallel_tool_calls"`, "a tool survives, so the control keeps its referent")
	assert.Contains(t, capture.body, `"tool_choice"`, "a tool survives, so the control keeps its referent")

	var codes []string
	for _, diagnostic := range info.ConversionDiagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "unsupported_hosted_tool")
	assert.Contains(t, codes, "unknown_tool_type_kept")
}

// TestNativeResponsesAllToolsStrippedLeavesNoToolsMember pins P2-4: when every
// tool goes, the member itself must go rather than arriving as an empty array,
// which an upstream can reject.
func TestNativeResponsesAllToolsStrippedLeavesNoToolsMember(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"web_search"},{"type":"mcp"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	var wire map[string]any
	require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
	_, present := wire["tools"]
	assert.False(t, present, "an all-stripped request must carry no tools member")
}

// TestMoonshotKeepsTheHostedToolThroughPrepareResponsesRequest pins P1-2 on the
// real entry: the adaptor's own test calls ConvertOpenAIResponsesRequest
// directly, which is why the strip could remove the tool without reddening it.
// Kimi's /v1/responses serves the hosted tool itself, so the definition the
// client wrote must reach the wire on that path.
func TestMoonshotKeepsTheHostedToolThroughPrepareResponsesRequest(t *testing.T) {
	const payload = `{"model":"kimi-k3","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}],"stream":false}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMoonshot, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "Moonshot serves Responses natively; a bridge would be a different path")
	assert.Equal(t, "/v1/responses", capture.path, "the body belongs on the native Responses endpoint")
	assert.Contains(t, capture.body, `{"type":"web_search"}`, "the upstream runs the hosted tool, so it must reach the wire")
	assert.Contains(t, capture.body, `"lookup"`)
	assert.NotContains(t, diagnosticCodes(info), "unsupported_hosted_tool", "nothing was dropped, so nothing may be reported as dropped")
}

// TestMistralBridgeOmitsTheWebSearchOptionsItRejects is the reported failure:
// a Responses request on a Mistral channel is bridged to a chat body, and the
// conversion wrote web_search_options:{} into it. Mistral answers 422 "Extra
// inputs are not permitted" to any member it does not declare, which the relay
// turned into a 500 after every retry. The channel's own web-search encoder now
// reports the omission, so no such member is written and the loss is recorded.
func TestMistralBridgeOmitsTheWebSearchOptionsItRejects(t *testing.T) {
	const payload = `{"model":"mistral-large-latest","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMistral, payload)

	require.NotEmpty(t, info.ProtocolBridgeApplied, "a Mistral channel is bridged to chat; that is the path the report failed on")
	assert.NotContains(t, capture.body, `"web_search_options"`, "Mistral rejects this member with 422, which the relay reports as a 500")
	assert.Contains(t, capture.body, `"lookup"`, "the function tool is untouched")
	assert.Contains(t, diagnosticCodes(info), "hosted_web_search_omitted", "the omission must be reported, not silent")
	t.Logf("wire body: %s", capture.body)
}

// TestNativeResponsesReportsAnUnknownTypeEvenWithoutAHostedOne pins P2-1: the
// strip returned before its unknown-type loop whenever nothing was stripped, so
// a request of one unrecognised tool was kept with no diagnostic at all. The
// departure from the mission text is deliberate, and an operator can only see
// it if it is reported on its own.
func TestNativeResponsesReportsAnUnknownTypeEvenWithoutAHostedOne(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"frobnicate"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Contains(t, capture.body, `"frobnicate"`, "an unknown type is left for the upstream to judge")
	assert.Contains(t, diagnosticCodes(info), "unknown_tool_type_kept", "keeping it is a deliberate departure and must be reported even alone")
}

// TestNativeResponsesKeepsStrictAndDescriptionVerbatim pins P2-2 on the native
// lane: a function tool's strict flag and description have no bearer here other
// than the bytes the client wrote, because the strip splices survivors as raw
// JSON. The bridged lane's strict handling is relaykit's and is pinned there.
func TestNativeResponsesKeepsStrictAndDescriptionVerbatim(t *testing.T) {
	const functionTool = `{"type":"function","name":"lookup","description":"look up a record","strict":true,"parameters":{"type":"object","properties":{}}}`
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[` + functionTool + `,{"type":"web_search"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "this test covers the native lane only")
	assert.Contains(t, capture.body, functionTool, "the surviving tool must reach the upstream exactly as written")
	assert.Contains(t, capture.body, `"strict":true`)
	assert.Contains(t, capture.body, `"description":"look up a record"`)
}

// TestNativeResponsesCapturedBodyForTheRecord prints the wire bodies these
// tests assert on, so a reviewer reads the real bytes instead of a struct shape.
func TestNativeResponsesCapturedBodyForTheRecord(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"function","name":"lookup","description":"d","strict":true,"parameters":{"type":"object","properties":{}}},{"type":"web_search"},{"type":"frobnicate"}]}`
	capture, _ := runResponsesAttempt(t, stripChannel, payload)
	t.Logf("wire body: %s", capture.body)

	const keepsControls = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"web_search"},{"type":"namespace"}]}`
	capture, _ = runResponsesAttempt(t, stripChannel, keepsControls)
	t.Logf("wire body with an unnamed tool: %s", capture.body)

	const schema = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"zeta":{"type":"integer","maximum":9007199254740993},"alpha":{"type":"string"}}}},{"type":"web_search"}]}`
	capture, _ = runResponsesAttempt(t, stripChannel, schema)
	t.Logf("wire body with a schema: %s", capture.body)
}
