package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/hookjs"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func streamStatusFromLog(t *testing.T, status *relaycommon.StreamStatus) map[string]any {
	t.Helper()
	return streamStatusFromLogWithContext(t, nil, status)
}

func streamStatusFromLogWithContext(t *testing.T, ctx *gin.Context, status *relaycommon.StreamStatus) map[string]any {
	t.Helper()
	other := model.NewLogOther()
	appendStreamStatus(ctx, &relaycommon.RelayInfo{IsStream: true, StreamStatus: status}, other)
	snapshot := other.Snapshot()
	value, ok := snapshot["stream_status"]
	require.True(t, ok, "stream status is missing from the log")
	result, ok := value.(map[string]any)
	require.True(t, ok, "stream status is not a map")
	return result
}

func TestAppendStreamStatus_StrictTerminalMissingIsAnError(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "error", logged["status"])
	assert.Equal(t, true, logged["missing_terminal"])
	assert.Equal(t, true, logged["terminal_required"])
}

func TestAppendStreamStatus_StrictTerminalSeenIsOK(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	status.MarkCompleted()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "ok", logged["status"])
	assert.Equal(t, false, logged["missing_terminal"])
}

func TestAppendStreamStatus_LooseTerminalKeepsDoneOK(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.RequireTerminal()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "ok", logged["status"])
	assert.NotContains(t, logged, "missing_terminal")
}

// TestAppendStreamStatus_LooseTerminalBareEOFIsAnError is the chat lane's other
// end: the lane declared the loose expectation, the upstream never said it was
// over, and the classifier reads that as failed. The log must not call the same
// stream ok while the performance sample is a failure.
func TestAppendStreamStatus_LooseTerminalBareEOFIsAnError(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.RequireTerminal()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "error", logged["status"])
	assert.NotContains(t, logged, "missing_terminal", "the loose expectation has no protocol terminal to miss")
	assert.NotContains(t, logged, "terminal_required")
}

func TestAppendStreamStatus_ObservationFields(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.MarkCompleted()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	status.ObserveReceivedBytes(4096)
	status.ObserveFlushedTotal(2048)
	status.ObserveEvent("message_delta")
	status.MarkUpstreamTerminal("message_stop")
	status.MarkDownstreamTerminalFlushed()
	status.SetCancelSource(relaycommon.StreamCancelSourceClientContext)
	status.SetUsageSource(relaycommon.StreamUsageSourceUpstream)

	logged := streamStatusFromLog(t, status)
	assert.EqualValues(t, 4096, logged["received_bytes"])
	assert.EqualValues(t, 2048, logged["flushed_bytes"])
	assert.Equal(t, "message_delta", logged["last_event"])
	assert.Equal(t, "message_stop", logged["upstream_terminal"])
	assert.Equal(t, true, logged["downstream_terminal_flushed"])
	assert.Equal(t, "client_context", logged["cancel_source"])
	assert.Equal(t, "upstream", logged["usage_source"])
}

func TestAppendStreamStatus_EmptyObservationAddsNoFields(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)

	logged := streamStatusFromLog(t, status)
	assert.NotContains(t, logged, "received_bytes")
	assert.NotContains(t, logged, "flushed_bytes")
	assert.NotContains(t, logged, "last_event")
	assert.NotContains(t, logged, "upstream_terminal")
	assert.NotContains(t, logged, "downstream_terminal_flushed")
	assert.NotContains(t, logged, "cancel_source")
	assert.NotContains(t, logged, "usage_source")
}

func localCountContext(t *testing.T) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	common.SetContextKey(c, constant.ContextKeyLocalCountTokens, true)
	return c
}

func TestAppendStreamStatus_LocalCountOverridesUpstreamUsage(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.MarkCompleted()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	status.MarkUpstreamUsage()

	logged := streamStatusFromLogWithContext(t, localCountContext(t), status)
	assert.Equal(t, "local", logged["usage_source"])
}

func TestAppendStreamStatus_UpstreamUsageWhenNotCountedLocally(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.MarkCompleted()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	status.MarkUpstreamUsage()

	logged := streamStatusFromLogWithContext(t, contextWithoutLocalCount(t), status)
	assert.Equal(t, "upstream", logged["usage_source"])
}

func contextWithoutLocalCount(t *testing.T) *gin.Context {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	return c
}

func TestAppendStreamStatus_HandlingFailureIsLoggedAsError(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.MarkCompleted()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	status.MarkHandlingFailed()

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "error", logged["status"])
	assert.Equal(t, true, logged["handling_failed"])
}

// TestStreamStatus_BareEOFAgreesWithThePolicy pins the shape a dropped
// upstream connection leaves on a chat lane: it declared RequireTerminal, sent
// its chunks and ended on EOF, so no typed terminal and no outcome was ever
// recorded. The consume log and the request policy must both call that a
// failure; a log that says "ok" while the policy stops the request is a
// disagreement the shared predicate forbids.
func TestStreamStatus_BareEOFAgreesWithThePolicy(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.RequireTerminal()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "error", logged["status"])

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	MarkRequestPolicySuccess(c, status)
	assert.False(t, RequestPolicy(c).Successful, "the policy must agree with the consume log")
}

// TestAppendStreamStatus_NamesAFailureAfterDelivery covers the one shape both
// lanes record without failing: the client already read the frame ending the
// answer and the handler failed afterwards. The stream is not an error, because
// nothing it lost could still reach the client, but the log names the failure so
// it does not disappear.
func TestAppendStreamStatus_NamesAFailureAfterDelivery(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.MarkCompleted()
	status.MarkDownstreamTerminalFlushed()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	status.MarkHandlingFailed()

	logged := streamStatusFromLog(t, status)
	assert.Equal(t, "ok", logged["status"], "the delivered answer is not an error")
	assert.NotContains(t, logged, "handling_failed", "the failure is not part of the result")
	assert.Equal(t, true, logged["handling_failed_after_delivery"])
}

// TestAppendStreamStatusPublishesWhenOnlyTheUpstreamStreamed pins the gate moved
// off RelayInfo.IsStream. Both callers of the folded Responses stream run with
// IsStream false because the client reads one JSON body, yet the upstream was an
// event stream this relay read to its end.
func TestAppendStreamStatusPublishesWhenOnlyTheUpstreamStreamed(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	status.RequireProtocolTerminal()
	status.MarkCompleted()
	status.SetEndReason(relaycommon.StreamEndReasonDone, nil)

	other := model.NewLogOther()
	appendStreamStatus(nil, &relaycommon.RelayInfo{IsStream: false, StreamStatus: status}, other)
	value, ok := other.Snapshot()["stream_status"]
	require.True(t, ok, "the upstream ended a stream this relay consumed, so the log must say how")
	logged := value.(map[string]any)
	assert.Equal(t, "ok", logged["status"])
	assert.Equal(t, string(relaycommon.StreamEndReasonDone), logged["end_reason"])
}

// TestAppendStreamStatusSkipsALaneWithoutAStatus is the other half of the gate:
// a request that never read an upstream stream builds no StreamStatus, and the
// consume-log payload must stay as it was. Matching on the status alone is what
// keeps the field off every non-stream lane in the fleet.
func TestAppendStreamStatusSkipsALaneWithoutAStatus(t *testing.T) {
	other := model.NewLogOther()
	other.SetPublic("model_ratio", 1.0)
	appendStreamStatus(nil, &relaycommon.RelayInfo{IsStream: false}, other)

	_, ok := other.Snapshot()["stream_status"]
	assert.False(t, ok, "a lane that never built a status must publish no stream_status")
	assert.Equal(t, 1.0, other.Snapshot()["model_ratio"], "the rest of the payload is untouched")
}

func TestAttachHookObservationPublishesTheNoteAndKeepsTagsAdminOnly(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Set(hookjs.ContextKeyObservation, "slow upstream")
	c.Set(hookjs.ContextKeyObservationTags, map[string]string{"finish": "length"})

	other := model.NewLogOther()
	attachHookObservation(c, other)
	logged := other.Snapshot()
	assert.Equal(t, "slow upstream", logged["newapi_hook_observation"])
	assert.NotContains(t, logged, "newapi_hook_observation_tags")
	admin, ok := logged["admin_info"].(map[string]any)
	require.True(t, ok, "the tags must live under admin_info")
	assert.Equal(t, map[string]string{"finish": "length"}, admin["newapi_hook_observation_tags"])
}

func TestAttachHookObservationWritesNothingWithoutAnObservation(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	other := model.NewLogOther()
	attachHookObservation(c, other)
	assert.Empty(t, other.Snapshot())
}
