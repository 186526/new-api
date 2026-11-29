package antigravity

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// antigravityStreamFixture is two ordinary frames that carry text and neither a
// finishReason nor usageMetadata — the shape a truncated upstream answer takes.
const antigravityStreamFixture = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]},"traceId":"t1"}

data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]}}]},"traceId":"t2"}

data: [DONE]

`

// TestMergeFramesRefusesToFabricateStop covers the non-stream lane. A stream
// that never named a finishReason was cut off; reporting STOP there hands the
// client a truncated answer as a complete one. The merge must refuse instead.
func TestMergeFramesRefusesToFabricateStop(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]}}]}`),
	}
	merged, err := mergeFrames(frames)
	require.Error(t, err, "a stream without a finishReason must not be merged into a complete answer")
	assert.Nil(t, merged)
	assert.Contains(t, err.Error(), "finishReason", "the error names the missing conclusion: %v", err)
}

// TestMergeFramesKeepsTheUpstreamFinishReason is the counter-case: a frame that
// does name one is carried through unchanged, so the fix only removes the
// fabricated value.
func TestMergeFramesKeepsTheUpstreamFinishReason(t *testing.T) {
	frames := [][]byte{
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hel"}]}}]}`),
		[]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"lo"}]},"finishReason":"MAX_TOKENS"}]}`),
	}
	merged, err := mergeFrames(frames)
	require.NoError(t, err)
	assert.Contains(t, string(merged), `"finishReason":"MAX_TOKENS"`)
}

// TestUnwrapReaderKeepsErrorEnvelopeAsAReadableError covers the stream lane. The
// {"error":…} envelope used to surface as a Read error, which the scanner
// swallowed and the stream was cut silently. It is now recorded and reported by
// DoResponse in the same place and shape the non-stream lane reports it, so both
// lanes agree on the code and the status.
func TestUnwrapReaderKeepsErrorEnvelopeAsAReadableError(t *testing.T) {
	const upstream = `data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "the upstream error envelope must surface as an error, not a silent cut")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Contains(t, apiErr.Error(), "quota exhausted", "the upstream message is preserved")
	assert.Empty(t, recorder.Body.String(),
		"no chunk is written when the error is the whole answer: a stop here would read as success")
}

// TestNonStreamLaneReportsTheSameEnvelope pins the non-stream half of the
// agreement: unwrapResponseBody yields the same error the stream lane now does.
func TestNonStreamLaneReportsTheSameEnvelope(t *testing.T) {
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
		Body:       io.NopCloser(strings.NewReader(`data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}`)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Contains(t, apiErr.Error(), "quota exhausted")
}

// TestStreamLaneReportsAnErrorAfterFrames covers the stream lane end to end.
// The frames before the refusal reach the client, the error envelope is not
// forwarded as a normal frame, and DoResponse reports it with the same code and
// status the whole-answer error gets above, so the controller can append its
// error frame instead of the scanner cutting the stream silently.
func TestStreamLaneReportsAnErrorAfterFrames(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}

data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	setStreamingTimeout(t)
	adaptor := &Adaptor{}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(upstream)),
	}

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "an error after frames must still surface")
	assert.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())

	body := recorder.Body.String()
	assert.Contains(t, body, `"content":"partial"`, "the frame before the refusal still reaches the client")
	assert.NotContains(t, body, "quota exhausted", "the error envelope is not forwarded as a normal frame")
}

// TestUnwrapReaderKeepsFramesBeforeTheErrorEnvelope covers a refusal that
// arrives after a chunk of the answer. The bytes already read stay readable;
// only the error is reported, so the handler ends on the error frame the
// controller writes rather than replaying the body.
func TestUnwrapReaderKeepsFramesBeforeTheErrorEnvelope(t *testing.T) {
	const upstream = `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"partial"}]}}]}}

data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`
	reader := newUnwrapReader(io.NopCloser(strings.NewReader(upstream)))
	output, readErr := io.ReadAll(reader)
	require.NoError(t, readErr, "an error envelope must not become a Read error")
	assert.Contains(t, string(output), `"parts":[{"text":"partial"}]`, "the frame before the refusal stays readable")
	assert.Contains(t, string(output), "data: [DONE]", "the reader ends normally instead of cutting the stream")
	assert.NotContains(t, string(output), `"error"`, "the error envelope is not forwarded as a normal frame")
}

// setStreamingTimeout sets the scanner's idle timeout for the duration of a
// test. It is a package global read by StreamScannerHandler.
func setStreamingTimeout(t *testing.T) {
	t.Helper()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
}

// silentBody accepts a response whose headers arrived and then blocks, the way an
// upstream that never starts writing does. Close has to release the blocked read,
// which is how the pre-read deadline reaches it.
type silentBody struct {
	closed chan struct{}
	once   sync.Once
}

func newSilentBody() *silentBody {
	return &silentBody{closed: make(chan struct{})}
}

func (b *silentBody) Read(p []byte) (int, error) {
	<-b.closed
	return 0, io.EOF
}

func (b *silentBody) Close() error {
	b.once.Do(func() {
		close(b.closed)
	})
	return nil
}

func (b *silentBody) isClosed() bool {
	select {
	case <-b.closed:
		return true
	default:
		return false
	}
}

// gatedBody serves the given parts with a pause between them, so a test can let
// a deadline pass while the stream is still open.
func newGatedBody(t *testing.T, parts ...any) io.ReadCloser {
	t.Helper()
	reader, writer := io.Pipe()
	go func() {
		defer writer.Close()
		for _, part := range parts {
			switch value := part.(type) {
			case time.Duration:
				time.Sleep(value)
			case string:
				if _, err := writer.Write([]byte(value)); err != nil {
					return
				}
			}
		}
	}()
	return reader
}

// recordingBody counts Close calls so a test can assert the upstream body was
// released without waiting for anything to become observable over time.
type recordingBody struct {
	reader io.Reader
	mu     sync.Mutex
	closes int
}

func (b *recordingBody) Read(p []byte) (int, error) { return b.reader.Read(p) }

func (b *recordingBody) Close() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.closes++
	return nil
}

func (b *recordingBody) closeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.closes
}

// newStreamResponse builds the response DoResponse receives in the stream lane.
func newStreamResponse(t *testing.T, body io.ReadCloser) (*Adaptor, *gin.Context, *httptest.ResponseRecorder, *relaycommon.RelayInfo, *http.Response) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		IsStream:    true,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "gemini-4-hydrogen"},
	}
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: body}
	return &Adaptor{}, c, recorder, info, resp
}

// TestStreamLookAheadStopsAStreamThatNeverWrites covers an upstream that accepted
// the request and then wrote nothing. The scanner behind the look-ahead ends such
// a stream at constant.StreamingTimeout, and the look-ahead must not outlast it:
// the keepalive has already committed the headers, so the client only sees pings
// until something ends the request.
func TestStreamLookAheadStopsAStreamThatNeverWrites(t *testing.T) {
	setStreamingTimeoutSeconds(t, 1)
	body := newSilentBody()
	adaptor, c, _, info, resp := newStreamResponse(t, body)

	start := time.Now()
	_, apiErr := adaptor.DoResponse(c, resp, info)
	elapsed := time.Since(start)

	require.NotNil(t, apiErr, "a stream that never wrote must end as an error")
	assert.Less(t, elapsed, 3*time.Second, "the look-ahead must end at the streaming timeout, not wait for the upstream")
	assert.True(t, body.isClosed(), "the upstream body is released when the wait ends")
}

// TestStreamLookAheadLeavesAStreamThatAnsweredOpen covers the handshake: once the
// first event has arrived the body belongs to the stream, so a deadline that
// fires late must not close it. The server writes one frame, waits past the
// deadline, and only then writes the rest; a body closed by a late timer ends
// the read early and the test reports that as a nil read instead of the bytes.
func TestStreamLookAheadLeavesAStreamThatAnsweredOpen(t *testing.T) {
	setStreamingTimeoutSeconds(t, 1)
	const first = "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}}]}}\n\n"
	const second = "data: [DONE]\n\n"
	body := newGatedBody(t, first, 1200*time.Millisecond, second)

	lookAhead, reader, err := readFirstEvent(body, time.Second)
	require.NoError(t, err, "a stream that answered must not read as a failed wait")
	assert.Contains(t, lookAhead, `"parts":[{"text":"hi"}]`)

	rest, err := io.ReadAll(reader)
	require.NoError(t, err, "the late deadline must not close a body the look-ahead already read")
	assert.Contains(t, string(rest), "data: [DONE]", "the bytes after the deciding line stay readable")
}

// TestWholeAnswerErrorReleasesTheUpstreamBody covers the return that skips the
// scanner. Nothing else closes the body on that path, so the error frame the
// controller writes would leave the upstream connection open.
func TestWholeAnswerErrorReleasesTheUpstreamBody(t *testing.T) {
	setStreamingTimeout(t)
	body := &recordingBody{reader: strings.NewReader(`data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}

data: [DONE]

`)}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr)
	assert.Equal(t, 1, body.closeCount(), "DoResponse owns the body it consumed")
	assert.Empty(t, recorder.Body.String(), "no chunk is written when the error is the whole answer")
}

// TestStreamLookAheadKeepsALongFirstEvent covers a first event longer than the
// reader's default buffer. Stopping at the buffer boundary left the stream
// unexamined, so the handler closed it with a fabricated stop before the error
// surfaced; the look-ahead keeps accumulating to the scanner's own limit.
func TestStreamLookAheadKeepsALongFirstEvent(t *testing.T) {
	setStreamingTimeout(t)
	padding := strings.Repeat("x", 5000)
	body := &recordingBody{reader: strings.NewReader(`data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"},"traceId":"` + padding + `"}

data: [DONE]

`)}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "a long error envelope is still an error")
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.NotContains(t, recorder.Body.String(), "finish_reason",
		"the client must not read a terminal chunk before the error")
}

// TestStreamLookAheadAcceptsSingleNewlineFrames covers a stream that frames each
// event with one newline and never writes a blank line. The scanner behind the
// look-ahead reads it line by line and needs no blank line, so refusing it here
// would end a normal stream as a read failure the client cannot retry.
func TestStreamLookAheadAcceptsSingleNewlineFrames(t *testing.T) {
	setStreamingTimeoutSeconds(t, 1)
	const frames = 20
	parts := make([]any, 0, frames*2)
	for i := range frames {
		parts = append(parts, `data: {"response":{"candidates":[{"content":{"role":"model","parts":[{"text":"chunk`+strconv.Itoa(i)+`"}]}}]}}`+"\n", 100*time.Millisecond)
	}
	adaptor, c, recorder, info, resp := newStreamResponse(t, newGatedBody(t, parts...))

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.Nil(t, apiErr, "a stream that keeps writing must not be read as one that wrote nothing")
	assert.NotZero(t, info.ReceivedResponseCount, "the frames reach the handler")
	assert.Contains(t, recorder.Body.String(), "chunk0", "the client reads the answer")
}

// TestStreamLookAheadKeepsAnActiveStreamWithoutABlankLine covers a stream that
// keeps writing but never closes an event. Silence is what the deadline measures,
// so a stream that wrote within the limit must not be reported as one that wrote
// nothing, however far it is from a blank line.
func TestStreamLookAheadKeepsAnActiveStreamWithoutABlankLine(t *testing.T) {
	setStreamingTimeoutSeconds(t, 1)
	parts := []any{
		"{\"candidates\": [", 300 * time.Millisecond,
		"{\"content\": {\"parts\": [", 300 * time.Millisecond,
		"{\"text\": \"piece\"}", 300 * time.Millisecond,
		"}]}}", 300 * time.Millisecond,
		"\n", 100 * time.Millisecond,
	}

	lookAhead, _, err := readFirstEvent(newGatedBody(t, parts...), time.Second)

	require.NoError(t, err, "a stream that keeps writing must not be reported as silent")
	assert.NotEmpty(t, lookAhead)
}

// TestStreamLookAheadDecidesOnADataLineWithoutABlankLine covers the other half
// of the framing: an event that writes its data line and then goes quiet. Only
// the blank line was read as an end before, so the look-ahead kept waiting past
// the deadline and reported a stream that had already answered as silent.
func TestStreamLookAheadDecidesOnADataLineWithoutABlankLine(t *testing.T) {
	setStreamingTimeoutSeconds(t, 1)
	const first = "data: {\"response\":{\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"hi\"}]}}]}}\n"
	const second = "data: [DONE]\n\n"
	body := newGatedBody(t, first, 1500*time.Millisecond, second)

	start := time.Now()
	lookAhead, _, err := readFirstEvent(body, time.Second)
	elapsed := time.Since(start)

	require.NoError(t, err, "the data line alone is enough to decide")
	assert.Contains(t, lookAhead, `"parts":[{"text":"hi"}]`)
	assert.Less(t, elapsed, time.Second, "the look-ahead must not wait for a blank line that never comes")
}

// TestStreamLookAheadSkipsAnEmptyDataLine covers an event whose first data line
// is empty and whose next carries the error. The empty line states nothing, so
// the envelope behind it is still the whole answer and still must not be
// delivered after a fabricated stop.
func TestStreamLookAheadSkipsAnEmptyDataLine(t *testing.T) {
	setStreamingTimeout(t)
	body := &recordingBody{reader: strings.NewReader("data:\n" + `data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}` + "\n\n")}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "the envelope behind the empty data line is still an error")
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Empty(t, recorder.Body.String(), "no chunk is written when the error is the whole answer")
}

// TestStreamLookAheadLooksPastABlankLineForThePayload covers an event that
// closes before it states anything: a blank line arrives first and the error
// envelope follows in the next event. A blank line carries no payload, so ending
// the look-ahead there would leave the envelope unexamined and the handler would
// close the stream with a fabricated stop.
func TestStreamLookAheadLooksPastABlankLineForThePayload(t *testing.T) {
	setStreamingTimeout(t)
	body := &recordingBody{reader: strings.NewReader("\n\n" + `data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}` + "\n\n")}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "the envelope behind the blank line is still an error")
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Empty(t, recorder.Body.String(), "no chunk is written when the error is the whole answer")
}

// TestStreamLookAheadLooksPastAnEmptyEventForThePayload covers the same shape
// written with an empty data line before the blank line. Neither the empty data
// line nor the blank line states anything, so both must be read past for the
// envelope in the next event to answer for the stream.
func TestStreamLookAheadLooksPastAnEmptyEventForThePayload(t *testing.T) {
	setStreamingTimeout(t)
	body := &recordingBody{reader: strings.NewReader("data:\n\n" + `data: {"error":{"code":429,"message":"quota exhausted","status":"RESOURCE_EXHAUSTED"}}` + "\n\n")}
	adaptor, c, recorder, info, resp := newStreamResponse(t, body)

	_, apiErr := adaptor.DoResponse(c, resp, info)
	require.NotNil(t, apiErr, "the envelope behind the empty event is still an error")
	assert.Equal(t, types.ErrorCodeBadResponseBody, apiErr.GetErrorCode())
	assert.Empty(t, recorder.Body.String(), "no chunk is written when the error is the whole answer")
}

// setStreamingTimeoutSeconds pins the idle limit a test needs, since the
// look-ahead bounded by it and the timer behind the read share the value.
func setStreamingTimeoutSeconds(t *testing.T, seconds int) {
	t.Helper()
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = seconds
	t.Cleanup(func() { constant.StreamingTimeout = previous })
}
