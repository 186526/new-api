package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A hosted-tool block the Responses protocol cannot represent ends the stream
// under the safe and strict tool loss policies. The handler must stop reading
// there: its terminal error and response.failed events are already written, so
// any later frame would deliver content after the failure and no finalization
// could close the response a second time.
func TestClaudeResponsesStreamStopsAfterHostedToolFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	// code_execution has no Responses hosted-tool mapping. The text delta that
	// follows would be forwarded if the handler only skipped the bounded frame.
	stream := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"code_execution","input":{}}}`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"leaked text"}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"message_stop"}`,
	}, "\n\n") + "\n\n"

	for _, policy := range []types.ConversionLossPolicy{types.ConversionLossPolicySafe, types.ConversionLossPolicyStrict} {
		t.Run(string(policy), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			info := &relaycommon.RelayInfo{
				OriginModelName: "claude-test",
				RelayFormat:     types.RelayFormatOpenAIResponses,
				IsStream:        true,
				DisablePing:     true,
				ChannelMeta: &relaycommon.ChannelMeta{
					UpstreamModelName:    "claude-test",
					ChannelOtherSettings: dto.ChannelOtherSettings{ToolLossPolicy: string(policy)},
				},
			}

			usage, apiErr := ClaudeResponsesStreamHandler(c, &http.Response{
				StatusCode: http.StatusOK,
				Header:     make(http.Header),
				Body:       io.NopCloser(strings.NewReader(stream)),
			}, info)
			require.Nil(t, apiErr)
			// The partial upstream usage stays billable on a protocol-level failure.
			require.NotNil(t, usage)

			body := recorder.Body.String()
			require.Contains(t, body, `event: response.failed`)

			// Nothing may follow the terminal failure.
			failedAt := strings.Index(body, "event: response.failed")
			require.GreaterOrEqual(t, failedAt, 0)
			after := body[failedAt+len("event: response.failed"):]
			assert.NotContains(t, after, "response.output_text.delta", "content was streamed after the terminal failure")
			assert.NotContains(t, after, "response.output_text.done")
			assert.NotContains(t, after, "response.output_item.done")
			assert.NotContains(t, after, "response.completed")
			assert.NotContains(t, after, "leaked text")

			// The client saw response.failed, so every consumer of StreamStatus
			// must see a failure too: the request log writes status="error", the
			// request policy records stream_not_successful, the health sample is
			// a failure and the model rate limiter skips the success quota.
			// Stopping with a nil error would leave all four reading success.
			require.NotNil(t, info.StreamStatus)
			assert.True(t, info.StreamStatus.ResponseFailed())
			assert.Equal(t, "failed", info.StreamStatus.ResponseOutcome())
			assert.Greater(t, info.StreamStatus.ErrorCount, 0)
			assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(nil, info, nil))
		})
	}
}

// A hosted tool whose mapping does exist must keep the ordinary path alive, so
// the termination above is specific to the unmappable block rather than a
// blanket stop on hosted tools. The call starts and the stream ends before any
// result block arrives, which the Responses mapping reports as an incomplete
// response rather than a completed one.
func TestClaudeResponsesStreamKeepsMappableHostedToolRunning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	stream := strings.Join([]string{
		`data: {"type":"message_start","message":{"id":"msg_1","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":4,"output_tokens":0}}}`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"server_tool_use","id":"srvtoolu_1","name":"web_search","input":{"type":"search","query":"golang"}}}`,
		`data: {"type":"content_block_stop","index":0}`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}}`,
		`data: {"type":"message_stop"}`,
	}, "\n\n") + "\n\n"

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	info := &relaycommon.RelayInfo{
		OriginModelName: "claude-test",
		RelayFormat:     types.RelayFormatOpenAIResponses,
		IsStream:        true,
		DisablePing:     true,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName:    "claude-test",
			ChannelOtherSettings: dto.ChannelOtherSettings{ToolLossPolicy: string(types.ConversionLossPolicyStrict)},
		},
	}

	_, apiErr := ClaudeResponsesStreamHandler(c, &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       io.NopCloser(strings.NewReader(stream)),
	}, info)
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.NotContains(t, body, "event: response.failed")
	assert.Contains(t, body, "event: response.web_search_call")
	assert.Contains(t, body, "event: response.incomplete")
}
