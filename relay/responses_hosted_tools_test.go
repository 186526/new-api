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
// key, and Antigravity reads an access token, refresh token, project id and
// expiry, so a plain string key fails on either before the request is sent.
func channelKeyFor(channelType int) string {
	switch channelType {
	case constant.ChannelTypeCodex:
		return `{"access_token":"fixture-token","account_id":"fixture-account"}`
	case constant.ChannelTypeAntigravity:
		return `{"access_token":"fixture-token","refresh_token":"fixture-refresh","project_id":"fixture-project","expired":"2099-01-01T00:00:00Z"}`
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
// Without this case a strip that ignored the channel would still pass. OpenAI
// has no billing reader — openai's Init registers azureResponsesToolUsage for
// Azure alone — so its place in the gate rests on responsesSearch: this relay
// posts the same {"type":"web_search"} to the openai provider's /v1/responses
// and reads the web_search_call items back.
func TestOpenAIResponsesUpstreamKeepsItsHostedWebSearch(t *testing.T) {
	const payload = `{"model":"gpt-test","input":"hi","tools":[{"type":"web_search"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

	assert.Contains(t, capture.body, `"web_search"`, "OpenAI serves the hosted tool, so it must survive")
	assert.NotContains(t, diagnosticCodes(info), "unsupported_hosted_tool", "nothing was dropped, so nothing may be reported as dropped")
}

// TestNativeResponsesTreatsCustomAsAKnownToolType pins the second client-run
// tool type. A custom tool carries a free-form string argument instead of a JSON
// schema and comes back as custom_tool_call items; relay/server_search.go:147
// treats it exactly as it treats function. Reporting it as an unrecognised type
// would tell an operator that a tool the relay understands is a departure.
func TestNativeResponsesTreatsCustomAsAKnownToolType(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"custom","name":"shell","description":"run a command","format":{"type":"text"}},{"type":"web_search"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Contains(t, capture.body, `"type":"custom"`, "a client-run tool survives the strip")
	assert.Contains(t, capture.body, `"shell"`)
	assert.NotContains(t, capture.body, `"web_search"`, "the hosted tool beside it still goes")
	assert.Equal(t, []string{"unsupported_hosted_tool"}, diagnosticCodes(info),
		"custom is a known type, so only the hosted removal may be reported")
}

// TestHostedToolExecutorsCoverTheChannelsThatProveIt pins the gate on concrete
// channels, each with the fact that puts it where it is. The gate is not read
// from pkg/toolcatalog: a registration there states that this gateway can proxy
// a search for the channel, not that the channel's own Responses endpoint
// accepts a hosted tool definition. A channel is kept only on a vendor billing
// reader that counts a call the upstream reports running, or on this relay
// sending the same tool definition to that endpoint (see
// responsesHostedToolExecutors for both lists, with file and line).
//
// The strip rows are the channels the registry names as searching, which is
// exactly why they need naming here: Zhipu, Moonshot, Perplexity, Codex and the
// two new-api aggregates are all reached through a side REST search endpoint or
// an unchanged forward, and neither proves anything about the Responses
// endpoint. An expectation written out per channel reddens this test when the
// gate moves, rather than letting a registry edit move it silently.
func TestHostedToolExecutorsCoverTheChannelsThatProveIt(t *testing.T) {
	for _, testCase := range []struct {
		channelType int
		name        string
		executes    bool
	}{
		{constant.ChannelTypeAzure, "Azure registers azureResponsesToolUsage on the Responses mode", true},
		{constant.ChannelTypeDeepSeek, "DeepSeek registers responsesToolUsage on the Responses mode", true},
		{constant.ChannelTypeAli, "Ali registers aliResponsesToolUsage on the Responses mode", true},
		{constant.ChannelTypeXai, "xAI registers xaiResponsesToolUsage on the Responses mode", true},
		{constant.ChannelTypeOpenAI, "OpenAI has no reader but responsesSearch sends the tool to its own endpoint", true},
		{constant.ChannelTypeZhipu_v4, "Zhipu maps search onto the GLM Chat tool, never the Responses endpoint", false},
		{constant.ChannelTypeMoonshot, "Moonshot's /v1/tools/search is a separate endpoint", false},
		{constant.ChannelTypePerplexity, "Perplexity's /search is a separate endpoint", false},
		{constant.ChannelTypeCodex, "Codex's alpha/search is a separate endpoint", false},
		{constant.ChannelTypeNewAPI, "an aggregate over another new-api proves nothing about that peer", false},
		{constant.ChannelTypeSub2API, "Sub2API embeds the new-api adaptor and proves nothing about its peer", false},
		{constant.ChannelTypeBaiduV2, "BaiduV2 rejects the Responses endpoint outright", false},
		{constant.ChannelTypeOllama, "Ollama registers no reader and has no search endpoint", false},
		{constant.ChannelTypeVolcEngine, "VolcEngine registers no reader and has no search endpoint", false},
		{constant.ChannelTypeCustom, "Custom registers no reader and has no search endpoint", false},
		{constant.ChannelTypeAdvancedCustom, "AdvancedCustom registers no reader and has no search endpoint", false},
		{constant.ChannelTypeOpenRouter, "OpenRouter registers no reader and has no search endpoint", false},
		{constant.ChannelCloudflare, "Cloudflare registers no reader and has no search endpoint", false},
		{constant.ChannelTypeMistral, "Mistral rejects the hosted member and is bridged to Chat", false},
		{constant.ChannelTypeXinference, "Xinference is an inference server with no hosted tool", false},
		// These three convert to a Claude or Gemini request, so
		// responsesRequestValue does not match and the strip cannot see them.
		// The gate answers false and the answer is a no-op either way; the rows
		// are here so the table states that, instead of implying a strip.
		{constant.ChannelTypeAnthropic, "Anthropic converts to a Claude Messages request, so the strip is unreachable", false},
		{constant.ChannelTypeGemini, "Gemini converts to a Gemini request, so the strip is unreachable", false},
		{constant.ChannelTypeAntigravity, "Antigravity converts to a Gemini request, so the strip is unreachable", false},
	} {
		assert.Equal(t, testCase.executes, responsesHostedToolExecutors(testCase.channelType),
			"channel %d: %s", testCase.channelType, testCase.name)
	}

	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"web_search"}]}`
	for _, channelType := range []int{constant.ChannelTypeDeepSeek, constant.ChannelTypeAli, constant.ChannelTypeXai, constant.ChannelTypeAzure} {
		capture, _ := runResponsesAttempt(t, channelType, payload)
		assert.Contains(t, capture.body, `"web_search"`, "channel %d executes the tool, so the strip must leave it", channelType)
	}
}

// TestStripCannotReachAChannelThatConvertsAwayFromResponses pins the reason the
// Anthropic, Gemini and Antigravity rows read "not applicable" rather than
// "stripped". Each adaptor converts a Responses request into its own request
// type, so responsesRequestValue finds no OpenAIResponsesRequest and the strip
// returns before reading a tool: the converted value is a Claude or Gemini
// request. The gate answers false and the answer changes nothing on the wire,
// which is why the three are recorded as unreachable rather than as a strip.
func TestStripCannotReachAChannelThatConvertsAwayFromResponses(t *testing.T) {
	const payload = `{"model":"fixture-model","input":"hi","tools":[{"type":"web_search"}]}`
	for _, testCase := range []struct {
		channelType int
		converted   any
	}{
		{constant.ChannelTypeAnthropic, (*dto.ClaudeRequest)(nil)},
		{constant.ChannelTypeGemini, (*dto.GeminiChatRequest)(nil)},
	} {
		t.Run(constant.ChannelTypeNames[testCase.channelType], func(t *testing.T) {
			require.False(t, responsesHostedToolExecutors(testCase.channelType), "the gate names neither channel")

			converted := convertResponsesForTest(t, testCase.channelType, payload)

			require.IsType(t, testCase.converted, converted, "the adaptor answers with its own request type")
			_, reachable := responsesRequestValue(converted)
			assert.False(t, reachable, "the strip finds no Responses request, so it cannot remove a tool")
		})
	}

	// Antigravity takes the same route and one step further:
	// ConvertOpenAIResponsesRequest (relay/channel/antigravity/adaptor.go:105)
	// converts to a Gemini request and then encodes the whole upstream body, so
	// what it hands onward carries no tools field a strip could read.
	t.Run(constant.ChannelTypeNames[constant.ChannelTypeAntigravity], func(t *testing.T) {
		require.False(t, responsesHostedToolExecutors(constant.ChannelTypeAntigravity), "the gate does not name it")

		converted := convertResponsesForTest(t, constant.ChannelTypeAntigravity, payload)

		require.IsType(t, []byte(nil), converted, "the adaptor answers with the encoded upstream body")
		_, reachable := responsesRequestValue(converted)
		assert.False(t, reachable, "the encoded body is not a Responses request, so the strip cannot remove a tool")
	})
}

// convertResponsesForTest runs the channel's own Responses conversion and
// returns the value it produced, so a test asserts on what the strip will see.
func convertResponsesForTest(t *testing.T, channelType int, payload string) any {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "http://127.0.0.1:1")
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(channelType))
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "fixture-model")

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)
	// The channel middleware fills ChannelMeta before any adaptor runs; a
	// conversion that reads the base URL or the key needs it populated.
	info.InitChannelMeta(c)
	apiType, ok := common.ChannelType2APIType(channelType)
	require.True(t, ok, "the channel type maps to an API type")
	converted, err := GetAdaptor(apiType).ConvertOpenAIResponsesRequest(c, info, request)
	require.NoError(t, err, "the conversion itself must succeed")
	return converted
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

// TestMoonshotStripsTheHostedToolOnTheNativeResponsesLane pins the gate where it
// is hardest to see: the adaptor's own test,
// TestResponsesRequestPassesThroughToV1Responses, calls
// ConvertOpenAIResponsesRequest directly and asserts the tool survives, which is
// why a strip keyed on "the bytes were forwarded unchanged" left it on the wire.
// Moonshot's search and fetch live at /v1/tools/search and /v1/tools/fetch,
// which are separate endpoints: they show the gateway can proxy a search for
// Kimi, not that Kimi's /v1/responses accepts a hosted tool definition. Nothing
// in the tree reads a Kimi billing counter for one either, so the definition is
// removed and the removal reported.
func TestMoonshotStripsTheHostedToolOnTheNativeResponsesLane(t *testing.T) {
	const payload = `{"model":"kimi-k3","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}],"stream":false}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMoonshot, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "Moonshot serves Responses natively; a bridge would be a different path")
	assert.Equal(t, "/v1/responses", capture.path, "the body belongs on the native Responses endpoint")
	assert.NotContains(t, capture.body, `"web_search"`, "nothing proves the endpoint accepts the definition, so it must not reach the wire")
	assert.Contains(t, capture.body, `"lookup"`)
	assert.Contains(t, diagnosticCodes(info), "unsupported_hosted_tool", "the drop must be reported, not silent")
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
