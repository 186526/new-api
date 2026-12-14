package ollama

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestOllamaStreamSettlesForAClientThatLeftOnDone is the counter-case of
// TestOllamaStreamReportsARefusedDone: the [DONE] write fails because the client
// is gone, not because the connection broke under it. Nothing written could
// reach the client, so the reservation settles at what the upstream produced
// instead of being refunded, and the departure is recorded on a status the lane
// does not otherwise publish.
func TestOllamaStreamSettlesForAClientThatLeftOnDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &refusingOllamaWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/api/chat", nil).WithContext(ctx)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body: io.NopCloser(strings.NewReader(
			`{"model":"qwen3-coder","created_at":"2026-05-27T12:00:00Z","message":{"content":"hi"},"done":true,"done_reason":"stop","prompt_eval_count":5,"eval_count":7}` + "\n")),
	}
	info := &relaycommon.RelayInfo{
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "qwen3-coder"},
	}

	usage, apiErr := ollamaStreamHandler(c, info, resp)

	require.Nil(t, apiErr, "a client that left cannot lose a frame, so the request settles")
	require.NotNil(t, usage, "the answer the upstream produced is what settles")
	assert.Equal(t, 12, usage.TotalTokens)

	require.NotNil(t, info.StreamStatus, "the lane must publish a status for the departure it recorded")
	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())
	assert.Equal(t, relaycommon.StreamCancelSourceClientContext, info.StreamStatus.Observation().CancelSource)
	assert.False(t, info.StreamStatus.Complete(), "a departure is not a clean end")

	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(ctx, info, apiErr),
		"the health sample must read the departure, not a failure")

	// The other two readers of the same status must agree with the sample.
	// The policy is read first: it records its outcome once, so asking it after
	// the log built its info would read the recorded value instead of deciding.
	service.MarkRequestPolicySuccess(c, info.StreamStatus)
	assert.False(t, service.RequestPolicy(c).Successful,
		"a departure is not a successful request for the request policy")

	logged := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
	require.NotNil(t, logged, "the consume log must carry the stream status")
	assert.Equal(t, "error", logged.(map[string]any)["status"],
		"the consume log must read the departure as an error")
}
