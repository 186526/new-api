package openai

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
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

// The native Responses path and the Chat-to-Responses upgrade must bill the
// same answer identically; the upgrade used to count nothing at all.
func TestResponsesBillingAgreesBetweenNativeAndUpgradePaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	withPricedFunction(t, "priced_fn")

	body, err := common.Marshal(map[string]any{
		"id":     "resp_1",
		"object": "response",
		"status": "completed",
		"output": []map[string]any{
			{"type": dto.BuildInCallWebSearchCall},
			{"type": dto.BuildInCallFileSearchCall},
			{"type": dto.BuildInCallFunctionCall, "name": "priced_fn"},
			{"type": dto.ResponsesOutputTypeImageGenerationCall, "id": "img_1", "status": "completed", "result": "base64-a"},
			{"type": "message", "role": "assistant", "content": []map[string]any{{"type": "output_text", "text": "ok"}}},
		},
		"usage": map[string]any{"input_tokens": 3, "output_tokens": 2, "total_tokens": 5},
	})
	require.NoError(t, err)

	run := func(t *testing.T, handle func(*gin.Context, *relaycommon.RelayInfo, *http.Response) *types.NewAPIError) map[string]int {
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
			Body:       io.NopCloser(bytes.NewReader(body)),
			Header:     http.Header{"Content-Type": []string{"application/json"}},
		}
		require.Nil(t, handle(c, info, resp))
		return billedTools(info)
	}

	native := run(t, func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesHandler(c, info, resp)
		return apiErr
	})
	upgraded := run(t, func(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) *types.NewAPIError {
		_, apiErr := OaiResponsesToChatHandler(c, info, resp)
		return apiErr
	})

	want := map[string]int{
		dto.BuildInToolWebSearchPreview: 1,
		dto.BuildInToolFileSearch:       1,
		"priced_fn":                     1,
		dto.BuildInToolImageGeneration:  1,
	}
	assert.Equal(t, want, native, "native Responses path")
	assert.Equal(t, want, upgraded, "Chat-to-Responses upgrade path")
}
