package antigravity

import (
	"errors"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// breakAfterBody serves an answer and then fails the read the way a transport
// that dropped the connection does. ready, when set, holds the break until the
// condition it names holds, so the break lands where the test put it instead of
// wherever the stream goroutines happened to be scheduled.
type breakAfterBody struct {
	pending []byte
	ready   func() bool
	err     error
}

func (b *breakAfterBody) Read(p []byte) (int, error) {
	if len(b.pending) > 0 {
		n := copy(p, b.pending)
		b.pending = b.pending[n:]
		return n, nil
	}
	if b.ready != nil {
		deadline := time.Now().Add(2 * time.Second)
		for !b.ready() && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
	}
	return 0, b.err
}

func (b *breakAfterBody) Close() error { return nil }

// answeredThenBroken is one readable frame and then nothing: the upstream
// delivered part of the answer and the connection broke before any frame stated
// the conclusion.
const answeredThenBroken = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}}

`

// TestStreamTransportBreakEndsOnTheOneErrorFrame pins the answer a Chat or
// Claude client reads when the transport breaks before any terminal. The read
// error is recorded by the reader the moment the scanner sees it, so the lane
// writes its one error frame after the part of the answer that was delivered,
// and the stream is marked failed instead of ending as a silent truncation.
func TestStreamTransportBreakEndsOnTheOneErrorFrame(t *testing.T) {
	t.Run("chat", func(t *testing.T) {
		setStreamingTimeout(t)
		body := &breakAfterBody{pending: []byte(answeredThenBroken), err: errors.New("unexpected EOF")}
		adaptor, c, recorder, info, resp := newStreamResponse(t, body)
		info.Billing = &billingReplay{quota: 100}

		usage, apiErr := adaptor.DoResponse(c, resp, info)
		require.Nil(t, apiErr, "the delivered part of the answer settles instead of being refunded")
		require.NotNil(t, usage)
		require.NotNil(t, info.StreamStatus)
		bodyText := recorder.Body.String()

		assert.Contains(t, bodyText, `"content":"hello"`, "the frame before the break reaches the client")
		assert.Equal(t, 1, countErrorFrames(bodyText), "the client reads exactly one error frame")
		assert.Equal(t, 1, strings.Count(bodyText, "data: [DONE]"), "exactly one [DONE] closes the stream")
		assertErrorFrameIsLast(t, bodyText, "data: [DONE]")
		assert.Contains(t, bodyText, "unexpected EOF", "the error frame names the break")
		assert.Equal(t, string(relaycommon.ResponseOutcomeFailed), info.StreamStatus.ResponseOutcome(),
			"a stream that broke before its terminal is a failure, not a silent truncation")
		assert.Equal(t, relaycommon.StreamEndReasonScannerErr, info.StreamStatus.EndReason())
	})

	t.Run("claude", func(t *testing.T) {
		setStreamingTimeout(t)
		body := &breakAfterBody{pending: []byte(answeredThenBroken), err: errors.New("unexpected EOF")}
		adaptor, c, recorder, info, resp := newStreamResponse(t, body)
		info.Billing = &billingReplay{quota: 100}
		info.RelayFormat = types.RelayFormatClaude

		usage, apiErr := adaptor.DoResponse(c, resp, info)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.NotNil(t, info.StreamStatus)
		bodyText := recorder.Body.String()

		assert.Contains(t, bodyText, "hello", "the frame before the break reaches the client")
		assert.Equal(t, 1, strings.Count(bodyText, "event: error"), "the client reads exactly one error event")
		assert.Equal(t, 0, strings.Count(bodyText, "event: message_stop"),
			"a client cannot stop on message_stop before it reads the error")
		assert.Equal(t, 0, strings.Count(bodyText, `"stop_reason"`),
			"no message_delta states a stop reason after the stream failed")
		assert.True(t, strings.HasPrefix(bodyText[strings.LastIndex(bodyText, "event: "):], "event: error"),
			"the last event of a broken stream is the error")
		assert.Contains(t, bodyText, "unexpected EOF", "the error event names the break")
		assert.Equal(t, string(relaycommon.ResponseOutcomeFailed), info.StreamStatus.ResponseOutcome())
		assert.Equal(t, relaycommon.StreamEndReasonScannerErr, info.StreamStatus.EndReason())
	})
}

// concludedThenBroken is a frame that carries the candidate's finishReason, so
// the answer is complete before the transport breaks.
const concludedThenBroken = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"complete"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1,"totalTokenCount":6}}}

`

// TestStreamDeliveredTerminalIsNotRewrittenByATransportBreak is the control: a
// client that already read the frame ending the answer keeps a completed
// stream. The break is held until the terminal frame reached the client, and it
// must not add an error frame after the answer or rewrite the outcome.
func TestStreamDeliveredTerminalIsNotRewrittenByATransportBreak(t *testing.T) {
	setStreamingTimeout(t)
	body := &breakAfterBody{pending: []byte(concludedThenBroken), err: errors.New("unexpected EOF")}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)
	body.ready = func() bool {
		return info.StreamStatus != nil && info.StreamStatus.DeliveredTerminal()
	}

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "an answer that was delivered is not refunded")
	require.NotNil(t, usage)
	require.NotNil(t, info.StreamStatus)
	bodyText := recorder.Body.String()

	require.True(t, info.StreamStatus.DeliveredTerminal(), "the client read the frame that ended the answer")
	assert.Equal(t, 0, countErrorFrames(bodyText), "no error frame follows a complete answer")
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
		"a break after the delivered terminal does not rewrite the outcome")
}

// errorFrameWriter serves every ordinary frame and refuses the one that carries
// the error, the way a connection that died exactly before the closing frame
// does. It flushes either way, so a helper that only checked the flush would
// report the frame as sent.
type errorFrameWriter struct {
	gin.ResponseWriter
	err error
}

func (w *errorFrameWriter) write(p []byte) (int, error) {
	if strings.Contains(string(p), `"error"`) || strings.Contains(string(p), "event: error") {
		return 0, w.err
	}
	return w.ResponseWriter.Write(p)
}

func (w *errorFrameWriter) Write(p []byte) (int, error) { return w.write(p) }

func (w *errorFrameWriter) WriteString(s string) (int, error) { return w.write([]byte(s)) }

// TestStreamErrorFrameWriteFailureIsPropagated pins defect 2: the frame that
// ends a failed stream is written by this lane, and a failed write of it is not
// discarded. The request ends with the write failure the controller refunds,
// and the stream status records the write as its cancel source.
func TestStreamErrorFrameWriteFailureIsPropagated(t *testing.T) {
	writeErr := errors.New("broken pipe")
	for name, format := range map[string]types.RelayFormat{
		"chat":   types.RelayFormatOpenAI,
		"claude": types.RelayFormatClaude,
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			adaptor, c, _, info, resp := newStreamResponse(t, &recordingBody{reader: strings.NewReader(corruptMidStreamUpstream)})
			info.Billing = &billingReplay{quota: 100}
			info.RelayFormat = format
			c.Writer = &errorFrameWriter{ResponseWriter: c.Writer, err: writeErr}

			_, apiErr := adaptor.DoResponse(c, resp, info)
			require.NotNil(t, apiErr, "a refused error frame must end the request instead of settling it")
			assert.Equal(t, types.ErrorCodeBadResponse, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.ErrorIs(t, apiErr, writeErr)
			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
			assert.True(t, info.StreamStatus.HandlingFailed())
		})
	}
}
