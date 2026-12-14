package antigravity

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// hangingUpErrorFrameWriter serves every ordinary frame and hangs up on the one
// that carries the error, the way a client that closes its connection exactly
// as the last frame of a failed stream is written does. Cancelling inside the
// refused write is what makes the request context the departure the lane reads,
// without racing the scanner's own select on the context.
type hangingUpErrorFrameWriter struct {
	gin.ResponseWriter
	cancel context.CancelFunc
	err    error
}

func (w *hangingUpErrorFrameWriter) write(p []byte) (int, error) {
	if strings.Contains(string(p), `"error"`) || strings.Contains(string(p), "event: error") {
		w.cancel()
		return 0, w.err
	}
	return w.ResponseWriter.Write(p)
}

func (w *hangingUpErrorFrameWriter) Write(p []byte) (int, error) { return w.write(p) }

func (w *hangingUpErrorFrameWriter) WriteString(s string) (int, error) { return w.write([]byte(s)) }

// TestStreamErrorFrameWriteFailureSettlesForAClientThatLeft is the counter-case
// of TestStreamErrorFrameWriteFailureIsPropagated: the frame that ends a failed
// stream is refused because the client hung up at that moment, so nothing
// written could reach it and the request settles at the usage the upstream
// produced instead of being refunded.
func TestStreamErrorFrameWriteFailureSettlesForAClientThatLeft(t *testing.T) {
	writeErr := errors.New("broken pipe")
	setStreamingTimeout(t)
	adaptor, c, _, info, resp := newStreamResponse(t, &recordingBody{reader: strings.NewReader(corruptMidStreamUpstream)})
	info.Billing = &billingReplay{quota: 100}

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	c.Writer = &hangingUpErrorFrameWriter{ResponseWriter: c.Writer, cancel: cancel, err: writeErr}

	usage, apiErr := adaptor.DoResponse(c, resp, info)

	require.Nil(t, apiErr, "a client that left cannot lose a frame, so the request settles")
	require.NotNil(t, usage, "the answer the upstream produced is what settles")

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource,
		"the refused write is recorded on the status the scanner published")
	assert.False(t, info.StreamStatus.Complete(), "a refused closing frame is not a clean end")

	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(ctx, info, apiErr),
		"the health sample must read the departure, not a failure")
}
