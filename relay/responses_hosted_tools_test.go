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

// stripChannel is a channel whose native Responses upstream accepts only
// function tools. Moonshot forwards the body natively (no bridge) but runs no
// hosted tool, so it is the subject of the strip tests.
const stripChannel = constant.ChannelTypeMoonshot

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

// TestNativeResponsesKeepsTheClientsToolBytes pins P1-2: a tool the strip keeps
// must reach the upstream byte for byte as the client wrote it. A decode into
// map[string]any would sort the schema's property names and route the integer
// through float64, which rounds it; both break the invariant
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

// TestHostedToolExecutorsCoverTheChannelsThatProveIt pins the channel gate.
// Each channel that names a counter of completed hosted-tool calls, or serves a
// search endpoint of its own, keeps the tool; every other channel strips it.
func TestHostedToolExecutorsCoverTheChannelsThatProveIt(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeOpenAI,
		constant.ChannelTypeAzure,
		constant.ChannelTypeDeepSeek,
		constant.ChannelTypeAli,
		constant.ChannelTypeXai,
		constant.ChannelTypeCodex,
	} {
		assert.True(t, responsesHostedToolExecutors(channelType), "channel %d runs the hosted tool itself", channelType)
	}
	for _, channelType := range []int{
		constant.ChannelTypeMoonshot,
		constant.ChannelTypeOllama,
		constant.ChannelTypePerplexity,
		constant.ChannelTypeVolcEngine,
	} {
		assert.False(t, responsesHostedToolExecutors(channelType), "channel %d accepts only function tools", channelType)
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
