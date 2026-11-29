package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// pricedToolModel is the model the tool-price tests bill against. Pricing is a
// process-wide map, so it is set and removed around each of them.
const pricedToolModel = "responses-billing-test-model"

func withPricedFunction(t *testing.T, name string) {
	t.Helper()
	operation_setting.SetToolPriceForTest(name, 5)
	t.Cleanup(func() { operation_setting.DeleteToolPriceForTest(name) })
}

func billedTools(info *relaycommon.RelayInfo) map[string]int {
	billed := map[string]int{}
	if info == nil || info.ResponsesUsageInfo == nil {
		return billed
	}
	for name, tool := range info.ResponsesUsageInfo.BuiltInTools {
		if tool != nil && tool.CallCount > 0 {
			billed[name] = tool.CallCount
		}
	}
	return billed
}

// The three billing facts are asserted separately, because each has its own
// source: protocol items, the vendor's usage extension, and completed image
// outputs. A single counter covering all three would pass while one of them
// silently stopped billing.
func TestAccumulateResponsesBillingCountsToolItemsFromTheAnswer(t *testing.T) {
	withPricedFunction(t, "priced_fn")
	info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}
	info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{
		BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
			dto.BuildInToolWebSearchPreview: {ToolName: dto.BuildInToolWebSearchPreview},
		},
	}

	AccumulateResponsesBilling(info, []dto.ResponsesOutput{
		{Type: dto.BuildInCallWebSearchCall},
		{Type: dto.BuildInCallWebSearchCall},
		{Type: dto.BuildInCallFileSearchCall},
		{Type: dto.BuildInCallFunctionCall, Name: "priced_fn"},
		{Type: dto.BuildInCallFunctionCall, Name: "unpriced_fn"},
		{Type: "message"},
	}, nil, nil)

	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolFileSearch].CallCount)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools["priced_fn"].CallCount)
	assert.NotContains(t, info.ResponsesUsageInfo.BuiltInTools, "unpriced_fn")
	// Declarations alone never bill: the image counter commits a zero, not a call.
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

func TestAccumulateResponsesBillingLetsVendorCountsReplaceProtocolItems(t *testing.T) {
	info := &relaycommon.RelayInfo{
		OriginModelName: pricedToolModel,
		VendorToolUsage: azureResponsesToolUsage,
	}
	info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{
		BuiltInTools: map[string]*relaycommon.BuildInToolInfo{
			dto.BuildInToolWebSearchPreview: {ToolName: dto.BuildInToolWebSearchPreview},
		},
	}
	answer := []dto.ResponsesOutput{
		{Type: dto.BuildInCallWebSearchCall},
		{Type: dto.BuildInCallWebSearchCall},
		{Type: dto.BuildInCallWebSearchCall},
	}
	raw := []byte(`{"tool_usage":{"web_search":{"num_requests":5}}}`)

	AccumulateResponsesBilling(info, answer, nil, raw)

	// The vendor count is the billable one under its own key, and the explicit
	// zeros silence the protocol items counted under the OpenAI keys.
	assert.Equal(t, 5, info.ResponsesUsageInfo.BuiltInTools["bing_web_search"].CallCount)
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearch].CallCount)
}

func TestAccumulateResponsesBillingCountsCompletedImageOutputs(t *testing.T) {
	info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}

	AccumulateResponsesBilling(info, []dto.ResponsesOutput{
		{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed", Result: "base64-a"},
		{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_2", Status: "completed", Result: "base64-b"},
		{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_empty", Status: "completed", Result: ""},
		{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_failed", Status: "failed", Result: "base64-c"},
	}, nil, nil)

	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolImageGeneration)
	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

// A terminal frame that repeats no items still bills the items the client
// already received, which is what the streamed events carry.
func TestAccumulateResponsesBillingFallsBackToStreamedItems(t *testing.T) {
	withPricedFunction(t, "priced_fn")
	info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}

	AccumulateResponsesBilling(info,
		nil,
		[]dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall},
			{Type: dto.BuildInCallFunctionCall, Name: "priced_fn"},
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed", Result: "base64-a"},
		},
		[]byte(`{"type":"response.completed","response":{"status":"completed","output":[]}}`),
	)

	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools["priced_fn"].CallCount)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

// The two sources answer different questions and must both be read: the answer
// carries the vendor's billed count, while a tool item the answer omits lives
// only on its own value from the stream. One source alone would under-bill.
func TestAccumulateResponsesBillingReadsAnswerToolsAndStreamedImages(t *testing.T) {
	info := &relaycommon.RelayInfo{
		OriginModelName: pricedToolModel,
		VendorToolUsage: azureResponsesToolUsage,
	}

	AccumulateResponsesBilling(info,
		[]dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall},
			{Type: dto.BuildInCallWebSearchCall},
		},
		[]dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall},
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed", Result: "base64-a"},
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_2", Status: "completed", Result: "base64-b"},
		},
		[]byte(`{"tool_usage":{"web_search":{"num_requests":2}}}`),
	)

	// The answer carries web_search_call items, so the answer is the tool
	// source: the vendor count replaces its two items, and the third item the
	// stream delivered does not add to it.
	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools["bing_web_search"].CallCount)
	assert.Equal(t, 0, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	// The answer carries no image output at all, so the images fall back to the
	// stream rather than reading as zero.
	assert.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

// A buffered stream's answer is rebuilt from the events that carried text and
// tool arguments, so it can hold a function call but never the web_search_call
// the stream delivered. The sources must therefore be merged per item: choosing
// one source for the whole category would drop the search the client received.
func TestAccumulateResponsesBillingMergesAnswerAndStreamedToolItems(t *testing.T) {
	withPricedFunction(t, "priced_fn")
	info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}

	AccumulateResponsesBilling(info,
		[]dto.ResponsesOutput{
			{Type: "message", Role: "assistant"},
			{Type: dto.BuildInCallFunctionCall, ID: "fc_1", CallId: "call_1", Name: "priced_fn"},
		},
		[]dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall, ID: "ws_1"},
			{Type: dto.BuildInCallFileSearchCall, ID: "fs_1"},
			// The same function call, reported again with both identities. It is
			// the one the answer already carries and must not bill twice.
			{Type: dto.BuildInCallFunctionCall, ID: "fc_1", CallId: "call_1", Name: "priced_fn"},
		},
		nil,
	)

	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount,
		"the search only the stream proved is billed")
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolFileSearch].CallCount)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools["priced_fn"].CallCount,
		"the function call the answer carries is counted once")
}

// A terminal frame that repeats an item the stream already delivered must not
// bill it twice; the identity match is what prevents that.
func TestAccumulateResponsesBillingCountsAnItemOnceAcrossSources(t *testing.T) {
	info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}

	AccumulateResponsesBilling(info,
		[]dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall, ID: "ws_1"},
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed", Result: "base64-a"},
		},
		[]dto.ResponsesOutput{
			{Type: dto.BuildInCallWebSearchCall, ID: "ws_1"},
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed", Result: "base64-a"},
		},
		nil,
	)

	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount)
}

// The native Responses path and the Chat-to-Responses upgrade must bill the
// same answer identically; the upgrade used to count nothing at all. The
// buffered-stream pair is included because a rebuilt answer never carries the
// search items the stream delivered, which the non-stream bodies cannot show.
func TestResponsesBillingAgreesBetweenNativeAndUpgradePaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withPricedFunction(t, "priced_fn")

	jsonBody, err := common.Marshal(map[string]any{
		"id":     "resp_1",
		"object": "response",
		"status": "completed",
		"output": []map[string]any{
			{"type": dto.BuildInCallWebSearchCall, "id": "ws_1"},
			{"type": dto.BuildInCallFunctionCall, "id": "fc_1", "call_id": "call_1", "name": "priced_fn"},
			{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "ok"}}},
		},
		"usage": map[string]any{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5},
	})
	require.NoError(t, err)

	// The same answer as an event stream: the search arrives only on its own
	// output_item.done event, and the terminal frame repeats no output, so the
	// rebuilt answer holds the function call and nothing else.
	streamBody := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","id":"ws_1","status":"completed"}}`,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"priced_fn","arguments":"{}"}}`,
		`data: {"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	run := func(t *testing.T, body string, contentType string, handle func(*gin.Context, *relaycommon.RelayInfo, *http.Response) *types.NewAPIError) map[string]int {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: pricedToolModel,
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: pricedToolModel},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{contentType}},
		}
		require.Nil(t, handle(c, info, resp))
		return billedTools(info)
	}

	native := run(t, string(jsonBody), "application/json", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesHandler(c, info, resp)
		return apiErr
	})
	upgraded := run(t, string(jsonBody), "application/json", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesToChatHandler(c, info, resp)
		return apiErr
	})
	nativeBuffered := run(t, streamBody, "text/event-stream", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesBufferedStreamHandler(c, info, resp)
		return apiErr
	})
	upgradedBuffered := run(t, streamBody, "text/event-stream", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
		return apiErr
	})

	want := map[string]int{
		dto.BuildInToolWebSearchPreview: 1,
		"priced_fn":                     1,
	}
	assert.Equal(t, want, native, "native Responses path")
	assert.Equal(t, want, upgraded, "Chat-to-Responses upgrade path")
	assert.Equal(t, want, nativeBuffered, "native Responses buffered stream")
	assert.Equal(t, want, upgradedBuffered, "Chat-to-Responses buffered stream")
}

// The live stream of the upgrade path is the fourth handler that settles
// billing, and it is the one that never holds the whole answer: it forwards each
// event as it arrives. The same stream as above proves it merges kinds the same
// way, which is the shape a buffered test cannot tell apart from a count of
// zero.
func TestResponsesBillingAgreesOnTheUpgradeStreamPath(t *testing.T) {
	c, info := newResponsesBillingStreamContext(t)
	withPricedFunction(t, "priced_fn")

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	streamBody := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","id":"ws_1","status":"completed"}}`,
		`data: {"type":"response.output_item.done","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"priced_fn","arguments":"{}"}}`,
		`data: {"type":"response.completed","response":{"status":"completed","output":[],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(streamBody)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	_, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, apiErr)

	assert.Equal(t, map[string]int{
		dto.BuildInToolWebSearchPreview: 1,
		"priced_fn":                     1,
	}, billedTools(info), "Chat-to-Responses stream path")
}

// newResponsesBillingStreamContext builds what every stream settlement of the
// upgrade path needs: a request context carrying an id, and the relay info of an
// OpenAI streaming request against the priced test model.
func newResponsesBillingStreamContext(t *testing.T) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(common.RequestIdKey, "responses-billing-stream")
	return c, &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAI,
		IsStream:           true,
		ShouldIncludeUsage: true,
		DisablePing:        true,
		OriginModelName:    pricedToolModel,
		ChannelMeta:        &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: pricedToolModel},
	}
}

// An upstream that fails after it has already delivered output settles through
// its own branch: the delivered output is billed and returned as a usage rather
// than failing the request. The search item arrived before the failure, so it is
// part of what the client received.
func TestResponsesBillingAgreesOnTheUpgradeStreamPathAfterUpstreamFailure(t *testing.T) {
	withPricedFunction(t, "priced_fn")
	c, info := newResponsesBillingStreamContext(t)

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	streamBody := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","id":"ws_1","status":"completed"}}`,
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"hello"}`,
		`data: {"type":"response.failed","response":{"status":"failed","output":[],"usage":{"input_tokens":3,"output_tokens":2,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(streamBody)),
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	usage, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, 5, usage.TotalTokens)

	assert.Equal(t, map[string]int{
		dto.BuildInToolWebSearchPreview: 1,
	}, billedTools(info), "Chat-to-Responses stream path after an upstream failure")
}

// A client that disconnects mid-stream has already been sent the search item, so
// it is billed for it. The upstream body blocks after its one chunk, which keeps
// the scanner from reaching EOF on its own: only the client-gone watch ends the
// stream, which is the branch under test.
func TestResponsesBillingAgreesOnTheUpgradeStreamPathAfterClientGone(t *testing.T) {
	withPricedFunction(t, "priced_fn")
	c, info := newResponsesBillingStreamContext(t)

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	ctx, cancel := context.WithCancel(c.Request.Context())
	t.Cleanup(cancel)
	c.Request = c.Request.WithContext(ctx)
	c.Writer = &cancelAfterWriter{ResponseWriter: c.Writer, needle: "hello", cancel: cancel}

	streamBody := strings.Join([]string{
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"web_search_call","id":"ws_1","status":"completed"}}`,
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"hello"}`,
		``,
	}, "\n")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       &blockingBody{chunk: []byte(streamBody), closed: make(chan struct{})},
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}

	_, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	require.NotNil(t, info.StreamStatus)
	require.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())

	assert.Equal(t, map[string]int{
		dto.BuildInToolWebSearchPreview: 1,
	}, billedTools(info), "Chat-to-Responses stream path after the client left")
}

// The repository's own Azure fixture carries web search calls with no id and no
// call_id, repeated both on their own events and in the terminal answer. Merging
// them by identity alone billed each copy separately (6 instead of 3 against
// master); the merge has to treat the answer as authoritative for a kind.
func TestResponsesBillingCountsToolItemsOncePerAnswer(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const anonymousSearchCall = `{"type":"web_search_call","status":"completed","action":{"type":"search","query":"go"}}`

	// The reverse asymmetry: the stream names its three calls, the answer repeats
	// the same three with the ids stripped. Skipping only the anonymous streamed
	// copies counted these twice, which is the second shape the rule must hold.
	jsonBody := `{"id":"resp_1","object":"response","status":"completed","output":[` +
		strings.Repeat(anonymousSearchCall+",", 3) +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"go"}]}],` +
		`"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13}}`
	streamBody := ""
	for i := 1; i <= 3; i++ {
		streamBody += `data: {"type":"response.output_item.done","output_index":` + strconv.Itoa(i-1) +
			`,"item":{"type":"web_search_call","id":"ws_` + strconv.Itoa(i) + `","status":"completed"}}` + "\n\n"
	}
	streamBody += `data: {"type":"response.completed","response":{"status":"completed","output":[` +
		strings.Repeat(anonymousSearchCall+",", 3) +
		`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"go"}]}],` +
		`"usage":{"input_tokens":10,"output_tokens":3,"total_tokens":13}}}` + "\n\ndata: [DONE]\n\n"

	run := func(t *testing.T, body string, contentType string, handle func(*gin.Context, *relaycommon.RelayInfo, *http.Response) *types.NewAPIError) map[string]int {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		info := &relaycommon.RelayInfo{
			RelayFormat:     types.RelayFormatOpenAI,
			OriginModelName: pricedToolModel,
			ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: pricedToolModel},
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{contentType}},
		}
		require.Nil(t, handle(c, info, resp))
		return billedTools(info)
	}

	// No vendor reader is installed, which is the shape of a bare OpenAI,
	// VolcEngine or Cloudflare channel: the protocol count is the bill.
	native := run(t, jsonBody, "application/json", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesHandler(c, info, resp)
		return apiErr
	})
	nativeBuffered := run(t, streamBody, "text/event-stream", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesBufferedStreamHandler(c, info, resp)
		return apiErr
	})
	upgradedBuffered := run(t, streamBody, "text/event-stream", func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
		return apiErr
	})

	want := map[string]int{dto.BuildInToolWebSearchPreview: 3}
	assert.Equal(t, want, native, "native Responses path")
	assert.Equal(t, want, nativeBuffered, "native Responses buffered stream")
	assert.Equal(t, want, upgradedBuffered, "Chat-to-Responses buffered stream")
}

// Both directions of the asymmetry, at unit level: the answer's copy of a kind
// decides that kind, whether it is the side that carries the identities or the
// side that lacks them.
func TestAccumulateResponsesBillingLetsTheAnswerDecideAKind(t *testing.T) {
	for _, tc := range []struct {
		name   string
		answer []dto.ResponsesOutput
		stream []dto.ResponsesOutput
	}{
		{
			name:   "answer anonymous, stream identified",
			answer: []dto.ResponsesOutput{{Type: dto.BuildInCallWebSearchCall}},
			stream: []dto.ResponsesOutput{{Type: dto.BuildInCallWebSearchCall, ID: "ws_1"}},
		},
		{
			name:   "answer identified, stream anonymous",
			answer: []dto.ResponsesOutput{{Type: dto.BuildInCallWebSearchCall, ID: "ws_1"}},
			stream: []dto.ResponsesOutput{{Type: dto.BuildInCallWebSearchCall}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}
			AccumulateResponsesBilling(info, tc.answer, tc.stream, nil)
			assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview].CallCount,
				"one call reported by both sources bills once")
		})
	}
}

// A terminal frame may repeat a completed image without its payload. The
// streamed copy is then the only billable one, so the image merge may not treat
// the answer's stripped copy as covering it.
func TestResponsesBillingBillsStreamedImageWhoseAnswerCopyIsStripped(t *testing.T) {
	info := &relaycommon.RelayInfo{OriginModelName: pricedToolModel}

	AccumulateResponsesBilling(info,
		[]dto.ResponsesOutput{
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed"},
		},
		[]dto.ResponsesOutput{
			{Type: dto.ResponsesOutputTypeImageGenerationCall, ID: "img_1", Status: "completed", Result: "base64-a"},
		},
		nil,
	)

	require.Contains(t, info.ResponsesUsageInfo.BuiltInTools, dto.BuildInToolImageGeneration)
	assert.Equal(t, 1, info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolImageGeneration].CallCount,
		"the completed payload the stream proved is billed")
}
