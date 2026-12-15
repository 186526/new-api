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
	common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, "deepseek-v4-pro")

	var request dto.OpenAIResponsesRequest
	require.NoError(t, common.UnmarshalJsonStr(payload, &request))
	info := relaycommon.GenRelayInfoResponses(c, &request)

	require.Nil(t, ResponsesHelper(c, info), "the attempt must finish")
	return capture, info
}

// TestNativeResponsesUpstreamNeverReceivesAHostedTool pins the production stop
// for the reported 500: a channel that forwards /v1/responses natively (DeepSeek
// does, and the bridge declines because Responses is its native format) sent the
// hosted tool straight through, and the upstream rejected the whole request, so
// every retry exhausted and the relay answered 500. The web_search definition
// must be gone from the wire body while the function tool survives intact.
func TestNativeResponsesUpstreamNeverReceivesAHostedTool(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","description":"d","strict":true,"parameters":{"type":"object","properties":{}}},
		{"type":"web_search"},
		{"type":"function","name":"other","parameters":{"type":"object","properties":{}}}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeDeepSeek, payload)

	assert.Empty(t, info.ProtocolBridgeApplied, "the native lane is what this test covers; a bridge would prove nothing")
	assert.Equal(t, "/responses", capture.path)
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

// TestNativeResponsesOnlyStripsKnownHostedTypes pins the boundary of the strip.
// A compatible upstream may execute a tool this relay does not know (the
// reported conformance run accepted the client's namespace tools), so an
// unrecognised type stays in the body; only a type the relay already knows to be
// hosted is removed.
func TestNativeResponsesOnlyStripsKnownHostedTypes(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[
		{"type":"function","name":"lookup","parameters":{"type":"object","properties":{}}},
		{"type":"frobnicate"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeDeepSeek, payload)

	assert.Contains(t, capture.body, `"frobnicate"`, "an unknown type is left for the upstream to judge")
	assert.Empty(t, info.ConversionDiagnostics(), "nothing was dropped, so nothing is reported")
}

// TestOpenAIResponsesUpstreamKeepsItsHostedWebSearch pins the other side: OpenAI
// executes the hosted search itself, so the same request must keep the tool.
// Without this case a strip that ignored the channel would still pass.
func TestOpenAIResponsesUpstreamKeepsItsHostedWebSearch(t *testing.T) {
	const payload = `{"model":"gpt-test","input":"hi","tools":[{"type":"web_search"}]}`

	capture, _ := runResponsesAttempt(t, constant.ChannelTypeOpenAI, payload)

	assert.Contains(t, capture.body, `"web_search"`, "OpenAI serves the hosted tool, so it must survive")
}

// TestNativeResponsesDropsControlsLeftWithoutTools pins P2: once every tool is
// stripped, tool_choice and parallel_tool_calls have nothing to refer to, and
// upstreams reject either control in a request without tools.
func TestNativeResponsesDropsControlsLeftWithoutTools(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"web_search"}]}`

	capture, _ := runResponsesAttempt(t, constant.ChannelTypeDeepSeek, payload)

	assert.NotContains(t, capture.body, `"web_search"`)
	assert.NotContains(t, capture.body, `"parallel_tool_calls"`, "the upstream rejects this control without tools")
	assert.NotContains(t, capture.body, `"tool_choice"`, "the upstream rejects this control without tools")
}

// TestNativeResponsesKeepsControlsWhenAnUnnamedToolSurvives pins the counter
// the cleanup reads: a surviving tool this layer passes through has no name,
// yet it is still a tool upstream, so tool_choice and parallel_tool_calls keep
// their referent. Only a request with no tool at all loses them.
func TestNativeResponsesKeepsControlsWhenAnUnnamedToolSurvives(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"web_search"},{"type":"namespace"}]}`

	capture, info := runResponsesAttempt(t, constant.ChannelTypeDeepSeek, payload)

	assert.NotContains(t, capture.body, `"web_search"`, "the hosted type is stripped")
	assert.Contains(t, capture.body, `"namespace"`, "an unnamed tool type survives")
	assert.Contains(t, capture.body, `"parallel_tool_calls"`, "a tool survives, so the control keeps its referent")
	assert.Contains(t, capture.body, `"tool_choice"`, "a tool survives, so the control keeps its referent")

	diagnostics := info.ConversionDiagnostics()
	require.Len(t, diagnostics, 1)
	assert.Equal(t, "unsupported_hosted_tool", diagnostics[0].Code)
	assert.Equal(t, "tools[0]", diagnostics[0].Path)
}

// TestNativeResponsesCapturedBodyForTheRecord prints the wire body the strip
// produced, so the reviewer reads the real bytes instead of a struct shape.
func TestNativeResponsesCapturedBodyForTheRecord(t *testing.T) {
	const payload = `{"model":"deepseek-v4-pro","input":"hi","tools":[{"type":"function","name":"lookup","description":"d","strict":true,"parameters":{"type":"object","properties":{}}},{"type":"web_search"},{"type":"frobnicate"}]}`
	capture, _ := runResponsesAttempt(t, constant.ChannelTypeDeepSeek, payload)
	t.Logf("wire body: %s", capture.body)

	// The same record for a request that keeps an unnamed tool: the hosted type
	// goes and the controls stay, because a tool is still there to refer to.
	const keepsControls = `{"model":"deepseek-v4-pro","input":"hi","parallel_tool_calls":true,"tool_choice":"required","tools":[{"type":"web_search"},{"type":"namespace"}]}`
	capture, _ = runResponsesAttempt(t, constant.ChannelTypeDeepSeek, keepsControls)
	t.Logf("wire body with an unnamed tool: %s", capture.body)
}
