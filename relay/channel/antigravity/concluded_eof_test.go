package antigravity

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReaderEndsOnEOFAfterAConcludedAnswerBreaks pins the reader's own contract
// for a transport that breaks after the frame concluding the answer was handed
// to the consumer. The break cannot change what the client reads, so it is not
// a failure the client still owes a frame for: Read ends the scan on io.EOF,
// the way a stream that simply closed does, and the shared Gemini handler closes
// the answer with the frames of the client's format instead of skipping them.
// The break stays available to DoResponse through concludedFailure, which is
// what keeps the log explaining why the connection ended.
func TestReaderEndsOnEOFAfterAConcludedAnswerBreaks(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	info := &relaycommon.RelayInfo{StreamStatus: status}
	body := &breakAfterBody{
		pending: []byte(concludedThenBroken),
		ready:   func() bool { return true },
		err:     io.ErrUnexpectedEOF,
	}
	reader := newUnwrapReader(body, info)

	buf := make([]byte, 4096)
	n, err := reader.Read(buf)
	require.NoError(t, err)
	require.Contains(t, string(buf[:n]), "complete", "the concluding frame reaches the consumer")

	_, err = reader.Read(buf)
	require.ErrorIs(t, err, io.EOF, "a break after the conclusion ends the scan as a clean EOF")
	assert.NoError(t, reader.failure(), "the client owes no frame for a break after the conclusion")
	assert.ErrorIs(t, reader.concludedFailure(), io.ErrUnexpectedEOF, "the break stays available for the log")
	assert.False(t, status.HandlingFailed(), "the reader does not fail a stream it already concluded")
	assert.False(t, status.HasErrors(), "a break after the conclusion records no error entry")
}

// TestStreamBreakAfterTheConclusionClosesTheAnswer covers the same break through
// DoResponse. The terminal frame is forwarded and the transport breaks before
// the handler flushed it, so the delivery record is still false when the scan
// ends. The client must still read the closing frames of its format — [DONE] for
// Chat, message_stop for Claude — and the stream must end on the `eof` reason
// with the completed outcome, not as a scanner failure.
//
// Reverting Read to return the break error fails two assertions: the end reason
// becomes `scanner_error`, and the Chat client never reads its [DONE]. The rest
// hold either way and are kept as guards for the client-visible contract, not as
// evidence of the fix: the status masks HandlingFailed for a stream that already
// flushed its terminal, Claude writes message_stop inside the shared handler
// before the truncation block returns, and the outcome settles completed on
// both paths.
func TestStreamBreakAfterTheConclusionClosesTheAnswer(t *testing.T) {
	for name, format := range map[string]types.RelayFormat{
		"chat":   types.RelayFormatOpenAI,
		"claude": types.RelayFormatClaude,
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			body := &breakAfterBody{
				pending: []byte(concludedThenBroken),
				ready:   func() bool { return true },
				err:     io.ErrUnexpectedEOF,
			}
			adaptor, c, recorder, info, resp := newStreamResponse(t, body)
			info.Billing = &billingReplay{quota: 100}
			info.RelayFormat = format

			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr, "an answer that concluded before the break is not refunded")
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			bodyText := recorder.Body.String()

			assert.Contains(t, bodyText, "complete", "the concluding frame reaches the client")
			assert.Equal(t, 0, countErrorFrames(bodyText), "no error frame follows a concluded answer")
			assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason(),
				"the break after the conclusion is the end of the stream, not a scanner failure")
			// Guards the status the client's request log reads; it does not
			// discriminate the fix, because HandlingFailed masks the flag once
			// the terminal frame was delivered.
			assert.False(t, info.StreamStatus.HandlingFailed(), "a break after the conclusion is not a handling failure")
			assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
				"the conclusion the upstream wrote is the outcome the stream keeps")
			switch format {
			case types.RelayFormatOpenAI:
				// The discriminating closing-frame assertion: on the unfixed path
				// the truncation block returns before this marker is written.
				assert.Equal(t, 1, strings.Count(bodyText, "data: [DONE]"),
					"the Chat client reads the end marker it was promised")
			case types.RelayFormatClaude:
				// The shared handler writes message_stop before the truncation
				// block runs, so this guards the client contract rather than the fix.
				assert.Equal(t, 1, strings.Count(bodyText, "event: message_stop"),
					"the Claude client reads the terminal event it was promised")
			}
		})
	}
}

// concludedThenCorrupt ends the answer with a concluding frame and then writes a
// frame the merge refuses, with no [DONE] after it.
const concludedThenCorrupt = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"complete"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":1,"totalTokenCount":6}}}

data: {"response":{"candidates":[

`

// TestStreamCorruptFrameAfterTheConclusionEndsCleanly pins the second shape of
// the same rule: a frame refused after the conclusion writes no error entry and
// no error frame, the stream ends on the `eof` reason, and neither the completed
// outcome nor the billing result is rewritten by it.
func TestStreamCorruptFrameAfterTheConclusionEndsCleanly(t *testing.T) {
	for name, format := range map[string]types.RelayFormat{
		"chat":   types.RelayFormatOpenAI,
		"claude": types.RelayFormatClaude,
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(concludedThenCorrupt)))
			info.Billing = &billingReplay{quota: 100}
			info.RelayFormat = format

			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr, "a concluded answer settles instead of being refunded")
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			bodyText := recorder.Body.String()

			assert.Contains(t, bodyText, "complete")
			assert.Equal(t, 0, countErrorFrames(bodyText), "no error frame follows the conclusion")
			assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason(),
				"a refused trailing frame ends the scan on EOF, not on a scanner failure")
			assert.False(t, info.StreamStatus.HandlingFailed(), "a trailing refusal is not a handling failure")
			assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
				"the trailing refusal does not rewrite the completed answer")
			assert.False(t, info.StreamStatus.HasErrors(), "a refusal after the conclusion records no error entry")
			assert.Equal(t, http.StatusOK, recorder.Code)
		})
	}
}

// TestStreamBreakBeforeTheConclusionStillFails is the control: the same break
// with no conclusion forwarded stays the failure it was. Read reports it, the
// scanner records `scanner_error`, and no error frame claims the answer ended.
func TestStreamBreakBeforeTheConclusionStillFails(t *testing.T) {
	setStreamingTimeout(t)
	body := &breakAfterBody{
		pending: []byte(answeredThenBroken),
		ready:   func() bool { return true },
		err:     errors.New("unexpected EOF"),
	}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)
	info.Billing = &billingReplay{quota: 100}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr)
	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonScannerErr, info.StreamStatus.EndReason(),
		"a break before the conclusion is still a scanner failure")
	assert.Equal(t, 1, countErrorFrames(recorder.Body.String()))
}
