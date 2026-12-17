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
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// responsesUpstreamReply is the Responses document a capture answers with unless
// its attempt names another one: the lane under test may speak a vendor format
// instead (a Messages or generateContent document), and the capture has to
// answer in the protocol the adaptor's reader expects.
const responsesUpstreamReply = `{"id":"resp_1","object":"response","created_at":1,"status":"completed","model":"deepseek-v4-pro","output":[],"usage":{"input_tokens":1,"output_tokens":1,"total_tokens":2}}`

// responsesUpstreamCapture answers any request with one document and keeps the
// bytes the relay actually wrote, so a test asserts on the wire document rather
// than on an intermediate struct.
type responsesUpstreamCapture struct {
	path  string
	body  string
	reply string
}

func (c *responsesUpstreamCapture) server(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(c.handler(t))
}

func (c *responsesUpstreamCapture) tlsServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewTLSServer(c.handler(t))
}

func (c *responsesUpstreamCapture) handler(t *testing.T) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		c.path, c.body = r.URL.Path, string(body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		reply := c.reply
		if reply == "" {
			reply = responsesUpstreamReply
		}
		_, _ = io.WriteString(w, reply)
	}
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

// responsesAttempt is one driven /v1/responses request. A lane whose converter
// writes a vendor protocol answers in that protocol, so the answer and the
// transport are properties of the attempt rather than of the capture: a set
// reply is what the adaptor's reader parses, and an HTTPS transport is what an
// adaptor that refuses a plain base URL needs.
type responsesAttempt struct {
	channelType int
	// upstreamModel is the model the channel is asked for, which the bridge's
	// per-model dispatch reads (Vertex, Aws).
	upstreamModel string
	payload       string
	reply         string
	tls           bool
	key           string
	// prepare fills the channel settings an adaptor reads, such as a Vertex API
	// key or an Aws Mantle endpoint.
	prepare func(*gin.Context)
}

// runResponsesAttempt drives one /v1/responses request through ResponsesHelper
// and returns the captured upstream bytes.
func runResponsesAttempt(t *testing.T, channelType int, payload string) (*responsesUpstreamCapture, *relaycommon.RelayInfo) {
	t.Helper()
	return runResponsesAttemptOn(t, responsesAttempt{
		channelType:   channelType,
		upstreamModel: "deepseek-v4-pro",
		payload:       payload,
	})
}

func runResponsesAttemptOn(t *testing.T, attempt responsesAttempt) (*responsesUpstreamCapture, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	service.InitHttpClient()
	// The settlement write needs the batch path; a direct database write would
	// fault with no initialised store.
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	capture := &responsesUpstreamCapture{reply: attempt.reply}
	var upstream *httptest.Server
	if attempt.tls {
		upstream = capture.tlsServer(t)
	} else {
		upstream = capture.server(t)
	}
	t.Cleanup(upstream.Close)

	key := attempt.key
	if key == "" {
		key = channelKeyFor(attempt.channelType)
	}
	upstreamModel := attempt.upstreamModel
	if upstreamModel == "" {
		upstreamModel = "deepseek-v4-pro"
	}

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(attempt.payload))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, attempt.channelType)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyOriginalModel, upstreamModel)
	if attempt.prepare != nil {
		attempt.prepare(c)
	}

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(attempt.payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)

	require.Nil(t, ResponsesHelper(c, info), "the attempt must finish")
	return capture, info
}

// diagnosticCodes lists the codes the attempt reported, so a test names the
// diagnostic it expects instead of indexing a struct.
func diagnosticCodes(info *relaycommon.RelayInfo) []string {
	return diagnosticCodesOf(info.ConversionDiagnostics())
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
		{"type":"file_search"},
		{"type":"function","name":"other","parameters":{"type":"object","properties":{}}}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "the native lane is what this test covers; a bridge would prove nothing")
	assert.NotContains(t, capture.body, `"file_search"`, "the upstream rejected the whole request when it saw this tool")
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
	assert.GreaterOrEqual(t, len(hosted), 12, "the shared list is the one both lanes read")
	for _, toolType := range []string{
		"web_search", "web_search_2025_08_26",
		"file_search", "code_interpreter", "image_generation",
		"computer_use", "mcp", "local_shell", "apply_patch",
	} {
		assert.Contains(t, hosted, toolType, "the shared list must still name this hosted type")
	}
	for _, toolType := range []string{"web_fetch", "web_fetch_20250910"} {
		assert.NotContains(t, hosted, toolType, "these are Anthropic tool names, not OpenAI Responses types")
	}
	// A hosted search is taken over by the search loop on this channel, which
	// strips it and offers a function tool of its own; the strip this test covers
	// is the one every other hosted type still reaches, and the loop's own path is
	// pinned in relay/server_search_responses_test.go.
	for _, toolType := range hosted {
		if isHostedSearch(toolType) || isHostedFetch(toolType) {
			continue
		}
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

// TestNativeResponsesOnlyStripsKnownHostedTypes pins the four-bucket boundary.
// A type on the hosted vocabulary is removed as unsupported_hosted_tool; a type
// off it has no rule in this relay and is removed as unsupported_tool_type.
// Neither may reach the wire: an upstream that answers an unrecognised
// tools[].type with an error would fail the whole request, and this relay has
// nothing it could do with such a tool anyway.
func TestNativeResponsesOnlyStripsKnownHostedTypes(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},
		{"type":"file_search"},
		{"type":"frobnicate"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"frobnicate"`, "a type with no rule here is omitted rather than forwarded")
	assert.NotContains(t, capture.body, `"file_search"`)
	assert.Contains(t, capture.body, `"lookup"`)

	var codes []string
	paths := make(map[string]string, len(info.ConversionDiagnostics()))
	for _, diagnostic := range info.ConversionDiagnostics() {
		codes = append(codes, diagnostic.Code)
		paths[diagnostic.Code] = diagnostic.Path
	}
	assert.Contains(t, codes, "unsupported_tool_type", "the omission must be reported, not silent")
	assert.Equal(t, "tools[2]", paths["unsupported_tool_type"], "frobnicate is the one this bucket applies to")
	assert.Equal(t, "tools[1]", paths["unsupported_hosted_tool"], "file_search is the hosted type")
}

// TestNativeResponsesDiagnosticsNameTheOriginalToolIndex pins the path of both
// diagnostics: each one addresses a tool by the index the client wrote it at.
// A stripped tool ahead of another must not shift the index — with the hosted
// tool at tools[1] removed, the unrecognised tool after it stays tools[2].
func TestNativeResponsesDiagnosticsNameTheOriginalToolIndex(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},
		{"type":"file_search"},
		{"type":"frobnicate"}]}`

	_, info := runResponsesAttempt(t, stripChannel, payload)

	paths := make(map[string]string, len(info.ConversionDiagnostics()))
	for _, diagnostic := range info.ConversionDiagnostics() {
		paths[diagnostic.Code] = diagnostic.Path
	}
	assert.Equal(t, "tools[1]", paths["unsupported_hosted_tool"], "file_search is the second tool the client sent")
	assert.Equal(t, "tools[2]", paths["unsupported_tool_type"], "frobnicate keeps its original index after file_search is removed")
}

// TestNativeResponsesKeepsTheClientsToolBytes pins the byte invariant: a tool
// the strip keeps must reach the upstream byte for byte as the client wrote it.
// A decode into map[string]any would sort the schema's property names and route
// the integer through float64, which rounds it; both break the invariant
// relaykit/dto/openai_request_tool.go:34-35 states.
func TestNativeResponsesKeepsTheClientsToolBytes(t *testing.T) {
	const clientTool = `{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"zeta":{"type":"integer","maximum":9007199254740993},"alpha":{"type":"string"}}}}`
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{` + `"type":"function","name":"lookup","parameters":{"type":"object","properties":{"zeta":{"type":"integer","maximum":9007199254740993},"alpha":{"type":"string"}}}},{"type":"file_search"}]}`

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
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"custom","name":"shell","description":"run a command","format":{"type":"text"}},{"type":"file_search"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Contains(t, capture.body, `"type":"custom"`, "a client-run tool survives the strip")
	assert.Contains(t, capture.body, `"shell"`)
	assert.NotContains(t, capture.body, `"file_search"`, "the hosted tool beside it still goes")
	assert.Equal(t, []string{"unsupported_hosted_tool"}, diagnosticCodes(info),
		"custom is a known type, so only the hosted removal may be reported")
}

// hostedToolExpectation is one row of the channel table below. evidence names
// which accepted kind of proof put the channel there, so a reviewer checks the
// citation rather than the code: a readerBilling row points at the Init line that
// registers a vendor billing reader, a vendorDoc row at the vendor document that
// states the endpoint runs the tool. testCaseWithoutEvidence is the absence of
// both, and the strip follows.
type hostedToolExpectation struct {
	channelType int
	evidence    string
	// executes is the hosted vocabulary the row expects the channel to run, and
	// it is written here rather than read from the production table: a test that
	// took its expectation from the code would agree with a wrong row.
	executes []string
}

const (
	readerBilling           = "vendor billing reader"
	vendorDoc               = "vendor documentation"
	testCaseWithoutEvidence = "no positive evidence"
)

// TestHostedToolTableCoversTheChannelsThatProveIt pins the channel table against
// an expectation written out here, one row per channel, so a wrong row reddens
// this test instead of agreeing with itself. Each retained row states which kind
// of positive evidence it rests on and where to check it; each stripped row
// states that neither kind exists.
//
// A retained row is compared for equality, not containment: the production set
// must be exactly the list the row writes, so adding a type to the production
// table reddens this test until the row is edited too. A containment check would
// pass on any superset, which is how an over-declared set goes unnoticed.
//
// Three rows are outside the strip rather than stripped and say so: Anthropic,
// Gemini and Antigravity convert a Responses request into their own request type,
// so responsesRequestValue finds nothing and the strip returns before reading a
// tool. Each of those lanes writes the vendor's own hosted tool instead, which is
// what TestConvertingLanesKeepTheVendorHostedSearch pins; the strip's blindness
// here is the mechanism TestStripCannotReachAChannelThatConvertsAwayFromResponses
// covers.
func TestHostedToolTableCoversTheChannelsThatProveIt(t *testing.T) {
	webSearch := []string{"web_search"}
	// openAIDialect is the subset of the published OpenAI Tool union this relay
	// declares, minus the client-run function and custom. The union's remaining
	// three members — clock, programmatic_tool_calling and video_read — are left
	// out because nothing here runs them. It is written here rather than read
	// from the production helper, so the helper and this list are two
	// independent statements of the same set.
	openAIDialect := []string{
		"web_search",
		"web_search_2025_08_26",
		"web_search_preview",
		"web_search_preview_2025_03_11",
		"file_search",
		"code_interpreter",
		"image_generation",
		"mcp",
		"computer",
		"computer_use_preview",
		"local_shell",
		"apply_patch",
		"shell",
		"tool_search",
		"namespace",
	}
	for _, testCase := range []hostedToolExpectation{
		{constant.ChannelTypeAzure, readerBilling + ": relay/channel/openai/adaptor.go:101 registers azureResponsesToolUsage", openAIDialect},
		{constant.ChannelTypeDeepSeek, readerBilling + ": relay/channel/deepseek/adaptor.go:72 registers responsesToolUsage, which counts a web_search_call", webSearch},
		{constant.ChannelTypeAli, readerBilling + ": relay/channel/ali/adaptor.go:97 registers aliResponsesToolUsage", webSearch},
		{constant.ChannelTypeXai, readerBilling + ": relay/channel/xai/adaptor.go:51 registers xaiResponsesToolUsage", webSearch},
		{constant.ChannelTypeOpenAI, vendorDoc + ": platform.openai.com Tool union, and service/websearch/hosted_tools.go:21 sends web_search to it", openAIDialect},
		{constant.ChannelTypeMoonshot, vendorDoc + ": platform.kimi.ai/docs/api/responses lists web_search and namespace as server-run; relay/channel/moonshot/adaptor.go:119 forwards to that endpoint", []string{"web_search", "namespace"}},
		{constant.ChannelTypeZhipu_v4, vendorDoc + ": docs.bigmodel.cn Response API lists web_search and namespace as server-run; relay/channel/zhipu_4v/adaptor.go:85 builds that endpoint", []string{"web_search", "namespace"}},
		{constant.ChannelTypeCodex, vendorDoc + ": the endpoint OpenAI's own Codex client talks to (relay/channel/codex/adaptor.go:184); its ToolSpec vocabulary is web_search, namespace and tool_search (codex-rs/tools/src/tool_spec.rs:21-55), serialised whole by core/src/client.rs:1414", []string{
			"web_search",
			"namespace",
			"tool_search",
		}},
		{constant.ChannelTypePerplexity, testCaseWithoutEvidence + ": /search is a side REST endpoint", nil},
		{constant.ChannelTypeNewAPI, testCaseWithoutEvidence + ": an aggregate over another new-api leaves the peer to decide", nil},
		{constant.ChannelTypeSub2API, testCaseWithoutEvidence + ": Sub2API embeds the new-api adaptor and leaves the peer to decide", nil},
		{constant.ChannelTypeBaiduV2, testCaseWithoutEvidence + ": the Responses endpoint is refused outright", nil},
		{constant.ChannelTypeOllama, testCaseWithoutEvidence + ": no reader and no search endpoint", nil},
		{constant.ChannelTypeVolcEngine, testCaseWithoutEvidence + ": no reader and no search endpoint", nil},
		{constant.ChannelTypeCustom, testCaseWithoutEvidence + ": no reader and no search endpoint", nil},
		{constant.ChannelTypeAdvancedCustom, testCaseWithoutEvidence + ": no reader and no search endpoint", nil},
		{constant.ChannelTypeOpenRouter, testCaseWithoutEvidence + ": no reader and no search endpoint", nil},
		{constant.ChannelCloudflare, testCaseWithoutEvidence + ": no reader and no search endpoint", nil},
		{constant.ChannelTypeMistral, testCaseWithoutEvidence + ": the hosted member is rejected and the lane is bridged to Chat", nil},
		{constant.ChannelTypeXinference, testCaseWithoutEvidence + ": an inference server with no hosted tool", nil},
		{constant.ChannelTypeAnthropic, "converts to a Claude request, so the strip never reads a tool; the endpoint runs the search itself (vendorDoc: the Messages hosted search tool, written by the encoder at relaykit/relayconvert/internal/toolconv/encode_claude.go:55)", nil},
		{constant.ChannelTypeGemini, "converts to a Gemini request, so the strip never reads a tool; the endpoint runs the search itself (vendorDoc: googleSearch grounding, written by encode_gemini.go:107)", nil},
		{constant.ChannelTypeAntigravity, "encodes the upstream body, so the strip never reads a tool; the encoded Gemini request carries googleSearch likewise", nil},
	} {
		t.Run(constant.ChannelTypeNames[testCase.channelType], func(t *testing.T) {
			actual := make([]string, 0, len(testCase.executes))
			for toolType := range responsesHostedToolsFor(testCase.channelType) {
				actual = append(actual, toolType)
			}
			expected := testCase.executes
			if expected == nil {
				expected = []string{}
			}
			assert.ElementsMatch(t, expected, actual,
				"channel %d runs exactly this set: %s", testCase.channelType, testCase.evidence)
		})
	}
}

// TestHostedUnionMembersAreClassifiedNotUnknown pins the OpenAI Tool union
// members that the Chat lane's hosted list does not carry. computer, shell and
// tool_search are hosted types; namespace is not, because it groups the client's
// own functions instead of running on the provider. On OpenAI all four must
// reach the wire and be reported as nothing at all, since OpenAI parses the
// container. On xAI, whose reference lists functions and web search alone and
// answers an unrecognised tools[].type with 400, the three hosted types must be
// stripped rather than forwarded as unknown ones, and a namespace must be
// dissolved into the functions it groups
// (TestNativeResponsesFlattensCodexNamespaceTools).
//
// A retained channel never claims the upstream refused the tool. xAI declares
// web search, so the removal of computer is this relay not forwarding it, and the
// message says exactly that, together with the set the channel does declare.
func TestHostedUnionMembersAreClassifiedNotUnknown(t *testing.T) {
	for _, toolType := range []string{
		responsesToolTypeComputer,
		responsesToolTypeShell,
		responsesToolTypeToolSearch,
	} {
		t.Run("OpenAI/"+toolType, func(t *testing.T) {
			payload := `{"model":"gpt-test","input":"hi","tools":[{"type":"` + toolType + `"}]}`

			capture, info := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

			assert.Contains(t, capture.body, `"type":"`+toolType+`"`, "OpenAI lists this member of its Tool union")
			assert.Empty(t, diagnosticCodes(info), "a declared hosted type is neither removed nor unknown")
		})

		t.Run("xAI/"+toolType, func(t *testing.T) {
			payload := `{"model":"grok-test","input":"hi","tools":[{"type":"web_search"},{"type":"` + toolType + `"}]}`

			capture, info := runResponsesAttempt(t, constant.ChannelTypeXai, payload)

			assert.Contains(t, capture.body, `"web_search"`, "xAI documents web search")
			assert.NotContains(t, capture.body, `"type":"`+toolType+`"`, "xAI documents functions and web search alone")
			assert.Equal(t, []string{"unsupported_hosted_tool"}, diagnosticCodes(info),
				"a union member is a hosted type, so its removal is reported as such and not as an unknown one")
			assert.Equal(t,
				`this relay does not forward the hosted tool "`+toolType+`" on this channel; the channel's declared set is {web_search}`,
				info.ConversionDiagnostics()[0].Message,
				"xAI declares web search but nothing rejects the other types, so the message reports what this relay did, not a refusal")
		})
	}

	t.Run("OpenAI/"+responsesToolTypeNamespace, func(t *testing.T) {
		payload := `{"model":"gpt-test","input":"hi","tools":[{"type":"namespace","name":"repo","tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{}}}]}]}`

		capture, info := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

		assert.Contains(t, capture.body, `"type":"namespace"`, "OpenAI parses the container, so it reaches the wire as the client wrote it")
		assert.Contains(t, capture.body, `"name":"repo"`)
		assert.Empty(t, diagnosticCodes(info), "a container the endpoint parses is neither removed nor rewritten")
	})
}

// TestNativeResponsesFlattensCodexNamespaceTools is the reported failure, on
// the three channels it named. A Codex CLI request groups the client's own
// functions in a namespace container. xAI, Ali and DeepSeek serve /v1/responses
// without a documented namespace entry, and the strip used to treat the
// container as a hosted tool and remove the whole block — so the client's entire
// toolset vanished while the upstream reported nothing, and the tool_choice that
// pointed at one of those functions was cleared with it.
//
// The members are the client's own functions, so they must reach the wire under
// the flattened names relaykit gives them on the bridged lane, the container
// itself must be gone, and both facts must be reported.
func TestNativeResponsesFlattensCodexNamespaceTools(t *testing.T) {
	const payload = `{"model":"fixture-model","input":"hi","tool_choice":{"type":"function","name":"read","namespace":"repo"},"tools":[
		{"type":"namespace","name":"repo","description":"Repository tools","tools":[
			{"type":"function","name":"read","description":"read a file","parameters":{"type":"object","properties":{}}},
			{"type":"custom","name":"exec","format":{"type":"text"}}]},
		{"type":"function","name":"search","parameters":{"type":"object","properties":{}}}]}`

	for _, channelType := range []int{constant.ChannelTypeXai, constant.ChannelTypeAli, constant.ChannelTypeDeepSeek} {
		t.Run(constant.ChannelTypeNames[channelType], func(t *testing.T) {
			capture, info := runResponsesAttempt(t, channelType, payload)

			assert.NotContains(t, capture.body, `"type":"namespace"`, "the container is not a tools[] entry this endpoint is documented to parse")
			assert.Contains(t, capture.body, `"name":"repo__read"`, "the grouped function must reach the wire under its flattened name")
			assert.Contains(t, capture.body, `"name":"repo__exec"`, "a grouped custom tool travels the same way")
			assert.Contains(t, capture.body, `"read a file"`, "the member keeps its own definition")
			assert.Contains(t, capture.body, `"name":"search"`, "an ungrouped function is untouched")

			codes := diagnosticCodes(info)
			assert.Contains(t, codes, "tool_namespace_flattened", "the rename must be reported, not silent")
			assert.NotContains(t, codes, "namespaced_tool_dropped", "every member survived, so nothing may be reported as dropped")

			var wire struct {
				Tools      []map[string]any `json:"tools"`
				ToolChoice map[string]any   `json:"tool_choice"`
			}
			require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
			require.Len(t, wire.Tools, 3, "two hoisted members and the ungrouped function")
			assert.Equal(t, "repo__read", wire.ToolChoice["name"],
				"the choice named a member, so it must be pointed at the name that member now travels under")
			assert.NotContains(t, wire.ToolChoice, "namespace",
				"the container is gone, so the choice cannot still name it")
		})
	}
}

// TestNativeResponsesFlattensEvenWhereTheAdaptorAnswersByValue pins the wire
// result on the channels whose adaptor returns the request by value rather than
// by pointer (relay/channel/ali/adaptor.go:209,
// relay/channel/deepseek/adaptor.go:225, relay/channel/moonshot/adaptor.go:119):
// the dissolved member list reaches the upstream because the strip returns the
// request it rewrote. A default-namespace container renames nothing, so the
// diagnostic below reports the container rather than a rename, and the wire
// assertions are what prove the flatten landed.
func TestNativeResponsesFlattensEvenWhereTheAdaptorAnswersByValue(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"namespace","name":"functions","tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{}}}]}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeDeepSeek, payload)

	assert.NotContains(t, capture.body, `"type":"namespace"`, "the container must not reach an endpoint that does not parse it")
	assert.Contains(t, capture.body, `"name":"read"`, "a member of the default namespace keeps its own name")
	assert.Contains(t, diagnosticCodes(info), "tool_namespace_flattened", "the dissolved container is reported, so the operator sees what happened to it")
}

// TestNativeResponsesKeepsACodexNamespaceOnAChannelThatParsesIt pins the other
// side of the same rule. Moonshot's reference lists namespace, so the container
// is forwarded exactly as the client wrote it: a flatten that ignored the
// channel would still pass the test above.
func TestNativeResponsesKeepsACodexNamespaceOnAChannelThatParsesIt(t *testing.T) {
	const payload = `{"model":"kimi-k3","input":"hi","tools":[{"type":"namespace","name":"repo","tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{}}}]}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMoonshot, payload)

	assert.Contains(t, capture.body, `"type":"namespace"`)
	assert.Contains(t, capture.body, `"name":"repo"`)
	assert.NotContains(t, capture.body, `"repo__read"`, "a channel that parses the container reads the member under its own name")
	assert.Empty(t, diagnosticCodes(info), "nothing was removed and nothing was renamed, so nothing may be reported")
}

// TestNativeResponsesReportsANamespaceMemberItCouldNotHoist pins the drop path:
// a member whose flattened name is already held by another tool cannot be
// hoisted without shadowing it, so it is omitted and reported under the code
// relaykit uses for the same collision.
func TestNativeResponsesReportsANamespaceMemberItCouldNotHoist(t *testing.T) {
	const payload = `{"model":"fixture-model","input":"hi","tools":[
		{"type":"function","name":"repo__read","parameters":{"type":"object","properties":{}}},
		{"type":"namespace","name":"repo","tools":[
			{"type":"function","name":"read","parameters":{"type":"object","properties":{}}},
			{"type":"web_search"}]}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeXai, payload)

	assert.NotContains(t, capture.body, `"type":"namespace"`)
	assert.Contains(t, capture.body, `"name":"repo__read"`, "the name is already taken, so the hoisted member must not shadow it")

	var dropped []string
	for _, diagnostic := range info.ConversionDiagnostics() {
		if diagnostic.Code == "namespaced_tool_dropped" {
			dropped = append(dropped, diagnostic.Path)
		}
	}
	assert.Equal(t, []string{"tools[1].tools[0]", "tools[1].tools[1]"}, dropped,
		"the colliding member and the hosted member each report under the path the client wrote them at")
}

// TestUnionMembersWithNoHandlerAreUnknownTypes pins the three union members this
// relay has no handler for: clock, programmatic_tool_calling and video_read are
// on the published Tool union, but nothing here writes or reads them, so they are
// outside the hosted vocabulary and the strip reports the narrow fact it can
// state — a tool type this relay has no rule for — rather than an upstream
// refusal it never observed.
func TestUnionMembersWithNoHandlerAreUnknownTypes(t *testing.T) {
	for _, toolType := range []string{"clock", "programmatic_tool_calling", "video_read"} {
		t.Run(toolType, func(t *testing.T) {
			payload := `{"model":"gpt-test","input":"hi","tools":[{"type":"` + toolType + `"}]}`

			capture, info := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

			assert.NotContains(t, capture.body, `"type":"`+toolType+`"`, "a type with no handler here cannot be forwarded")
			require.Len(t, info.ConversionDiagnostics(), 1)
			assert.Equal(t, "unsupported_tool_type", info.ConversionDiagnostics()[0].Code,
				"the type is outside the hosted vocabulary, so it is not reported as a hosted tool")
			assert.Equal(t,
				`this relay has no rule for the tool type "`+toolType+`", so the tool was omitted`,
				info.ConversionDiagnostics()[0].Message)
		})
	}
}

// TestStripMessageOnAChannelWithoutHostedToolsNamesThisRelay pins the other
// branch of the same message. A channel that declares no hosted type gives no
// observation that its endpoint refuses one — the table is built from positive
// evidence, so an empty set is a missing entry, not a refusal. The message
// therefore reports only what this relay did: it did not forward the tool.
func TestStripMessageOnAChannelWithoutHostedToolsNamesThisRelay(t *testing.T) {
	const payload = `{"model":"x","input":"hi","tools":[{"type":"file_search"}]}`

	_, info := runResponsesAttempt(t, stripChannel, payload)

	require.Len(t, info.ConversionDiagnostics(), 1)
	assert.Equal(t,
		`this relay does not forward the hosted tool "file_search" on this channel; no hosted tool is declared for it`,
		info.ConversionDiagnostics()[0].Message)
}

// TestStripCannotReachAChannelThatConvertsAwayFromResponses pins the reason the
// Anthropic, Gemini and Antigravity rows declare no type rather than being
// stripped. Each adaptor converts a Responses request into its own request
// type, so responsesRequestValue finds no OpenAIResponsesRequest and the strip
// returns before reading a tool: the converted value is a Claude or Gemini
// request. The table answers empty and the answer changes nothing on the wire;
// what those lanes write instead of a stripped tool is the vendor's own, pinned
// by TestConvertingLanesKeepTheVendorHostedSearch.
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
			assert.Empty(t, responsesHostedToolsFor(testCase.channelType), "the table names neither channel")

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
		assert.Empty(t, responsesHostedToolsFor(constant.ChannelTypeAntigravity), "the table does not name it")

		converted := convertResponsesForTest(t, constant.ChannelTypeAntigravity, payload)

		require.IsType(t, []byte(nil), converted, "the adaptor answers with the encoded upstream body")
		_, reachable := responsesRequestValue(converted)
		assert.False(t, reachable, "the encoded body is not a Responses request, so the strip cannot remove a tool")
	})
}

// TestChannelsThatProveItKeepTheToolsTheyDocument pins the wire result on each
// retained channel, one subtest per type the channel declares: every declared
// type must survive the strip and no removal may be reported for it. The row
// set comes from responsesHostedToolsFor and the assertion is per type, so a
// declared type that never reaches the wire fails here even though the table
// test above only compares sets.
func TestChannelsThatProveItKeepTheToolsTheyDocument(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeOpenAI,
		constant.ChannelTypeAzure,
		constant.ChannelTypeAli,
		constant.ChannelTypeXai,
		constant.ChannelTypeDeepSeek,
		constant.ChannelTypeMoonshot,
		constant.ChannelTypeZhipu_v4,
		constant.ChannelTypeCodex,
	} {
		declared := make([]string, 0)
		for toolType := range responsesHostedToolsFor(channelType) {
			declared = append(declared, toolType)
		}
		require.NotEmpty(t, declared, "a retained channel declares at least one type")

		for _, toolType := range declared {
			t.Run(constant.ChannelTypeNames[channelType]+"/"+toolType, func(t *testing.T) {
				payload := `{"model":"fixture-model","input":"hi","tools":[{"type":"` + toolType + `"}]}`

				capture, info := runResponsesAttempt(t, channelType, payload)

				assert.Contains(t, capture.body, `"type":"`+toolType+`"`, "the channel declares this type, so it must reach the wire")
				assert.NotContains(t, diagnosticCodes(info), "unsupported_hosted_tool", "nothing was dropped, so nothing may be reported as dropped")
			})
		}
	}
}

// TestRetainedChannelsStripTheHostedTypesTheyDoNotRun pins the per-type rule
// that a channel-level gate left open. xAI documents functions and web search
// alone and answers an unrecognised tools[].type with HTTP 400, so a documented
// channel still has to lose the types outside its set — otherwise one stray type
// fails the whole request, which is the failure this strip exists to prevent.
// The counterpart holds too: a type the channel does run stays.
func TestRetainedChannelsStripTheHostedTypesTheyDoNotRun(t *testing.T) {
	const payload = `{"model":"fixture-model","input":"hi","tools":[{"type":"web_search"},{"type":"file_search"},{"type":"code_interpreter"},{"type":"local_shell"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeXai, payload)

	assert.Contains(t, capture.body, `"web_search"`, "xAI documents web search, so it stays")
	for _, unsupported := range []string{"file_search", "code_interpreter", "local_shell"} {
		assert.NotContains(t, capture.body, `"`+unsupported+`"`, "xAI documents functions and web search only, so this type must not reach the wire")
	}
	// The diagnostics name each removed tool at the index the client wrote it.
	paths := make(map[string][]string)
	for _, diagnostic := range info.ConversionDiagnostics() {
		paths[diagnostic.Code] = append(paths[diagnostic.Code], diagnostic.Path)
	}
	assert.Equal(t, []string{"tools[1]", "tools[2]", "tools[3]"}, paths["unsupported_hosted_tool"],
		"each stripped type answers to its original index")
}

// TestRetainedChannelStripsAnUnknownToolType pins the unknown bucket on a
// channel that runs hosted tools: the bucket is a property of the type, not of
// the channel, so a type with no rule here is omitted whether or not the channel
// declares a hosted tool. Keeping it would hand an upstream a tools[].type it
// may answer with an error, which is the failure this strip exists to prevent.
func TestRetainedChannelStripsAnUnknownToolType(t *testing.T) {
	const payload = `{"model":"fixture-model","input":"hi","tools":[{"type":"web_search"},{"type":"frobnicate"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

	assert.Contains(t, capture.body, `"web_search"`, "the declared type survives")
	assert.NotContains(t, capture.body, `"frobnicate"`, "a type with no rule here is omitted")
	assert.Contains(t, diagnosticCodes(info), "unsupported_tool_type", "the omission must be reported")
	assert.NotContains(t, diagnosticCodes(info), "unsupported_hosted_tool", "frobnicate is not a hosted type")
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
	const payload = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"file_search"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"file_search"`)
	assert.NotContains(t, capture.body, `"parallel_tool_calls"`, "the upstream rejects this control without tools")
	assert.NotContains(t, capture.body, `"tool_choice"`, "the upstream rejects this control without tools")
}

// TestNativeResponsesDropsToolChoiceNamingAStrippedType pins P2-2: a hosted
// tool_choice carries only a type, never a name, so matching on name alone left
// it pointing at a tool the strip had already removed.
func TestNativeResponsesDropsToolChoiceNamingAStrippedType(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tool_choice":{"type":"file_search"},"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"file_search"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"file_search"`, "the tool and the choice naming its type both go")
	assert.Contains(t, capture.body, `"lookup"`, "the surviving function tool stays")

	var wire struct {
		ToolChoice any `json:"tool_choice"`
	}
	require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
	assert.Nil(t, wire.ToolChoice, "a tool_choice naming a removed tool must not reach the upstream")
}

// TestNativeResponsesKeepsControlsWhenAnUnnamedToolSurvives pins the counter
// the cleanup reads: a surviving tool this layer passes through has no name of
// its own, yet it is still a tool upstream, so tool_choice and parallel_tool_calls
// keep their referent. Only a request with no tool at all loses them. Moonshot is
// the channel here because it declares namespace: the mcp tool beside it is
// stripped so the cleanup runs, while the namespace tool survives with no `name`
// member to add to the surviving set, so only the kept-tool count can tell the
// cleanup that a tool is still there.
func TestNativeResponsesKeepsControlsWhenAnUnnamedToolSurvives(t *testing.T) {
	const payload = `{"model":"kimi-k3","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"mcp","server_label":"files"},{"type":"namespace","tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{}}}]}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMoonshot, payload)

	assert.NotContains(t, capture.body, `"mcp"`, "the hosted type the channel does not declare is stripped")
	assert.Contains(t, capture.body, `"namespace"`, "the declared hosted type survives")
	assert.Contains(t, capture.body, `"parallel_tool_calls"`, "a tool survives, so the control keeps its referent")
	assert.Contains(t, capture.body, `"tool_choice"`, "a tool survives, so the control keeps its referent")

	assert.Equal(t, []string{"unsupported_hosted_tool"}, diagnosticCodes(info),
		"only the mcp removal is reported")
}

// TestNativeResponsesAllToolsStrippedLeavesNoToolsMember pins P2-4: when every
// tool goes, the member itself must go rather than arriving as an empty array,
// which an upstream can reject.
func TestNativeResponsesAllToolsStrippedLeavesNoToolsMember(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"file_search"},{"type":"mcp"}]}`

	capture, _ := runResponsesAttempt(t, stripChannel, payload)

	var wire map[string]any
	require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
	_, present := wire["tools"]
	assert.False(t, present, "an all-stripped request must carry no tools member")
}

// TestMoonshotKeepsTheHostedToolOnTheNativeResponsesLane pins the gate where it
// is hardest to see: the adaptor's own test,
// TestResponsesRequestPassesThroughToV1Responses, calls
// ConvertOpenAIResponsesRequest directly and asserts the tool survives. That
// passthrough is not by itself proof the endpoint accepts the tool, but Kimi's
// Responses API reference is: it lists function, namespace, custom and
// web_search, and states web_search runs on the server and puts a
// web_search_call item first in output. relay/channel/moonshot/adaptor.go:119
// forwards to that very {base}/v1/responses, so the definition must reach the
// wire and nothing may be reported as removed.
func TestMoonshotKeepsTheHostedToolOnTheNativeResponsesLane(t *testing.T) {
	const payload = `{"model":"kimi-k3","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}],"stream":false}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMoonshot, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "Moonshot serves Responses natively; a bridge would be a different path")
	assert.Equal(t, "/v1/responses", capture.path, "the body belongs on the native Responses endpoint")
	assert.Contains(t, capture.body, `{"type":"web_search"}`, "the vendor documents web_search, so it must reach the wire")
	assert.Contains(t, capture.body, `"lookup"`)
	assert.NotContains(t, diagnosticCodes(info), "unsupported_hosted_tool", "nothing was dropped, so nothing may be reported as dropped")
}

// TestMistralHostedSearchReachesTheMiddleLayerInsteadOfItsEncoder is the
// reported failure read on the channel that reported it. A Responses request on
// a Mistral channel used to be bridged to a chat body, where the conversion
// wrote web_search_options:{} and then recorded hosted_web_search_omitted: the
// proved search tool was dropped and the request settled as if it had run.
// The middle layer now takes the request over, so the hosted tool never reaches
// that encoder: the upstream reads the injected function tool and no
// web_search_options member, and nothing is reported as omitted.
//
// The chat lane's own encoder still runs for a request this loop leaves behind,
// which TestMistralChatLaneOmitsTheHostedSearchItRejects pins.
func TestMistralHostedSearchReachesTheMiddleLayerInsteadOfItsEncoder(t *testing.T) {
	const payload = `{"model":"mistral-large-latest","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeMistral, payload)

	assert.NotContains(t, capture.body, `"web_search_options"`, "Mistral rejects this member with 422, which the relay reports as a 500")
	assert.NotContains(t, capture.body, `"web_search"`, "the hosted tool belongs to the middle layer on this channel, not to the wire")
	assert.Equal(t, `["lookup","__newapi_web_search"]`, gjson.Get(capture.body, "tools.#.function.name").Raw,
		"the client's function tool stays and the injected one is added")
	assert.NotContains(t, diagnosticCodes(info), "hosted_web_search_omitted",
		"nothing was dropped: the search is served here instead")
	t.Logf("wire body: %s", capture.body)
}

// TestMistralChatLaneOmitsTheHostedSearchItRejects pins the encoder the search
// loop bypasses. When the middle layer takes a Responses request over, the
// chat body Mistral receives is built by this relay and the channel's encoder
// never runs; the encoder still runs whenever a conversion to the chat target
// does happen, and it must keep answering Omitted so no web_search_options
// member reaches an upstream that answers 422 to it, with the loss recorded as
// hosted_web_search_omitted.
func TestMistralChatLaneOmitsTheHostedSearchItRejects(t *testing.T) {
	const payload = `{"model":"mistral-large-latest","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMistral)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "http://127.0.0.1:1")
	common.SetContextKey(c, constant.ContextKeyChannelKey, channelKeyFor(constant.ChannelTypeMistral))
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "mistral-large-latest")

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)
	info.InitChannelMeta(c)
	apiType, ok := common.ChannelType2APIType(constant.ChannelTypeMistral)
	require.True(t, ok)
	adaptor := GetAdaptor(apiType)
	adaptor.Init(info)

	converted, apiErr := bridgeRequest(c, info, adaptor, types.RelayFormatOpenAIResponses, &request)
	require.Nil(t, apiErr, "the chat conversion itself must succeed")
	wire, ok := converted.([]byte)
	require.True(t, ok, "the chat body is the bytes the adaptor built, got %T", converted)

	assert.NotContains(t, string(wire), `"web_search_options"`, "Mistral rejects this member with 422, which the relay reports as a 500")
	assert.NotContains(t, string(wire), `"web_search"`, "the hosted tool has no chat encoding on this channel")
	assert.Contains(t, string(wire), `"lookup"`, "the client's function tool is untouched")
	assert.Contains(t, diagnosticCodes(info), "hosted_web_search_omitted",
		"the omission must be reported, not silent")
	t.Logf("wire body: %s", wire)
}

// TestConvertingLanesKeepTheVendorHostedSearch is the regression the first
// version of the gate caused. A channel whose converter writes a vendor
// protocol runs the hosted search itself: the Claude encoder writes
// web_search_20250305, the Gemini encoder writes {"googleSearch":{}}, and the
// vendor executes and bills the search. Reading the native-bytes table for that
// question answers empty on every one of these lanes, so the gate used to strip
// the vendor tool and move the search, its grounding and its billing onto this
// relay's tools-search channel. Each row here drives the real ResponsesHelper
// and asserts on the bytes the adaptor wrote.
func TestConvertingLanesKeepTheVendorHostedSearch(t *testing.T) {
	const payload = `{"model":"%s","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`
	const claudeReply = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
	const geminiReply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`

	for _, testCase := range []struct {
		name        string
		channelType int
		model       string
		reply       string
		tls         bool
		key         string
		vendorTool  string
		wirePath    string
		prepare     func(*gin.Context)
	}{
		{
			name:        "Anthropic",
			channelType: constant.ChannelTypeAnthropic,
			model:       "claude-sonnet-4-5",
			reply:       claudeReply,
			vendorTool:  `web_search_20250305`,
			wirePath:    "/v1/messages",
		},
		{
			name:        "Gemini",
			channelType: constant.ChannelTypeGemini,
			model:       "gemini-2.5-pro",
			reply:       geminiReply,
			vendorTool:  `"googleSearch"`,
			wirePath:    "/v1beta/models/gemini-2.5-pro:generateContent",
		},
		{
			name:        "Aws",
			channelType: constant.ChannelTypeAws,
			model:       "claude-sonnet-4-5",
			reply:       claudeReply,
			tls:         true,
			key:         "fixture-key|us-east-1",
			vendorTool:  `web_search_20250305`,
			wirePath:    "/anthropic/v1/messages",
			prepare: func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{AwsApiType: dto.AwsApiTypeMantle})
			},
		},
		{
			name:        "VertexAi",
			channelType: constant.ChannelTypeVertexAi,
			model:       "gemini-2.5-pro",
			reply:       geminiReply,
			tls:         true,
			vendorTool:  `"googleSearch"`,
			wirePath:    ":generateContent",
			prepare: func(c *gin.Context) {
				common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
					VertexKeyType: dto.VertexKeyTypeAPIKey,
				})
			},
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			attempt := responsesAttempt{
				channelType:   testCase.channelType,
				upstreamModel: testCase.model,
				payload:       strings.Replace(payload, "%s", testCase.model, 1),
				reply:         testCase.reply,
				tls:           testCase.tls,
				key:           testCase.key,
				prepare:       testCase.prepare,
			}
			if testCase.tls {
				attempt.prepare = withInsecureTLS(testCase.prepare)
			}

			capture, info := runResponsesAttemptOn(t, attempt)

			t.Logf("wire path: %s", capture.path)
			t.Logf("wire body: %s", capture.body)
			assert.Contains(t, capture.path, testCase.wirePath,
				"the lane must reach the vendor endpoint its converter writes for")
			assert.Contains(t, capture.body, testCase.vendorTool,
				"the vendor's own hosted search tool must reach the upstream")
			assert.NotContains(t, capture.body, responsesSearchToolName,
				"the middle layer must not replace a search the vendor executes")
			assert.NotContains(t, diagnosticCodes(info), "hosted_web_search_omitted",
				"nothing was dropped, so nothing may be reported as dropped")
			if testCase.channelType == constant.ChannelTypeGemini || testCase.channelType == constant.ChannelTypeVertexAi {
				assert.NotContains(t, capture.body, `"stream"`,
					"a Gemini body has no stream member and Gemini rejects an unknown top-level one")
			}
		})
	}
}

// TestAdvancedCustomConverterRoutesKeepTheVendorHostedSearch covers the fifth
// converting lane: an advanced-custom channel whose /v1/responses route declares
// a converter. The route decides the protocol the adaptor writes
// (relay/channel/advancedcustom/adaptor.go:107-137), so the same channel can
// write a Gemini or a Messages body, and both carry the vendor's own hosted
// search. The gate and the round read the same route, so the vendor tool reaches
// the wire and the client reads the vendor's answer as the Responses document it
// asked for.
//
// The chat converter is the one converter of that family this table does not
// claim: it writes web_search_options, which is an OpenAI member and says nothing
// about the endpoint behind the operator-configured chat route, the same
// reasoning the Mistral row rests on (relay/request_shape.go:355-360). That lane
// is covered by TestAdvancedCustomChatConverterRouteKeepsTheMiddleLayer.
func TestAdvancedCustomConverterRoutesKeepTheVendorHostedSearch(t *testing.T) {
	const payload = `{"model":"%s","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`
	const claudeReply = `{"id":"msg_1","type":"message","role":"assistant","model":"claude-sonnet-4-5","content":[{"type":"text","text":"ok"}],"stop_reason":"end_turn","usage":{"input_tokens":1,"output_tokens":1}}`
	const geminiReply = `{"candidates":[{"content":{"role":"model","parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":1,"candidatesTokenCount":1,"totalTokenCount":2}}`

	for _, testCase := range []struct {
		name       string
		converter  string
		upstream   string
		model      string
		reply      string
		vendorTool string
		wirePath   string
	}{
		{
			name:       "Gemini",
			converter:  relayconvert.ConverterOpenAIResponsesToGemini,
			upstream:   "/v1beta/models/{model}:generateContent",
			model:      "gemini-2.5-pro",
			reply:      geminiReply,
			vendorTool: `"googleSearch"`,
			wirePath:   "/v1beta/models/gemini-2.5-pro:generateContent",
		},
		{
			name:       "Claude",
			converter:  relayconvert.ConverterOpenAIResponsesToClaudeMessages,
			upstream:   "/v1/messages",
			model:      "claude-sonnet-4-5",
			reply:      claudeReply,
			vendorTool: `web_search_20250305`,
			wirePath:   "/v1/messages",
		},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			capture, info := runResponsesAttemptOn(t, responsesAttempt{
				channelType:   constant.ChannelTypeAdvancedCustom,
				upstreamModel: testCase.model,
				payload:       strings.Replace(payload, "%s", testCase.model, 1),
				reply:         testCase.reply,
				prepare:       advancedCustomRoute(testCase.converter, testCase.upstream),
			})

			t.Logf("wire path: %s", capture.path)
			t.Logf("wire body: %s", capture.body)
			assert.Contains(t, capture.path, testCase.wirePath,
				"the route's converter decides the endpoint the attempt reaches")
			assert.Contains(t, capture.body, testCase.vendorTool,
				"the vendor's own hosted search tool must reach the upstream")
			assert.NotContains(t, capture.body, responsesSearchToolName,
				"the middle layer must not replace the search this route forwards")
			assert.NotContains(t, diagnosticCodes(info), "hosted_web_search_omitted",
				"nothing was dropped, so nothing may be reported as dropped")
			if testCase.converter == relayconvert.ConverterOpenAIResponsesToGemini {
				assert.NotContains(t, capture.body, `"stream"`,
					"a Gemini body has no stream member and Gemini rejects an unknown top-level one")
			}
		})
	}
}

// TestAdvancedCustomNativeRouteKeepsTheMiddleLayer covers the same channel with a
// route that forwards the Responses body: nothing in that body is a tool the
// endpoint is shown to run, so the middle layer keeps serving the search.
func TestAdvancedCustomNativeRouteKeepsTheMiddleLayer(t *testing.T) {
	capture, _ := runResponsesAttemptOn(t, responsesAttempt{
		channelType:   constant.ChannelTypeAdvancedCustom,
		upstreamModel: "fixture-model",
		payload:       `{"model":"fixture-model","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`,
		reply:         responsesUpstreamReply,
		prepare:       advancedCustomRoute(relayconvert.ConverterNone, "/v1/responses"),
	})

	t.Logf("wire body: %s", capture.body)
	assert.Contains(t, capture.body, responsesSearchToolName,
		"the Responses gateway runs no search of its own, so the middle layer injects one")
	assert.NotContains(t, capture.body, `"web_search"`,
		"the hosted tool the gateway cannot run must not reach it")
}

// TestAdvancedCustomChatConverterRouteKeepsTheMiddleLayer pins the chat converter
// of the same family. Its wire member is web_search_options, which is not
// evidence that the configured chat endpoint executes a search, so the middle
// layer serves the search rather than leaving an unproven member on the way to
// an endpoint that may reject it. The request still answers 200 and the search
// still runs; what changes is who runs it.
func TestAdvancedCustomChatConverterRouteKeepsTheMiddleLayer(t *testing.T) {
	capture, _ := runResponsesAttemptOn(t, responsesAttempt{
		channelType:   constant.ChannelTypeAdvancedCustom,
		upstreamModel: "fixture-model",
		payload:       `{"model":"fixture-model","input":"Latest Go release?","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`,
		reply:         responsesSearchFinalAnswerViaChat,
		prepare:       advancedCustomRoute(relayconvert.ConverterOpenAIResponsesToOpenAIChat, "/v1/chat/completions"),
	})

	t.Logf("wire path: %s", capture.path)
	t.Logf("wire body: %s", capture.body)
	assert.Contains(t, capture.path, "/v1/chat/completions")
	assert.NotContains(t, capture.body, `"web_search_options"`,
		"the member is not evidence the endpoint runs the tool, so it is not sent")
	assert.Contains(t, capture.body, responsesSearchToolName,
		"the middle layer injects the function tool it executes")
}

// responsesSearchFinalAnswerViaChat is a chat answer with no tool call, which the
// chat converter of an advanced-custom route converts back into a Responses
// document.
const responsesSearchFinalAnswerViaChat = `{"id":"chatcmpl_2","object":"chat.completion","model":"fixture-model","choices":[{"index":0,` +
	`"message":{"role":"assistant","content":"It will be sunny."},"finish_reason":"stop"}],` +
	`"usage":{"prompt_tokens":21,"completion_tokens":5,"total_tokens":26}}`

// advancedCustomRoute is the channel settings an advanced-custom channel carries
// for one /v1/responses route with the given converter and upstream path.
func advancedCustomRoute(converter string, upstreamPath string) func(*gin.Context) {
	return func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
			AdvancedCustom: &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
				IncomingPath: "/v1/responses",
				UpstreamPath: upstreamPath,
				Converter:    converter,
			}}},
		})
	}
}

// withInsecureTLS lets the attempt trust the self-signed certificate of a TLS
// capture, which several adaptors require because they refuse a plain base URL.
func withInsecureTLS(prepare func(*gin.Context)) func(*gin.Context) {
	return func(c *gin.Context) {
		if prepare != nil {
			prepare(c)
		}
		common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{TLSInsecureSkipVerify: true})
	}
}

// TestResponsesHostedSearchStreamsAFailedSearchAsFailed pins the per-item
// lifecycle a client renders. The terminal document already published a
// refused search as failed, but the done frame of that item said completed, so
// a client reading the item events saw a successful search beside a failed
// document.
func TestResponsesHostedSearchStreamsAFailedSearchAsFailed(t *testing.T) {
	fixture := newResponsesSearchFixture(t, constant.ChannelTypeMistral, func(round int) string {
		if round == 0 {
			return responsesSearchFunctionCall
		}
		return responsesSearchFinalAnswer
	})
	fixture.toolStatus = http.StatusTooManyRequests
	fixture.searchReply = `{"error":{"message":"rate limited"}}`

	client, _, apiErr := fixture.run(t, responsesSearchRequest(true, hostedResponsesSearchTool), nil)
	require.Nil(t, apiErr, "a rate-limited search is not a failed request")
	require.Equal(t, "text/event-stream", client.Header().Get("Content-Type"))

	events := responsesSearchEvents(t, client.Body.String())
	var done string
	for _, event := range events {
		if event.name != "response.output_item.done" {
			continue
		}
		if gjson.Get(event.data, "item.type").String() == "web_search_call" {
			done = event.data
		}
	}
	require.NotEmpty(t, done, "the search item is published")
	require.Equal(t, "failed", gjson.Get(done, "item.status").String(),
		"the frame that ends the item reports the search as the failure it was")

	completed := responsesSearchEventData(t, events, "response.completed")
	require.Equal(t, "failed", gjson.Get(completed, "response.output.0.status").String(),
		"the terminal document agrees with the item frames")
}

// TestResponsesSearchRoundSendsNoStreamMemberToGemini pins the round body of a
// Gemini-native lane. That body has no stream member — the protocol picks a
// stream from the request URL and an upstream rejects an unknown top-level one —
// so the one-document override stops short of it, the way the Messages middle
// layer already does (.agents/rules/websearch.md).
func TestResponsesSearchRoundSendsNoStreamMemberToGemini(t *testing.T) {
	const payload = `{"model":"gemini-2.5-pro","stream":true,"input":"Latest Go release?","tools":[{"type":"web_search"}]}`

	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	c.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeVertexAi)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://vertex.example")
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "gemini-2.5-pro")
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, dto.ChannelOtherSettings{
		VertexKeyType: dto.VertexKeyTypeAPIKey,
	})

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)
	info.InitChannelMeta(c)
	round := responsesSearchRound{bridged: true}

	_, body, closer, apiErr := round.body(c, info, &request)
	require.Nil(t, apiErr, "the round body itself must build")
	raw, err := io.ReadAll(body)
	closer.Close()
	require.NoError(t, err)

	t.Logf("round body: %s", raw)
	assert.NotContains(t, string(raw), `"stream"`, "a Gemini body carries no stream member")
	assert.Contains(t, string(raw), `"googleSearch"`, "the round still asks the vendor for its own search")

	// The same round body on the Responses lane keeps the one-document override,
	// which is what the guard is for.
	openAICTX, _ := gin.CreateTestContext(httptest.NewRecorder())
	openAICTX.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	openAICTX.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(openAICTX, constant.ContextKeyChannelType, constant.ChannelTypeXinference)
	common.SetContextKey(openAICTX, constant.ContextKeyChannelBaseUrl, "http://127.0.0.1:1")
	common.SetContextKey(openAICTX, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(openAICTX, constant.ContextKeyOriginalModel, "fixture-model")
	responsesInfo := relaycommon.GenRelayInfoResponses(openAICTX, &request)
	responsesInfo.InitChannelMeta(openAICTX)
	responsesRound := responsesSearchRound{}
	_, body, closer, apiErr = responsesRound.body(openAICTX, responsesInfo, &request)
	require.Nil(t, apiErr, "the Responses round body must build too")
	raw, err = io.ReadAll(body)
	closer.Close()
	require.NoError(t, err)
	assert.Equal(t, "false", gjson.GetBytes(raw, "stream").Raw,
		"the Responses lane reads every round as one document")
}

// TestNativeResponsesReportsAnUnknownTypeEvenWithoutAHostedOne pins the unknown
// bucket on its own: a request of one type with no rule here must be omitted and
// reported, not forwarded silently. A request whose only tool disappears also
// loses the tools member, which an upstream can reject as an empty array.
func TestNativeResponsesReportsAnUnknownTypeEvenWithoutAHostedOne(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"frobnicate"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.NotContains(t, capture.body, `"frobnicate"`, "a type with no rule here is omitted")
	assert.Contains(t, diagnosticCodes(info), "unsupported_tool_type", "the omission must be reported even alone")

	var wire map[string]any
	require.NoError(t, common.Unmarshal([]byte(capture.body), &wire))
	_, present := wire["tools"]
	assert.False(t, present, "an all-stripped request carries no tools member")
}

// TestNativeResponsesKeepsStrictAndDescriptionVerbatim pins P2-2 on the native
// lane: a function tool's strict flag and description have no bearer here other
// than the bytes the client wrote, because the strip splices survivors as raw
// JSON. The bridged lane's strict handling is relaykit's and is pinned there.
func TestNativeResponsesKeepsStrictAndDescriptionVerbatim(t *testing.T) {
	const functionTool = `{"type":"function","name":"lookup","description":"look up a record","strict":true,"parameters":{"type":"object","properties":{}}}`
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[` + functionTool + `,{"type":"file_search"}]}`

	capture, info := runResponsesAttempt(t, stripChannel, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "this test covers the native lane only")
	assert.Contains(t, capture.body, functionTool, "the surviving tool must reach the upstream exactly as written")
	assert.Contains(t, capture.body, `"strict":true`)
	assert.Contains(t, capture.body, `"description":"look up a record"`)
}

// TestNativeResponsesCapturedBodyForTheRecord prints the wire bodies these
// tests assert on, so a reviewer reads the real bytes instead of a struct shape.
func TestNativeResponsesCapturedBodyForTheRecord(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"function","name":"lookup","description":"d","strict":true,"parameters":{"type":"object","properties":{}}},{"type":"file_search"},{"type":"frobnicate"}]}`
	capture, _ := runResponsesAttempt(t, stripChannel, payload)
	t.Logf("wire body: %s", capture.body)

	const keepsControls = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"file_search"},{"type":"namespace"}]}`
	capture, _ = runResponsesAttempt(t, stripChannel, keepsControls)
	t.Logf("wire body with an unnamed tool: %s", capture.body)

	const schema = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{"zeta":{"type":"integer","maximum":9007199254740993},"alpha":{"type":"string"}}}},{"type":"file_search"}]}`
	capture, _ = runResponsesAttempt(t, stripChannel, schema)
	t.Logf("wire body with a schema: %s", capture.body)
}

// TestStripReturnsTheRequestItRewrote pins the contract the two call shapes
// share: the strip hands back the request that carries the rewrite, so a
// diagnostic can never describe a change the wire does not show.
//
// The value row is the trap this test exists for. responsesRequestValue turns a
// value answer into a pointer into the strip's own copy, so a rewrite applied in
// place is discarded when the function returns; an earlier version reported the
// strip and left the tool on the wire for any caller that did not write the
// request back by hand. Asserting the diagnostics alone passes on that version,
// so each row asserts the returned request as well.
func TestStripReturnsTheRequestItRewrote(t *testing.T) {
	const hostedPayload = `{"model":"deepseek-v4-pro","input":"hi","tool_choice":{"type":"web_search"},"parallel_tool_calls":true,"tools":[{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},{"type":"web_search"}]}`
	// The strip channel declares no hosted type and no namespace, so both the
	// hosted tool and the container are removed here.
	minimalInfo := func() *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ChannelType: stripChannel}}
	}
	decode := func(t *testing.T, request any) string {
		t.Helper()
		encoded, err := common.Marshal(request)
		require.NoError(t, err)
		return string(encoded)
	}

	t.Run("value answer", func(t *testing.T) {
		var request dto.OpenAIResponsesRequest
		require.NoError(t, common.UnmarshalJsonStr(hostedPayload, &request))

		rewritten, diagnostics := stripUnsupportedResponsesHostedTools(request, minimalInfo())

		require.NotEmpty(t, diagnostics, "the strip reports what it removed")
		assert.Contains(t, diagnosticCodesOf(diagnostics), "unsupported_hosted_tool")
		assert.NotContains(t, decode(t, rewritten), `"web_search"`,
			"the returned request is the one to send, so it must no longer carry the stripped tool")
		assert.Contains(t, decode(t, rewritten), `"parallel_tool_calls"`,
			"the function tool survives, so the control keeps its referent")
		assert.Contains(t, decode(t, rewritten), `"lookup"`, "the surviving function tool stays")
	})

	t.Run("pointer answer", func(t *testing.T) {
		var request dto.OpenAIResponsesRequest
		require.NoError(t, common.UnmarshalJsonStr(hostedPayload, &request))

		rewritten, diagnostics := stripUnsupportedResponsesHostedTools(&request, minimalInfo())

		require.NotEmpty(t, diagnostics, "the strip reports what it removed")
		assert.NotContains(t, decode(t, rewritten), `"web_search"`,
			"the returned request is the one to send, so it must no longer carry the stripped tool")
		// The caller keeps the pointer, so the request it passed in is the same
		// object the strip wrote: both views carry the strip.
		assert.Same(t, &request, rewritten, "a pointer answer is rewritten in place")
		assert.NotContains(t, decode(t, request), `"web_search"`)
	})

	t.Run("namespace container", func(t *testing.T) {
		const namespacedPayload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"namespace","name":"fs","tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{}}}]}]}`
		var request dto.OpenAIResponsesRequest
		require.NoError(t, common.UnmarshalJsonStr(namespacedPayload, &request))

		rewritten, diagnostics := stripUnsupportedResponsesHostedTools(request, minimalInfo())

		require.NotEmpty(t, diagnostics, "a dissolved container is reported")
		assert.Contains(t, diagnosticCodesOf(diagnostics), "tool_namespace_flattened")
		rewrittenBody := decode(t, rewritten)
		assert.NotContains(t, rewrittenBody, `"namespace"`, "the container is gone from the returned request")
		assert.Contains(t, rewrittenBody, convmeta.NamespacedToolName("fs", "read"),
			"its member is hoisted into the returned request")
	})

	t.Run("nothing to strip", func(t *testing.T) {
		var request dto.OpenAIResponsesRequest
		require.NoError(t, common.UnmarshalJsonStr(`{"model":"deepseek-v4-pro","input":"hi"}`, &request))

		rewritten, diagnostics := stripUnsupportedResponsesHostedTools(request, minimalInfo())

		assert.Empty(t, diagnostics)
		assert.Equal(t, request, rewritten, "a request with no tools comes back unchanged")
	})
}

// diagnosticCodesOf lists the codes in one strip's answer, so a direct caller
// names the diagnostic it expects without going through a RelayInfo.
func diagnosticCodesOf(diagnostics []types.ConversionDiagnostic) []string {
	codes := make([]string, 0, len(diagnostics))
	for _, diagnostic := range diagnostics {
		codes = append(codes, diagnostic.Code)
	}
	return codes
}
