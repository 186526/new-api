package claude

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// responsesFailedFrame is the Responses protocol failure terminal, which is the
// frame the Claude bridge writes when it closes a stream the upstream left open.
const responsesFailedFrame = "event: response.failed"

// TestClaudeResponsesBridgeClosesATruncatedStream pins the answer a Claude
// stream cut before message_stop gets. The bridge writes response.failed into
// the still-open stream and returns the upstream's usage with no error, so the
// request settles instead of being refunded; the status keeps the failure, so
// the consume log, the request policy and the health sample count it.
func TestClaudeResponsesBridgeClosesATruncatedStream(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stream := claudeTextChunk("hello") + claudeEvent("done", "[DONE]")

	recorder, info := newClaudeStrictStreamContext(t, types.RelayFormatOpenAIResponses, stream)

	require.NotNil(t, info.StreamStatus)
	body := recorder.Body.String()
	assert.Contains(t, body, responsesFailedFrame, "the client is told the answer stopped early: %q", body)
	assert.Contains(t, body, claudeTruncatedStreamMessage)
	assert.NotContains(t, body, "event: response.completed",
		"a stream the upstream never completed is not reported as complete")

	assert.True(t, info.StreamStatus.ResponseFailed())
	assert.False(t, info.StreamStatus.DeliveredTerminal(), "a failed stream was not a delivered answer")
	assert.True(t, info.StreamStatus.IncompleteEnd(), "the truncated stream still counts as a failure")
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}

// TestClaudeResponsesBridgeTruncationPredicateExcludesADepartedClient pins the
// one shape a truncation is not closed for: the client is gone, so no frame can
// reach it.
func TestClaudeResponsesBridgeTruncationPredicateExcludesADepartedClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	status.SetEndReason(relaycommon.StreamEndReasonClientGone, nil)

	assert.True(t, status.MissingTerminal())
	assert.False(t, claudeResponsesStreamTruncated(c, status))
}

// TestClaudeResponsesBridgeDoesNotWriteAfterAWriteFailure pins that a stream
// whose writes already failed closes no further frame: the frame would fail the
// same way and cannot reach the client.
func TestClaudeResponsesBridgeTruncationPredicateExcludesRecordedWriteFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	writeFailed := relaycommon.NewStreamStatus()
	writeFailed.RequireProtocolTerminal()
	writeFailed.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
	writeFailed.SetCancelSource(relaycommon.StreamCancelSourceWriteError)

	assert.True(t, writeFailed.MissingTerminal())
	assert.False(t, claudeResponsesStreamTruncated(c, writeFailed))

	// The same stream shape without the recorded write failure is exactly the
	// truncation the bridge closes.
	intact := relaycommon.NewStreamStatus()
	intact.RequireProtocolTerminal()
	intact.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)

	assert.True(t, intact.MissingTerminal())
	assert.True(t, claudeResponsesStreamTruncated(c, intact))
}
