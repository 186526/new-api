package gemini_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/gemini"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// leavingAtFirstWriteWriter cancels the request context and refuses the write
// that would have carried the closing frame, the way a client that closes its
// connection while that frame is in flight looks to the handler. The cancel
// happens inside the write, not before the handler runs, because the handler
// returns early on a context that was already canceled and would never reach
// the closing-frame code at all.
type leavingAtFirstWriteWriter struct {
	gin.ResponseWriter
	cancel context.CancelFunc
	left   bool
}

func (w *leavingAtFirstWriteWriter) Write(p []byte) (int, error) {
	if w.left {
		return 0, io.ErrClosedPipe
	}
	w.left = true
	w.cancel()
	return 0, io.ErrClosedPipe
}

func (w *leavingAtFirstWriteWriter) WriteString(s string) (int, error) {
	return w.Write([]byte(s))
}

func (w *leavingAtFirstWriteWriter) Flush() {}

// closedFromStartWriter refuses every write with the client still present: the
// request context is alive, so the hang-up guard must not fire.
type closedFromStartWriter struct {
	gin.ResponseWriter
}

func (w *closedFromStartWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (w *closedFromStartWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (w *closedFromStartWriter) Flush()                          {}

// doneOnlyUpstream is the upstream that answered with the chat end marker and
// nothing else.
func doneOnlyUpstream() *http.Response {
	return &http.Response{Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}
}

// runGeminiChatClosingFrame drives the chat lane over the end-marker-alone
// upstream, the one shape whose closing frames this lane writes itself, and
// settles the request the way the controller does. The writer decides whether
// the client is still there for the closing write.
func runGeminiChatClosingFrame(t *testing.T, format types.RelayFormat, leaveAtFirstWrite bool) (*relaycommon.RelayInfo, *types.NewAPIError, bool) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	requestContext, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(requestContext)
	if leaveAtFirstWrite {
		c.Writer = &leavingAtFirstWriteWriter{ResponseWriter: c.Writer, cancel: cancel}
	} else {
		c.Writer = &closedFromStartWriter{ResponseWriter: c.Writer}
	}

	info := &relaycommon.RelayInfo{
		RelayFormat: format,
		IsStream:    true,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	info.SetEstimatePromptTokens(9)

	_, apiErr := gemini.GeminiChatStreamHandler(c, info, doneOnlyUpstream())

	settler := &trackingBillingSettler{quota: 120}
	info.Billing = settler
	relay.RefundFailedRequestBilling(c, info, apiErr)

	return info, apiErr, !settler.refunded
}

// TestGeminiChatStreamConclusionFrameKeepsTheChargeWhenTheClientLeft covers
// the conclusion frame the chat lane writes itself for an end-marker-alone
// upstream. A Gemini client reads its answer's conclusion from that frame, and
// nothing written after the hang-up can reach it, so a refused write there is
// the hang-up's consequence: the upstream produced the answer and the
// reservation settles at it, while the frame stays recorded as undelivered.
// The client that is still present keeps the old result and the refund.
func TestGeminiChatStreamConclusionFrameKeepsTheChargeWhenTheClientLeft(t *testing.T) {
	t.Run("client left", func(t *testing.T) {
		info, apiErr, charged := runGeminiChatClosingFrame(t, types.RelayFormatGemini, true)

		assert.Nil(t, apiErr, "a write the client's own hang-up refused does not fail the request")
		assert.True(t, charged, "the upstream did the work, so the request is charged")
		require.NotNil(t, info.StreamStatus)
		assert.False(t, info.StreamStatus.DeliveredTerminal(),
			"the conclusion frame never reached the client, so it is not recorded as delivered")
	})

	t.Run("client present", func(t *testing.T) {
		_, apiErr, charged := runGeminiChatClosingFrame(t, types.RelayFormatGemini, false)

		require.NotNil(t, apiErr, "a refused conclusion frame with the client present fails the request")
		assert.False(t, charged, "an answer the client never received is refunded")
	})
}

// TestGeminiChatStreamFinalFrameKeepsTheChargeWhenTheClientLeft covers the
// second closing frame of the same lane: the usage and terminal chunk
// HandleFinalResponse writes after the conclusion branch. A chat client reaches
// it with nothing delivered yet, so the write failure there is the hang-up's
// consequence once the client is gone, and an ordinary failure while it is
// present.
func TestGeminiChatStreamFinalFrameKeepsTheChargeWhenTheClientLeft(t *testing.T) {
	t.Run("client left", func(t *testing.T) {
		info, apiErr, charged := runGeminiChatClosingFrame(t, types.RelayFormatOpenAI, true)

		assert.Nil(t, apiErr, "a write the client's own hang-up refused does not fail the request")
		assert.True(t, charged, "the upstream did the work, so the request is charged")
		require.NotNil(t, info.StreamStatus)
		assert.False(t, info.StreamStatus.DeliveredTerminal(),
			"nothing the client never received is recorded as delivered")
	})

	t.Run("client present", func(t *testing.T) {
		_, apiErr, charged := runGeminiChatClosingFrame(t, types.RelayFormatOpenAI, false)

		require.NotNil(t, apiErr, "a refused closing frame with the client present fails the request")
		assert.False(t, charged, "an answer the client never received is refunded")
	})
}
