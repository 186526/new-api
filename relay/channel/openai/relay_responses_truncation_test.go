package openai

import (
	"context"
	"errors"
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

func runResponsesTruncationStream(t *testing.T, ctx context.Context, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, *dto.Usage, *types.NewAPIError) {
	t.Helper()
	oldMode, oldTimeout := gin.Mode(), constant.StreamingTimeout
	gin.SetMode(gin.TestMode)
	constant.StreamingTimeout = 30
	t.Cleanup(func() {
		gin.SetMode(oldMode)
		constant.StreamingTimeout = oldTimeout
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)
	usage, apiErr := OaiResponsesStreamHandler(c, info, resp)
	return recorder, info, usage, apiErr
}

// TestOaiResponsesStreamHandlerReportsTheTruncation pins the answer a truncated
// Responses stream gets. The lane closes it the way the Gemini Responses lane
// does: response.failed is written into the still-open stream, the handler
// returns the usage it settled with no error, and the failure stays on the
// status so the consume log, the request policy and the health sample read it.
// A terminal the upstream did send stays what the stream has: failed,
// incomplete and cancelled are results the upstream announced, not truncations.
func TestOaiResponsesStreamHandlerReportsTheTruncation(t *testing.T) {
	delta := openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`)
	for _, tc := range []struct {
		name      string
		stream    string
		truncated bool
	}{
		{
			name:      "created and a delta then EOF",
			stream:    openAIEvent(`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`) + delta,
			truncated: true,
		},
		{
			name:      "created then EOF with no delta",
			stream:    openAIEvent(`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`),
			truncated: true,
		},
		{
			name:      "the done marker alone",
			stream:    openAIEvent("[DONE]"),
			truncated: true,
		},
		{
			name:      "a delta then the done marker",
			stream:    delta + openAIEvent("[DONE]"),
			truncated: true,
		},
		{
			name: "the completed terminal",
			stream: delta + responsesTerminalEvent("response.completed", `"completed"`,
				`"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}`),
		},
		{
			name:   "the done alias of the completed terminal",
			stream: delta + responsesTerminalEvent("response.done", `"completed"`, ""),
		},
		{
			name:   "the failed terminal",
			stream: delta + responsesTerminalEvent("response.failed", `"failed"`, `"error":{"code":"server_error","message":"boom"}`),
		},
		{
			name: "the incomplete terminal naming an output limit",
			stream: delta + responsesTerminalEvent("response.incomplete", `"incomplete"`,
				`"incomplete_details":{"reason":"max_output_tokens"}`),
		},
		{
			name:   "the cancelled terminal",
			stream: delta + responsesTerminalEvent("response.cancelled", `"cancelled"`, ""),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info, usage, apiErr := runResponsesTruncationStream(t, context.Background(), tc.stream)

			require.NotNil(t, usage, "the observed usage reaches the settlement")
			require.NotNil(t, info.StreamStatus)
			require.NotNil(t, recorder)
			body := recorder.Body.String()

			// The handler never reports a truncated stream as an error: an error
			// return is what the controller refunds, and this lane settles what
			// the upstream produced.
			require.Nil(t, apiErr)
			assert.Equal(t, strings.Contains(tc.stream, `"delta":"hello"`), strings.Contains(body, "hello"),
				"the deltas the upstream sent reached the client")

			if !tc.truncated {
				assert.NotContains(t, body, responsesTruncatedStreamMessage,
					"a result the upstream announced is not closed a second time")
				assert.True(t, info.StreamStatus.Observation().DownstreamTerminalFlushed,
					"the upstream's own terminal reached the client")
				assert.False(t, info.StreamStatus.MissingTerminal())
				return
			}

			assert.Contains(t, body, "event: response.failed",
				"the client is told the answer stopped early: %q", body)
			assert.Contains(t, body, `"type":"response.failed"`)
			assert.NotContains(t, body, "response.completed", "a truncated stream is not reported as complete")

			assert.True(t, info.StreamStatus.ResponseFailed(), "the failure stays on the status for the log and the metrics")
			assert.False(t, info.StreamStatus.DeliveredTerminal(), "a failed stream was not a delivered answer")
			assert.True(t, info.StreamStatus.Observation().DownstreamTerminalFlushed,
				"the failure frame was the frame that ended the answer at the client")
			assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
		})
	}
}

// TestOaiResponsesStreamHandlerKeepsTheChargeOfATruncatedStream pins that the
// settlement runs before the lane records the failure: Finish bills the prompt
// of a started stream unless the status already reads failed, so a failure
// marked first would silently drop the prompt charge.
func TestOaiResponsesStreamHandlerKeepsTheChargeOfATruncatedStream(t *testing.T) {
	_, info, usage, apiErr := runResponsesTruncationStream(t, context.Background(),
		openAIEvent(`{"type":"response.created","response":{"id":"resp_1","status":"in_progress"}}`))

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.ResponseFailed())
	assert.Equal(t, 10, usage.PromptTokens, "the prompt of a started stream stays charged")
	assert.Equal(t, 10, usage.TotalTokens)
}

// responsesRefusingFrameWriter accepts the frames the upstream sent and refuses
// the one the lane writes to close the stream, which is a client that
// disconnected between the context check and the failure frame.
type responsesRefusingFrameWriter struct {
	*httptest.ResponseRecorder
	refused bool
}

func (w *responsesRefusingFrameWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), "response.failed") {
		w.refused = true
		return 0, errors.New("downstream write refused")
	}
	return w.ResponseRecorder.Write(p)
}

// TestOaiResponsesStreamHandlerReportsAFrameItCouldNotWrite pins the fate of a
// stream whose failure frame is refused by the writer: the lane marked the
// stream failed before the attempt, so the request is a failure even though the
// client read nothing of it, and the metrics must not show a clean stream.
func TestOaiResponsesStreamHandlerReportsAFrameItCouldNotWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	writer := &responsesRefusingFrameWriter{ResponseRecorder: httptest.NewRecorder()}
	c, _ := gin.CreateTestContext(writer)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`))),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAIResponses,
		IsStream:    true,
		DisablePing: true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := OaiResponsesStreamHandler(c, info, resp)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	assert.True(t, writer.refused, "the writer refused the failure frame")
	assert.NotContains(t, writer.Body.String(), "response.failed")
	assert.True(t, info.StreamStatus.ResponseFailed(), "the stream is failed whether or not the frame reached the client")
	assert.False(t, info.StreamStatus.Observation().DownstreamTerminalFlushed)
	assert.Equal(t,
		perfmetrics.OutcomeFailure,
		perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil),
		"a failed stream whose frame was lost is not a clean stream")
}

// TestOaiResponsesStreamHandlerKeepsADepartedClientChangingTheCharge pins the
// one shape a truncation is not reported for: the client is gone, so no frame
// can reach it and the reservation settles for what the upstream produced.
func TestOaiResponsesStreamHandlerKeepsADepartedClientChangingTheCharge(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	recorder, info, usage, apiErr := runResponsesTruncationStream(t, ctx,
		openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`))

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	assert.Empty(t, recorder.Body.String(), "a client that left reads no frame")
	assert.False(t, info.StreamStatus.ResponseFailed(), "the cancelled rule decides this request, not a failure")
	assert.True(t, info.StreamStatus.MissingTerminal())
	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(ctx, info, nil))
}

// TestOaiResponsesStreamHandlerKeepsAChargedAnswerAfterATransportBreak pins the
// other side of the rule: a terminal the client already read is never written
// over as a failure, whatever the transport did afterwards.
func TestOaiResponsesStreamHandlerKeepsAChargedAnswerAfterATransportBreak(t *testing.T) {
	stream := openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`) +
		responsesTerminalEvent("response.completed", `"completed"`,
			`"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}`)

	recorder, info, usage, apiErr := runResponsesTruncationStream(t, context.Background(), stream)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	assert.NotContains(t, recorder.Body.String(), responsesTruncatedStreamMessage)
	assert.True(t, info.StreamStatus.DeliveredTerminal())
	assert.False(t, info.StreamStatus.MissingTerminal())
	assert.Equal(t, 3, usage.TotalTokens)
}
