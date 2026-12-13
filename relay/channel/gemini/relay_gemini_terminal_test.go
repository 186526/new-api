package gemini

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// geminiFilterBlockedFrame is the frame Antigravity answered with when its
// content filter replaced a whole request: HTTP 200, one frame, a candidate
// holding the refusal text, and neither finishReason nor usageMetadata. A
// client that requires a chunk carrying finish_reason reads that as a stream
// cut short.
const geminiFilterBlockedFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"This request was blocked by Gemini's filters."}]}}]}`

// geminiNormalStopFrame is the last frame of a normal Antigravity answer.
const geminiNormalStopFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11},"modelVersion":"gemini-4-hydrogen"}`

func newGeminiChatStreamCase(t *testing.T, format types.RelayFormat) (*gin.Context, *relaycommon.RelayInfo, *httptest.ResponseRecorder) {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat: format,
		ChannelMeta: &relaycommon.ChannelMeta{
			UpstreamModelName: "gemini-4-hydrogen",
		},
	}
	return c, info, recorder
}

// geminiChatStreamFrames reads the recorder body the way an SSE client does:
// one JSON document per data line, [DONE] excluded.
func geminiChatStreamFrames(t *testing.T, body string) []string {
	t.Helper()
	frames := make([]string, 0)
	for line := range strings.SplitSeq(body, "\n") {
		payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		frames = append(frames, payload)
	}
	return frames
}

// geminiChatFinishedFrames applies the predicate a calling proxy applies: a
// chunk counts as terminal when one of its choices carries a finish_reason that
// exists, is not null, and is not empty.
func geminiChatFinishedFrames(frames []string) []string {
	finished := make([]string, 0, 1)
	for _, frame := range frames {
		for _, choice := range gjson.Get(frame, "choices").Array() {
			reason := choice.Get("finish_reason")
			if reason.Exists() && reason.Type != gjson.Null && reason.String() != "" {
				finished = append(finished, frame)
				break
			}
		}
	}
	return finished
}

func geminiChatStreamBody(frames ...string) *http.Response {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	body.WriteString("data: [DONE]\n\n")
	return &http.Response{Body: io.NopCloser(strings.NewReader(body.String()))}
}

// geminiChatStreamBodyWithoutDone is the body of an upstream that closed its
// connection without writing the [DONE] sentinel.
func geminiChatStreamBodyWithoutDone(frames ...string) *http.Response {
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	return &http.Response{Body: io.NopCloser(strings.NewReader(body.String()))}
}

// geminiFailingReader yields a fixed prefix and then reports a read error, the
// way a connection that breaks after a whole frame looks to the scanner.
type geminiFailingReader struct {
	data []byte
	err  error
}

func (r *geminiFailingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

// geminiChatStreamBodyThenReadError delivers the frames and then fails the
// next read.
func geminiChatStreamBodyThenReadError(t *testing.T, frames ...string) *http.Response {
	t.Helper()
	var body strings.Builder
	for _, frame := range frames {
		body.WriteString("data: ")
		body.WriteString(frame)
		body.WriteString("\n\n")
	}
	return &http.Response{Body: io.NopCloser(&geminiFailingReader{data: []byte(body.String()), err: errors.New("read failed")})}
}

// TestGeminiChatStreamHandlerTruncationWritesNoTerminalFrame pins what a
// stream cut short leaves the client with: the frames the upstream delivered
// and nothing else. No chunk carrying finish_reason is invented, no [DONE] is
// written, and the status records the truncation so the consume log and the
// outcome metrics read a failure instead of a delivered answer.
func TestGeminiChatStreamHandlerTruncationWritesNoTerminalFrame(t *testing.T) {
	tests := []struct {
		name   string
		frames []string
		// wantFrames pins the whole frame count: the start chunk plus every
		// upstream frame, with no terminal chunk appended.
		wantFrames int
	}{
		{
			name:       "content filter replaced the whole answer",
			frames:     []string{geminiFilterBlockedFrame},
			wantFrames: 2,
		},
		{
			name: "content then end without a finish reason",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Partial answer"}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":" that stopped early."}]}}]}`,
			},
			wantFrames: 3,
		},
		{
			name: "usage only frame without a finish reason",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
				`{"candidates":[],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`,
			},
			wantFrames: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
			usage, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyWithoutDone(tt.frames...))
			require.Nil(t, apiErr)
			require.NotNil(t, usage)

			frames := geminiChatStreamFrames(t, recorder.Body.String())
			require.Len(t, frames, tt.wantFrames, "frames: %v", frames)
			assert.Empty(t, geminiChatFinishedFrames(frames), "a truncated stream must not carry finish_reason: %v", frames)
			assert.NotContains(t, recorder.Body.String(), "[DONE]")

			require.NotNil(t, info.StreamStatus)
			t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
			assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
			assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), info.StreamStatus.ResponseOutcome())
			assert.Equal(t, 1, info.StreamStatus.TotalErrorCount())
		})
	}
}

// TestGeminiChatStreamHandlerClosesOnUpstreamFinishReason covers the shapes an
// upstream answer takes when it did finish: exactly one chunk carries
// finish_reason, it is the upstream frame that carried the reason, and the
// stream still ends on [DONE].
func TestGeminiChatStreamHandlerClosesOnUpstreamFinishReason(t *testing.T) {
	tests := []struct {
		name             string
		frames           []string
		wantFinishReason string
		// wantFrames pins the whole frame count, so a run that emits a second
		// terminal chunk fails here rather than passing on the last frame.
		wantFrames int
	}{
		{
			name: "STOP frame carries the finish reason itself",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
				geminiNormalStopFrame,
			},
			wantFinishReason: types.FinishReasonStop,
			// start chunk, the text frame, the STOP frame; no extra terminal.
			wantFrames: 3,
		},
		{
			name: "max output tokens",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Cut off"}]},"finishReason":"MAX_TOKENS"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`,
			},
			wantFinishReason: types.FinishReasonLength,
			wantFrames:       2,
		},
		{
			name: "safety block",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"SAFETY"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":0,"totalTokenCount":9}}`,
			},
			wantFinishReason: types.FinishReasonContentFilter,
			wantFrames:       2,
		},
		{
			name: "tool call then STOP",
			frames: []string{
				`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"q":"x"}}}]}}]}`,
				`{"candidates":[{"content":{"role":"model","parts":[{"text":""}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`,
			},
			wantFinishReason: types.FinishReasonToolCalls,
			// start chunk (carrying the call), the call frame, the STOP frame.
			wantFrames: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
			_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(tt.frames...))
			require.Nil(t, apiErr)

			frames := geminiChatStreamFrames(t, recorder.Body.String())
			require.Len(t, frames, tt.wantFrames, "frames: %v", frames)
			finished := geminiChatFinishedFrames(frames)
			require.Len(t, finished, 1, "frames carrying finish_reason: %v", frames)
			assert.Equal(t, frames[len(frames)-1], finished[0])
			assert.Equal(t, tt.wantFinishReason, gjson.Get(finished[0], "choices.0.finish_reason").String(), finished[0])

			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
			assert.Zero(t, info.StreamStatus.TotalErrorCount())
			assert.Equal(t, 1, strings.Count(recorder.Body.String(), "[DONE]"))
		})
	}
}

// TestGeminiChatStreamHandlerReadErrorAfterFinishKeepsTheDeliveredAnswer replays
// the upstream that delivered a whole STOP frame and then broke the connection.
// The frame is already with the client, so the handler must not append a second
// terminal chunk or [DONE], must not turn the delivered answer into a failure,
// and must return the usage so the request settles instead of refunding. The end
// reason keeps describing the transport: the connection did break, and the log
// carries both facts.
func TestGeminiChatStreamHandlerReadErrorAfterFinishKeepsTheDeliveredAnswer(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	usage, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyThenReadError(t,
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
		geminiNormalStopFrame,
	))
	require.Nil(t, apiErr, "a delivered answer must not be reported as a failure")
	require.NotNil(t, usage)
	assert.NotZero(t, usage.TotalTokens, "the usage the upstream delivered must reach settlement")

	body := recorder.Body.String()
	frames := geminiChatStreamFrames(t, body)
	require.Len(t, frames, 3, "frames: %v", frames)
	assert.NotContains(t, body, "[DONE]")
	assert.Len(t, geminiChatFinishedFrames(frames), 1, "only the upstream STOP frame may carry finish_reason: %v", frames)

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, relaycommon.StreamEndReasonScannerErr, info.StreamStatus.EndReason())
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	assert.Zero(t, info.StreamStatus.TotalErrorCount(), "a transport error after the delivered frame records no soft error")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
}

// TestGeminiChatStreamHandlerMalformedAfterFinishKeepsTheDeliveredAnswer covers
// the upstream that delivered the STOP frame and then a frame that does not
// parse. Nothing the client still needed was lost, so the frame records no
// error, the request stays a success, and no second terminal frame follows.
func TestGeminiChatStreamHandlerMalformedAfterFinishKeepsTheDeliveredAnswer(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	usage, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyWithoutDone(
		geminiNormalStopFrame,
		`{not a frame`,
	))
	require.Nil(t, apiErr, "a frame after the delivered terminal must not refund the request")
	require.NotNil(t, usage)
	assert.NotZero(t, usage.TotalTokens)

	body := recorder.Body.String()
	frames := geminiChatStreamFrames(t, body)
	require.Len(t, frames, 2, "frames: %v", frames)
	assert.NotContains(t, body, "[DONE]")
	assert.Len(t, geminiChatFinishedFrames(frames), 1, "only the upstream STOP frame may carry finish_reason: %v", frames)

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	assert.Zero(t, info.StreamStatus.TotalErrorCount(), "a frame the client never needed records no error entry")
	assert.True(t, info.StreamStatus.DeliveredTerminal())
}

// TestGeminiChatStreamHandlerEndsWithoutDoneOnEOF covers an upstream that
// closed the stream cleanly and wrote neither a finish reason nor [DONE]. The
// clean close must not be turned into a completed answer.
func TestGeminiChatStreamHandlerEndsWithoutDoneOnEOF(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyWithoutDone(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}]}`,
	))
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	assert.NotContains(t, body, "[DONE]")
	assert.Empty(t, geminiChatFinishedFrames(geminiChatStreamFrames(t, body)))

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason())
	assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), info.StreamStatus.ResponseOutcome())
}

// TestGeminiChatStreamHandlerDoneOnlyStreamKeepsTheEmptyAnswer covers an
// upstream that answered with the chat end marker alone. This stream carries no
// frame to cut short: the upstream said the answer was over before writing any
// content. The handler must close it the way it closes an answer that carried
// content, with one chunk carrying finish_reason and the [DONE] marker, and must
// record it as completed rather than incomplete. A truncated stream keeps the
// stricter shape its own tests pin.
func TestGeminiChatStreamHandlerDoneOnlyStreamKeepsTheEmptyAnswer(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	usage, apiErr := GeminiChatStreamHandler(c, info, &http.Response{
		Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n")),
	})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)

	body := recorder.Body.String()
	t.Logf("bodyLen=%d body=%q", len(body), body)
	frames := geminiChatStreamFrames(t, body)
	require.Len(t, frames, 1, "frames: %v", frames)
	finished := geminiChatFinishedFrames(frames)
	require.Len(t, finished, 1, "the empty answer must end with one chunk carrying finish_reason: %v", frames)
	assert.Equal(t, types.FinishReasonStop, gjson.Get(finished[0], "choices.0.finish_reason").String())
	assert.Equal(t, 1, strings.Count(body, "[DONE]"))
	assert.True(t, strings.HasSuffix(body, "data: [DONE]\n\n"), "the end marker must close the stream: %q", body)

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	assert.Zero(t, info.StreamStatus.TotalErrorCount())
	assert.True(t, info.StreamStatus.Complete())
}

// geminiChatStreamBodyDoneThenReadError delivers the [DONE] marker and then
// fails the next read, the way a connection that breaks after a whole stream
// looks to the scanner.
func geminiChatStreamBodyDoneThenReadError(t *testing.T) *http.Response {
	t.Helper()
	return &http.Response{Body: io.NopCloser(&geminiFailingReader{data: []byte("data: [DONE]\n\n"), err: errors.New("read failed")})}
}

// TestGeminiChatStreamHandlerContentThenDoneWithoutFinishReasonStaysTruncated
// pins the boundary of the exception above: an upstream that wrote a frame and
// then stopped on the end marker without a finish reason delivered an answer
// that was cut short. It keeps the strict shape, so the exception can never
// widen into "any stream that ends on [DONE]".
func TestGeminiChatStreamHandlerContentThenDoneWithoutFinishReasonStaysTruncated(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Partial answer"}]}}]}`,
	))
	require.Nil(t, apiErr)

	body := recorder.Body.String()
	t.Logf("bodyLen=%d body=%q", len(body), body)
	frames := geminiChatStreamFrames(t, body)
	assert.Empty(t, geminiChatFinishedFrames(frames), "a stream cut short must not carry finish_reason: %v", frames)
	assert.NotContains(t, body, "[DONE]")

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())
	assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), info.StreamStatus.ResponseOutcome())
	assert.NotZero(t, info.StreamStatus.TotalErrorCount())
}

// geminiNativeFinishedFrames applies the predicate a Gemini client applies: a
// frame ends the answer when one of its candidates carries a finishReason that
// exists, is not null, is not empty, and is not FINISH_REASON_UNSPECIFIED.
func geminiNativeFinishedFrames(frames []string) []string {
	finished := make([]string, 0, 1)
	for _, frame := range frames {
		for _, candidate := range gjson.Get(frame, "candidates").Array() {
			reason := candidate.Get("finishReason")
			if !reason.Exists() || reason.Type == gjson.Null {
				continue
			}
			if value := reason.String(); value != "" && value != "FINISH_REASON_UNSPECIFIED" {
				finished = append(finished, frame)
				break
			}
		}
	}
	return finished
}

// geminiChatStreamBodyDoneOnly is the upstream that answered with the chat end
// marker and nothing else.
func geminiChatStreamBodyDoneOnly() *http.Response {
	return &http.Response{Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}
}

// refusingWriter fails every write, the way a connection the client already
// closed looks to the handler.
type refusingWriter struct {
	gin.ResponseWriter
}

func (w *refusingWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (w *refusingWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (w *refusingWriter) Flush()                          {}

// TestGeminiChatStreamHandlerDoneOnlyStreamWriteFailureIsNotDelivered pins the
// other half of the Gemini client close path: the terminal frame is written by
// the handler itself, so the delivery mark must follow that write and never
// precede it. A writer that refuses every write leaves the client with nothing,
// and the request must read that as a failure — an error, no completion, no
// delivered terminal, a recorded handling failure, and no refund claimed as
// charged. Before sendGeminiStreamResults reported the writer's error both marks
// fired here and the request settled completed on a dead connection.
func TestGeminiChatStreamHandlerDoneOnlyStreamWriteFailureIsNotDelivered(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatGemini)
	c.Writer = &refusingWriter{ResponseWriter: c.Writer}

	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyDoneOnly())

	body := recorder.Body.String()
	t.Logf("apiErrNil=%t bodyLen=%d body=%q", apiErr == nil, len(body), body)
	require.NotNil(t, apiErr, "a terminal frame the writer refused is not a delivered answer")
	assert.Zero(t, len(body), "nothing reached the client")

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d delivered=%t complete=%t handlingFailed=%t cancel=%s",
		info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount(),
		info.StreamStatus.DeliveredTerminal(), info.StreamStatus.Complete(),
		info.StreamStatus.HandlingFailed(), info.StreamStatus.Observation().CancelSource)
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"the frame the client never received must not be counted as delivered")
	assert.False(t, info.StreamStatus.Complete())
	assert.True(t, info.StreamStatus.HandlingFailed(), "the refused write is a handling failure")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
}

// TestGeminiChatStreamHandlerDoneOnlyStreamClosesAGeminiClient covers the same
// input as the OpenAI test above for the third client protocol. A Gemini client
// reads its conclusion from a candidate's finishReason, and the final usage
// frame carries only usage, so the close path has to write the frame carrying
// that reason itself. Without it the client reads the empty answer as an
// unfinished turn while the request is settled as completed.
func TestGeminiChatStreamHandlerDoneOnlyStreamClosesAGeminiClient(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatGemini)
	usage, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyDoneOnly())
	require.Nil(t, apiErr)
	require.NotNil(t, usage)

	body := recorder.Body.String()
	t.Logf("bodyLen=%d body=%q", len(body), body)
	frames := geminiChatStreamFrames(t, body)
	finished := geminiNativeFinishedFrames(frames)
	require.Len(t, finished, 1, "a Gemini client must read exactly one terminal frame: %v", frames)
	assert.Equal(t, "STOP", gjson.Get(finished[0], "candidates.0.finishReason").String())

	require.NotNil(t, info.StreamStatus)
	t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())
	assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
	assert.Zero(t, info.StreamStatus.TotalErrorCount())
	assert.True(t, info.StreamStatus.Complete())
	assert.True(t, info.StreamStatus.DeliveredTerminal())
}

// TestGeminiChatStreamHandlerGeminiClientKeepsTheStrictShapes pins the boundary
// for a Gemini client: the [DONE]-alone exception must not widen into any stream
// that ends on the marker. A frame written and then cut short still gets no
// terminal frame, no completion, and the error entry that records it.
func TestGeminiChatStreamHandlerGeminiClientKeepsTheStrictShapes(t *testing.T) {
	tests := []struct {
		name   string
		body   func(*testing.T, ...string) *http.Response
		frames []string
	}{
		{
			name:   "content then [DONE] without a finish reason",
			frames: []string{`{"candidates":[{"content":{"role":"model","parts":[{"text":"Partial answer"}]}}]}`},
		},
		{
			name:   "content then a read error before [DONE]",
			body:   geminiChatStreamBodyThenReadError,
			frames: []string{`{"candidates":[{"content":{"role":"model","parts":[{"text":"Partial answer"}]}}]}`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatGemini)
			var requestBody *http.Response
			if tt.body != nil {
				requestBody = tt.body(t, tt.frames...)
			} else {
				requestBody = geminiChatStreamBody(tt.frames...)
			}
			_, apiErr := GeminiChatStreamHandler(c, info, requestBody)
			require.Nil(t, apiErr)

			bodyText := recorder.Body.String()
			t.Logf("bodyLen=%d body=%q", len(bodyText), bodyText)
			assert.Empty(t, geminiNativeFinishedFrames(geminiChatStreamFrames(t, bodyText)),
				"a stream cut short must not carry a finishReason: %q", bodyText)

			require.NotNil(t, info.StreamStatus)
			t.Logf("end_reason=%s outcome=%s errors=%d", info.StreamStatus.EndReason(), info.StreamStatus.ResponseOutcome(), info.StreamStatus.TotalErrorCount())
			assert.Equal(t, string(relaycommon.ResponseOutcomeIncomplete), info.StreamStatus.ResponseOutcome())
			assert.NotZero(t, info.StreamStatus.TotalErrorCount())
			assert.False(t, info.StreamStatus.DeliveredTerminal())
		})
	}
}

// TestGeminiChatStreamHandlerReadErrorAfterDoneClosesBothClientFormats pins the
// shape the reviewer called out as unpinned: a read error that arrives after the
// upstream already wrote [DONE]. The scanner stopped on the marker, so the whole
// answer is the marker and nothing was cut short. Both client formats close the
// stream, and the OpenAI client still reads exactly one chunk carrying
// finish_reason.
func TestGeminiChatStreamHandlerReadErrorAfterDoneClosesBothClientFormats(t *testing.T) {
	t.Run("OpenAI client", func(t *testing.T) {
		c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
		_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyDoneThenReadError(t))
		require.Nil(t, apiErr)

		body := recorder.Body.String()
		frames := geminiChatStreamFrames(t, body)
		finished := geminiChatFinishedFrames(frames)
		require.Len(t, finished, 1, "the closed answer carries exactly one finish_reason: %v", frames)
		assert.Equal(t, types.FinishReasonStop, gjson.Get(finished[0], "choices.0.finish_reason").String())
		assert.Equal(t, 1, strings.Count(body, "[DONE]"))

		require.NotNil(t, info.StreamStatus)
		assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())
		assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
		assert.Zero(t, info.StreamStatus.TotalErrorCount())
	})

	t.Run("Gemini client", func(t *testing.T) {
		c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatGemini)
		_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBodyDoneThenReadError(t))
		require.Nil(t, apiErr)

		body := recorder.Body.String()
		frames := geminiChatStreamFrames(t, body)
		finished := geminiNativeFinishedFrames(frames)
		require.Len(t, finished, 1, "the closed answer carries exactly one finishReason: %q", body)
		assert.Equal(t, "STOP", gjson.Get(finished[0], "candidates.0.finishReason").String())

		require.NotNil(t, info.StreamStatus)
		assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())
		assert.Equal(t, string(relaycommon.ResponseOutcomeCompleted), info.StreamStatus.ResponseOutcome())
		assert.Zero(t, info.StreamStatus.TotalErrorCount())
		assert.True(t, info.StreamStatus.DeliveredTerminal())
	})
}

// TestGeminiChatStreamHandlerKeepsAssistantText guards the truncation path from
// replacing the answer: the refusal text the upstream sent must still reach the
// client.
func TestGeminiChatStreamHandlerKeepsAssistantText(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(geminiFilterBlockedFrame))
	require.Nil(t, apiErr)

	var text strings.Builder
	for _, frame := range geminiChatStreamFrames(t, recorder.Body.String()) {
		text.WriteString(gjson.Get(frame, "choices.0.delta.content").String())
	}
	assert.Equal(t, "This request was blocked by Gemini's filters.", text.String())
}

// geminiClaudeStreamTail reads an Anthropic SSE recorder body: the event names
// in order, and every non-empty delta.stop_reason.
func geminiClaudeStreamTail(t *testing.T, body string) (events []string, stopReasons []string) {
	t.Helper()
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSpace(line)
		if event, ok := strings.CutPrefix(line, "event:"); ok {
			events = append(events, strings.TrimSpace(event))
			continue
		}
		payload, ok := strings.CutPrefix(line, "data:")
		if !ok {
			continue
		}
		payload = strings.TrimSpace(payload)
		if payload == "" || payload == "[DONE]" {
			continue
		}
		assert.NotEqual(t, "chat.completion.chunk", gjson.Get(payload, "object").String(), payload)
		if reason := gjson.Get(payload, "delta.stop_reason"); reason.Exists() && reason.String() != "" {
			stopReasons = append(stopReasons, reason.String())
		}
	}
	return events, stopReasons
}

// TestGeminiChatStreamHandlerClaudeTruncationWritesNoStop pins the Claude lane
// on a truncated answer: message_start and the content blocks the upstream
// delivered reach the client, and nothing closes a turn the upstream never
// finished.
func TestGeminiChatStreamHandlerClaudeTruncationWritesNoStop(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatClaude)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}

	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(geminiFilterBlockedFrame))
	require.Nil(t, apiErr)

	events, stopReasons := geminiClaudeStreamTail(t, recorder.Body.String())
	require.Contains(t, events, "message_start")
	assert.NotContains(t, events, "message_delta")
	assert.NotContains(t, events, "message_stop")
	assert.Empty(t, stopReasons)
	assert.NotContains(t, recorder.Body.String(), "[DONE]")
}

// TestGeminiChatStreamHandlerClaudeToolTurnStopsOnToolUse keeps the Claude lane
// reporting a tool turn as tool_use. The STOP frame of a tool turn carries no
// call part of its own, and its finish reason is cleared before the converter
// sees it; a stop reason on that frame would overwrite the tool_calls the call
// frame recorded and the Anthropic client would end the agent loop. A turn that
// never reported a finish reason is truncated and gets no stop at all.
func TestGeminiChatStreamHandlerClaudeToolTurnStopsOnToolUse(t *testing.T) {
	const toolFrame = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"q":"x"}}}]}}]}`
	const combinedFrame = `{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"lookup","args":{"q":"x"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`
	const textFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"Partial"}]}}]}`
	const textStopFrame = `{"candidates":[{"content":{"role":"model","parts":[{"text":"done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":2,"totalTokenCount":11}}`

	tests := []struct {
		name      string
		frames    []string
		wantStops string
	}{
		{
			name:      "call frame then empty STOP frame",
			frames:    []string{toolFrame, geminiNormalStopFrame},
			wantStops: "tool_use",
		},
		{
			name:      "call and STOP in one frame",
			frames:    []string{combinedFrame},
			wantStops: "tool_use",
		},
		{
			name:      "call frame then text STOP frame",
			frames:    []string{toolFrame, textStopFrame},
			wantStops: "tool_use",
		},
		{
			// No frame carried a finish reason, so the turn is truncated.
			name:      "call frame only",
			frames:    []string{toolFrame},
			wantStops: "",
		},
		{
			name:      "text frame then STOP frame",
			frames:    []string{textFrame, textStopFrame},
			wantStops: "end_turn",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatClaude)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info.ClaudeConvertInfo = &relaycommon.ClaudeConvertInfo{LastMessagesType: relaycommon.LastMessageTypeNone}

			_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(tt.frames...))
			require.Nil(t, apiErr)

			events, stopReasons := geminiClaudeStreamTail(t, recorder.Body.String())
			if tt.wantStops == "" {
				assert.Equal(t, 0, strings.Count(strings.Join(events, ","), "message_delta"))
				assert.Equal(t, 0, strings.Count(strings.Join(events, ","), "message_stop"))
				assert.Empty(t, stopReasons)
				return
			}
			// The tail shape stays one message_delta and one message_stop.
			assert.Equal(t, 1, strings.Count(strings.Join(events, ","), "message_delta"))
			assert.Equal(t, 1, strings.Count(strings.Join(events, ","), "message_stop"))
			require.Len(t, stopReasons, 1)
			assert.Equal(t, tt.wantStops, stopReasons[0])
		})
	}
}

// TestGeminiChatStreamHandlerUsageDeliveredOnce keeps the usage on the one
// chunk the client reads it from. The upstream attached usageMetadata to
// intermediate frames, the start chunk repeats nothing, and the final usage
// chunk closes the stream, so the whole body carries exactly one usage object.
func TestGeminiChatStreamHandlerUsageDeliveredOnce(t *testing.T) {
	c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
	info.ShouldIncludeUsage = true
	info.SetEstimatePromptTokens(12)
	_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(
		`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":1,"totalTokenCount":10}}`,
		geminiNormalStopFrame,
	))
	require.Nil(t, apiErr)

	frames := geminiChatStreamFrames(t, recorder.Body.String())
	require.NotEmpty(t, frames)

	withUsage := make([]string, 0, 1)
	for _, frame := range frames {
		if usage := gjson.Get(frame, "usage"); usage.Exists() && usage.Type != gjson.Null {
			withUsage = append(withUsage, frame)
		}
	}
	require.Len(t, withUsage, 1, "frames: %v", frames)
	// The one usage object is the final usage chunk: no choices, no reason.
	assert.Zero(t, gjson.Get(withUsage[0], "choices.#").Int(), withUsage[0])
	assert.Equal(t, int64(9), gjson.Get(withUsage[0], "usage.prompt_tokens").Int(), withUsage[0])

	// The stream still ends on the chunk carrying the reason, not on the usage.
	finished := geminiChatFinishedFrames(frames)
	require.Len(t, finished, 1)
	assert.Equal(t, types.FinishReasonStop, gjson.Get(finished[0], "choices.0.finish_reason").String())
}

// TestGeminiChatStreamHandlerTerminalChunkUsageFollowsIncludeUsage keeps
// stream_options.include_usage deciding whether the client sees a usage object.
func TestGeminiChatStreamHandlerTerminalChunkUsageFollowsIncludeUsage(t *testing.T) {
	tests := []struct {
		name         string
		includeUsage bool
		wantUsage    int
	}{
		{name: "client asked for usage", includeUsage: true, wantUsage: 1},
		{name: "client did not ask for usage", includeUsage: false, wantUsage: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, info, recorder := newGeminiChatStreamCase(t, types.RelayFormatOpenAI)
			info.ShouldIncludeUsage = tt.includeUsage
			info.SetEstimatePromptTokens(12)
			_, apiErr := GeminiChatStreamHandler(c, info, geminiChatStreamBody(
				`{"candidates":[{"content":{"role":"model","parts":[{"text":"Hello"}]}}],"usageMetadata":{"promptTokenCount":9,"candidatesTokenCount":1,"totalTokenCount":10}}`,
				geminiNormalStopFrame,
			))
			require.Nil(t, apiErr)

			frames := geminiChatStreamFrames(t, recorder.Body.String())
			// start chunk, the text frame, the STOP frame, and the final usage
			// chunk when include_usage asked for it.
			wantFrames := 3
			if tt.includeUsage {
				wantFrames = 4
			}
			require.Len(t, frames, wantFrames, "frames: %v", frames)

			withUsage := 0
			for _, frame := range frames {
				if usage := gjson.Get(frame, "usage"); usage.Exists() && usage.Type != gjson.Null {
					withUsage++
				}
			}
			assert.Equal(t, tt.wantUsage, withUsage)

			// Either way the stream still ends on the chunk carrying the reason.
			finished := geminiChatFinishedFrames(frames)
			require.Len(t, finished, 1)
			assert.Equal(t, types.FinishReasonStop, gjson.Get(finished[0], "choices.0.finish_reason").String())
		})
	}
}
