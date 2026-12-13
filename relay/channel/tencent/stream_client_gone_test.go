package tencent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestTencentStreamSettlesForAClientThatLeftOnDone is the counter-case of
// TestTencentStreamReportsARefusedDone: the [DONE] write fails because the
// client is gone, so nothing written could reach it and the reservation settles
// at the usage the upstream produced. The lane scans the body itself, so the
// departure is recorded on a status it has to build.
func TestTencentStreamSettlesForAClientThatLeftOnDone(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Writer = &refusingTencentWriter{ResponseRecorder: recorder}
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)

	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "hunyuan"}}
	info.SetEstimatePromptTokens(3)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     make(http.Header),
		Body:       tencentStreamBody(),
	}

	usage, apiErr := tencentStreamHandler(c, info, resp)

	require.Nil(t, apiErr, "a client that left cannot lose a frame, so the request settles")
	require.NotNil(t, usage, "the answer the upstream produced is what settles")

	require.NotNil(t, info.StreamStatus, "the lane must publish a status for the departure it recorded")
	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())
	assert.Equal(t, relaycommon.StreamCancelSourceClientContext, info.StreamStatus.Observation().CancelSource)
	assert.False(t, info.StreamStatus.Complete(), "a departure is not a clean end")

	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(ctx, info, apiErr),
		"the health sample must read the departure, not a failure")
}
