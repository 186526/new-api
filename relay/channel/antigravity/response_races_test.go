package antigravity

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestReaderKeepsTheConclusionForwardedBeforeATransportBreak pins the reader's
// own contract: once it has handed the frame carrying the answer's conclusion to
// its consumer, a break of the connection describes a finished answer. The
// reader must not mark the stream failed there, and it must not report the break
// as a failure the client still owes a frame for. It decides from the fact it
// owns — the frame it already forwarded — and not from the delivery the handler
// records, which is still false while that frame sits in the queue.
//
// The break needs no coordination with any writer here: it is served as soon as
// the reader asks for more input, which is exactly the instant the race occurs.
func TestReaderKeepsTheConclusionForwardedBeforeATransportBreak(t *testing.T) {
	status := relaycommon.NewStreamStatus()
	info := &relaycommon.RelayInfo{StreamStatus: status}
	body := &breakAfterBody{
		pending: []byte(concludedThenBroken),
		ready:   func() bool { return true },
		err:     errors.New("unexpected EOF"),
	}
	reader := newUnwrapReader(body, info)

	buf := make([]byte, 4096)
	n, err := reader.Read(buf)
	require.NoError(t, err)
	require.Contains(t, string(buf[:n]), "complete", "the concluding frame reaches the consumer")

	_, err = reader.Read(buf)
	require.ErrorIs(t, err, io.EOF, "a break after the forwarded conclusion ends the scan as a clean EOF")

	assert.NoError(t, reader.failure(), "the client owes no frame for a break after the conclusion")
	assert.ErrorContains(t, reader.concludedFailure(), "unexpected EOF", "the break stays available for the log")
	assert.False(t, status.ResponseFailed(), "the conclusion is not rewritten into a failure")
	assert.False(t, status.HasErrors(), "a break after the conclusion records no error entry")
}

// slowTerminalWriter holds back the write of the chunk that concludes the answer
// the way a slow client does. It reproduces the window the race lives in: the
// reader has forwarded the concluding frame and then meets the transport break
// before that frame is flushed, so the delivery record is still false.
type slowTerminalWriter struct {
	gin.ResponseWriter
	delay time.Duration
}

func (w *slowTerminalWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), `"finish_reason":"stop"`) {
		time.Sleep(w.delay)
	}
	return w.ResponseWriter.Write(p)
}

func (w *slowTerminalWriter) WriteString(s string) (int, error) { return w.Write([]byte(s)) }

// TestStreamConclusionQueuedWhenTheTransportBreaks covers the same race end to
// end. The answer must settle as the upstream concluded it: the outcome stays
// completed, no error frame follows the answer, and the request is not refunded.
// Reverting the reader to gate on DeliveredTerminal() writes a failure into the
// answer while its concluding frame is still queued and appends an error frame
// after it.
func TestStreamConclusionQueuedWhenTheTransportBreaks(t *testing.T) {
	for name, format := range map[string]types.RelayFormat{
		"chat":   types.RelayFormatOpenAI,
		"claude": types.RelayFormatClaude,
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			body := &breakAfterBody{
				pending: []byte(concludedThenBroken),
				ready:   func() bool { return true },
				err:     errors.New("unexpected EOF"),
			}
			adaptor, c, recorder, info, resp := newStreamResponse(t, body)
			info.Billing = &billingReplay{quota: 100}
			info.RelayFormat = format
			c.Writer = &slowTerminalWriter{ResponseWriter: c.Writer, delay: 300 * time.Millisecond}

			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr, "an answer that concluded before the break is not refunded")
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			bodyText := recorder.Body.String()

			assert.Contains(t, bodyText, "complete", "the concluding frame reaches the client")
			assert.Equal(t, 0, countErrorFrames(bodyText), "no error frame follows a concluded answer")
			assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
				"the conclusion the upstream wrote is the outcome the stream keeps")
			assert.False(t, info.StreamStatus.HasErrors(), "no failure is recorded after the conclusion")
		})
	}
}

// refusedAfterConclusion is a frame of the answer, then the concluding frame,
// then a frame the merge refuses. The refusal arrives after the answer
// concluded, so it writes no error entry and no error frame; the first two
// frames still reach the client and the answer keeps its conclusion.
const refusedAfterConclusion = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"hello"}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":2,"totalTokenCount":12}}}

data: {"response":{"candidates":[{"content":{"parts":[{"text":" tail"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":3,"totalTokenCount":13}}}

data: {"response":{"candidates":[

data: [DONE]

`

// TestStreamRefusalAfterConclusionKeepsTheCompletedAnswer covers the trailing bad
// frame: it arrives after the answer's own conclusion, so recording it must keep
// that conclusion instead of overwriting it, and the client reads no error frame
// after the answer it already has.
func TestStreamRefusalAfterConclusionKeepsTheCompletedAnswer(t *testing.T) {
	for name, format := range map[string]types.RelayFormat{
		"chat":      types.RelayFormatOpenAI,
		"responses": types.RelayFormatOpenAIResponses,
	} {
		t.Run(name, func(t *testing.T) {
			setStreamingTimeout(t)
			adaptor, c, recorder, info, resp := newStreamResponse(t, io.NopCloser(strings.NewReader(refusedAfterConclusion)))
			info.Billing = &billingReplay{quota: 100}
			info.RelayFormat = format
			if format == types.RelayFormatOpenAIResponses {
				info.RelayMode = relayconstant.RelayModeResponses
			}

			usage, apiErr := adaptor.DoResponse(c, resp, info)
			require.Nil(t, apiErr, "a concluded answer settles instead of being refunded")
			require.NotNil(t, usage)
			require.NotNil(t, info.StreamStatus)
			bodyText := recorder.Body.String()

			assert.Contains(t, bodyText, "hello")
			assert.Contains(t, bodyText, "tail", "the concluding frame reaches the client")
			assert.Equal(t, 0, countErrorFrames(bodyText), "no error frame follows the conclusion")
			assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome(),
				"the trailing refusal does not rewrite the completed answer")
			assert.False(t, info.StreamStatus.HasErrors(), "a refusal after the conclusion records no error entry")
			assert.Zero(t, strings.Count(bodyText, `"type":"response.failed"`),
				"the Responses lane writes no failure event for a concluded answer")
		})
	}
}

// TestMergeFramesKeepsPartsAcrossAnEmptyMetadataFrame covers the parsing defect:
// a frame that restates the content with an empty parts list is metadata, not a
// content frame. It used to clear the part table, so the text of the next frame
// started a part of its own instead of continuing the text the previous frame
// left in place.
func TestMergeFramesKeepsPartsAcrossAnEmptyMetadataFrame(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"parts":[]}}]}`),
		[]byte(`{"candidates":[{"content":{"parts":[{"text":"lo"}]},"finishReason":"STOP"}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	payload := decodeMerged(t, merged)
	require.Len(t, payload.Candidates, 1)
	parts := payload.Candidates[0].Content.Parts
	require.Len(t, parts, 1, "the text after the empty frame continues the text before it")
	assert.Equal(t, "Hello", parts[0].Text)
	assert.Equal(t, "STOP", payload.Candidates[0].FinishReason)
}

// TestMergeFramesKeepsTheFirstFinishReason covers the aggregation defect: a
// trailing frame restates the conclusion as null, as a blank string or as the
// unspecified placeholder. Each states no conclusion of its own, so none may
// replace the reason the answer was concluded with.
func TestMergeFramesKeepsTheFirstFinishReason(t *testing.T) {
	for name, trailing := range map[string]string{
		"null":        `null`,
		"blank":       `""`,
		"unspecified": `"FINISH_REASON_UNSPECIFIED"`,
	} {
		t.Run(name, func(t *testing.T) {
			frames := [][]byte{
				[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}]}`),
				[]byte(`{"candidates":[{"finishReason":` + trailing + `}]}`),
			}
			merged, err := mergeFrames(frames)
			require.NoError(t, err)
			payload := decodeMerged(t, merged)
			require.Len(t, payload.Candidates, 1)
			assert.Equal(t, "STOP", payload.Candidates[0].FinishReason,
				"the trailing frame states no conclusion and must not replace the one recorded")
		})
	}
}

// TestNonStreamKeepsConclusionAcrossATrailingRestatement is the same defect on
// the lane a client actually reads: a trailing frame with an unusable
// finishReason must not turn the non-stream answer into a 502.
func TestNonStreamKeepsConclusionAcrossATrailingRestatement(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":4,"candidatesTokenCount":1,"totalTokenCount":5}}}

data: {"response":{"candidates":[{"finishReason":null}]}}

`
	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    false,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	usage, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "an answer the upstream concluded is not a 502 because a later frame restated it as null")
	require.NotNil(t, usage)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "done")
	assert.Contains(t, recorder.Body.String(), `"finish_reason":"stop"`,
		"the converted answer keeps the conclusion the upstream stated")
}
