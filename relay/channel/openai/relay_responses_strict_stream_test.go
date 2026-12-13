package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newOpenAIResponsesStrictStreamContext(t *testing.T, stream string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo) {
	t.Helper()
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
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
	_, _ = OaiResponsesStreamHandler(c, info, resp)
	return recorder, info
}

// responsesTerminalEvent is one typed terminal event of the Responses protocol.
func responsesTerminalEvent(eventType string, status string, extra string) string {
	response := `{"status":` + status
	if extra != "" {
		response += "," + extra
	}
	response += "}"
	return openAIEvent(`{"type":"` + eventType + `","response":` + response + `}`)
}

// TestOaiResponsesStreamHandlerStrictTerminalOutcomes covers the typed
// terminals of the Responses protocol under the strict requirement: completed
// ends the stream as a success, failed is the failure the upstream announced,
// cancelled is a cancellation rather than a failure, and a stream that only
// sent a delta before [DONE] was cut short even though the marker arrived. The
// lane closes that last stream itself with response.failed, so the terminal is
// the one it wrote: the status reads failed and the stream stays incomplete,
// which is what the consume log and the health sample count.
func TestOaiResponsesStreamHandlerStrictTerminalOutcomes(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name           string
		stream         string
		wantComplete   bool
		wantFailed     bool
		wantIncomplete bool
		wantOutcome    perfmetrics.Outcome
	}{
		{
			name: "completed",
			stream: openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`) +
				responsesTerminalEvent("response.completed", `"completed"`, `"usage":{"input_tokens":2,"output_tokens":1,"total_tokens":3}`) +
				openAIEvent("[DONE]"),
			wantComplete: true,
			wantOutcome:  perfmetrics.OutcomeSuccess,
		},
		{
			name: "failed",
			stream: openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`) +
				responsesTerminalEvent("response.failed", `"failed"`, `"error":{"code":"server_error","message":"boom"}`) +
				openAIEvent("[DONE]"),
			wantFailed:     true,
			wantIncomplete: true,
			wantOutcome:    perfmetrics.OutcomeFailure,
		},
		{
			name: "cancelled",
			stream: openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`) +
				responsesTerminalEvent("response.cancelled", `"cancelled"`, "") +
				openAIEvent("[DONE]"),
			wantIncomplete: true,
			wantOutcome:    perfmetrics.OutcomeIgnored,
		},
		{
			name:           "truncated after a delta with done",
			stream:         openAIEvent(`{"type":"response.output_text.delta","delta":"hello"}`) + openAIEvent("[DONE]"),
			wantFailed:     true,
			wantIncomplete: true,
			wantOutcome:    perfmetrics.OutcomeFailure,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder, info := newOpenAIResponsesStrictStreamContext(t, tc.stream)

			require.NotNil(t, info.StreamStatus)
			// The strict requirement is declared before the first frame and
			// survives the terminal the lane writes itself.
			assert.True(t, info.StreamStatus.OutcomeSnapshot().TerminalRequired)
			assert.False(t, info.StreamStatus.MissingTerminal(),
				"every stream here ends on a terminal the client read")
			assert.Equal(t, tc.wantComplete, info.StreamStatus.Complete())
			assert.Equal(t, tc.wantFailed, info.StreamStatus.ResponseFailed())
			assert.Equal(t, tc.wantIncomplete, info.StreamStatus.IncompleteEnd())
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
			assert.Contains(t, recorder.Body.String(), "event: ", "the events reach the client as they arrive")
		})
	}
}

// TestOaiResponsesStreamHandlerDeclaresTheStrictTerminalBeforeTheFirstFrame
// repeats the declaration check on the Responses adaptor: an upstream that
// sends no frame still leaves the requirement recorded. A stream that sent
// nothing at all has nothing for the client to read, so the lane closes it with
// the same failure frame a stream cut short mid-answer gets.
func TestOaiResponsesStreamHandlerDeclaresTheStrictTerminalBeforeTheFirstFrame(t *testing.T) {
	gin.SetMode(gin.TestMode)

	recorder, info := newOpenAIResponsesStrictStreamContext(t, "")

	require.NotNil(t, info.StreamStatus)
	assert.True(t, info.StreamStatus.OutcomeSnapshot().TerminalRequired)
	assert.True(t, info.StreamStatus.ResponseFailed())
	assert.True(t, info.StreamStatus.IncompleteEnd())
	assert.False(t, info.StreamStatus.Complete())
	assert.Contains(t, recorder.Body.String(), responsesTruncatedStreamMessage)
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}
