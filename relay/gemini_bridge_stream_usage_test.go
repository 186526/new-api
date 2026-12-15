package relay

import (
	"bufio"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// geminiBridgeStreamModel is the model the fixtures below address. Its name
// carries no modifier, so the request conversion adds nothing to it.
const geminiBridgeStreamModel = "Qwen/Qwen3-8B"

// bridgedGeminiRequestEstimate is the local token estimate the wiring below
// records on the attempt. It appears nowhere in the upstream fixtures.
const bridgedGeminiRequestEstimate = 137

// geminiBridgeChatStream builds the upstream chat answer a bridged Gemini
// stream relays. When withUsage is set it ends the way an upstream answers a
// request that asked for usage: a concluding chunk, then a chunk carrying the
// numbers and no choices. The numbers are deliberately unlike any request
// estimate, so a frame that reports them cannot be reporting a local guess.
func geminiBridgeChatStream(withUsage bool) string {
	stream := `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"` + geminiBridgeStreamModel + `","choices":[{"index":0,"delta":{"content":"ok"}}]}` + "\n\n" +
		`data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"` + geminiBridgeStreamModel + `","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"
	if withUsage {
		stream += `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","model":"` + geminiBridgeStreamModel + `","choices":[],"usage":{"prompt_tokens":41,"completion_tokens":7,"total_tokens":48}}` + "\n\n"
	}
	return stream + "data: [DONE]\n\n"
}

// bridgedGeminiStreamCase serves a real HTTP gateway whose handler runs
// GeminiHelper on a Moonshot channel. Moonshot's adaptor has no Gemini entry,
// so the bridge converts the request into its chat body and the answer back
// into generateContent frames. The test reads what the client actually
// received.
func bridgedGeminiStreamCase(t *testing.T, upstreamStream string) (*httptest.Server, *[]string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousBatch, previousLog := common.BatchUpdateEnabled, common.LogConsumeEnabled
	common.BatchUpdateEnabled, common.LogConsumeEnabled = true, false
	t.Cleanup(func() { common.BatchUpdateEnabled, common.LogConsumeEnabled = previousBatch, previousLog })

	var bodies []string
	var mutex sync.Mutex
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		mutex.Lock()
		bodies = append(bodies, string(body))
		mutex.Unlock()
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, upstreamStream)
	}))
	t.Cleanup(upstream.Close)
	restoreStreamingTimeout := setStreamingTimeoutForBridge(t)
	t.Cleanup(restoreStreamingTimeout)

	engine := gin.New()
	engine.POST("/v1beta/models/*rest", func(c *gin.Context) {
		common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeMoonshot)
		common.SetContextKey(c, constant.ContextKeyChannelId, 1)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, upstream.URL)
		common.SetContextKey(c, constant.ContextKeyChannelKey, "fixture-key")
		common.SetContextKey(c, constant.ContextKeyOriginalModel, geminiBridgeStreamModel)
		request := &dto.GeminiChatRequest{
			Contents: []dto.GeminiChatContent{{Role: "user", Parts: []dto.GeminiPart{{Text: "ping"}}}},
		}
		info := relaycommon.GenRelayInfoGemini(c, request)
		// The relay records its own request estimate on the attempt before any
		// upstream answer exists (relay/request_billing.go). It is a local
		// tokenizer pass, and it is what a bridge with no real usage once
		// reported as if the upstream had sent it. The value is deliberately
		// unlike every number in the fixture, so a frame carrying it is
		// recognisable as the estimate rather than a report.
		info.SetEstimatePromptTokens(bridgedGeminiRequestEstimate)
		if apiErr := GeminiHelper(c, info); apiErr != nil {
			c.JSON(apiErr.StatusCode, apiErr)
		}
	})
	gateway := httptest.NewServer(engine)
	t.Cleanup(gateway.Close)
	return gateway, &bodies
}

// readGeminiStreamFrames reads every data payload the client received. A
// comment frame, which the keepalive writes, is skipped.
func readGeminiStreamFrames(t *testing.T, body io.Reader) []dto.GeminiChatResponse {
	t.Helper()
	var frames []dto.GeminiChatResponse
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		payload, found := strings.CutPrefix(line, "data:")
		if !found {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var frame dto.GeminiChatResponse
		require.NoError(t, json.Unmarshal([]byte(payload), &frame), "frame: %s", payload)
		frames = append(frames, frame)
	}
	require.NoError(t, scanner.Err())
	return frames
}

// TestBridgedGeminiStreamReportsTheUpstreamTokenCounts is the acceptance case:
// a Gemini client on an OpenAI-protocol channel reads the upstream's own
// candidatesTokenCount, not the relay's request estimate.
//
// The two defects this pins are on opposite sides of the bridge. The request
// half never asked the upstream for usage, so a real upstream sent none. The
// response half stripped the numbers off the only two chunks that could have
// carried them, because the Chat lane decided from the client's stream_options
// — a member a Gemini client cannot send.
func TestBridgedGeminiStreamReportsTheUpstreamTokenCounts(t *testing.T) {
	gateway, bodies := bridgedGeminiStreamCase(t, geminiBridgeChatStream(true))

	response, err := http.Post(gateway.URL+"/v1beta/models/"+geminiBridgeStreamModel+":streamGenerateContent",
		"application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)

	frames := readGeminiStreamFrames(t, response.Body)
	require.NotEmpty(t, frames, "the client must read Gemini frames")

	last := frames[len(frames)-1]
	assert.Equal(t, 7, last.UsageMetadata.CandidatesTokenCount,
		"the last frame must carry the upstream's own completion token count")
	assert.Equal(t, 41, last.UsageMetadata.PromptTokenCount,
		"the last frame must carry the upstream's own prompt token count")
	assert.Equal(t, 48, last.UsageMetadata.TotalTokenCount,
		"the last frame must carry the upstream's own total")

	require.Len(t, *bodies, 1)
	assert.Contains(t, (*bodies)[0], `"include_usage":true`,
		"the bridged request must ask the upstream for its usage numbers")
}

// TestBridgedGeminiStreamInventsNoUsageWhenTheUpstreamReportsNone is the
// reverse case. An upstream that reports no usage leaves the bridge with
// nothing to relay, and the frame must say so: it must not present the relay's
// request estimate as a token count the upstream never sent. The estimate is
// set to a value unlike anything in the fixture, so a frame carrying it is
// recognisable.
func TestBridgedGeminiStreamInventsNoUsageWhenTheUpstreamReportsNone(t *testing.T) {
	gateway, _ := bridgedGeminiStreamCase(t, geminiBridgeChatStream(false))

	response, err := http.Post(gateway.URL+"/v1beta/models/"+geminiBridgeStreamModel+":streamGenerateContent",
		"application/json", strings.NewReader("{}"))
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)

	frames := readGeminiStreamFrames(t, response.Body)
	require.NotEmpty(t, frames, "the client must read Gemini frames")

	last := frames[len(frames)-1]
	assert.Zero(t, last.UsageMetadata.CandidatesTokenCount,
		"the upstream reported no completion count, so the frame must report none")
	assert.Zero(t, last.UsageMetadata.PromptTokenCount,
		"the upstream reported no prompt count, so the frame must report none")
	assert.Zero(t, last.UsageMetadata.TotalTokenCount,
		"the upstream reported no total, so the frame must report none")

	for index, frame := range frames {
		assert.NotEqual(t, bridgedGeminiRequestEstimate, frame.UsageMetadata.PromptTokenCount,
			"frame %d reports the relay's own request estimate as an upstream token count", index)
		assert.NotEqual(t, bridgedGeminiRequestEstimate, frame.UsageMetadata.TotalTokenCount,
			"frame %d reports the relay's own request estimate as an upstream token count", index)
	}
}
