package openai

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chatToResponsesTruncationResult holds what the lane returned for one stream.
type chatToResponsesTruncationResult struct {
	usage *dto.Usage
	err   *types.NewAPIError
}

// newChatToResponsesTruncationCase runs the Chat-to-Responses stream lane on a
// chat upstream body. The client stays connected: these cases are about what the
// lane tells a client that is still reading.
func newChatToResponsesTruncationCase(t *testing.T, body string) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, chatToResponsesTruncationResult) {
	t.Helper()
	recorder, info, result, _ := runChatToResponsesTruncationCase(t, strings.NewReader(body))
	return recorder, info, result
}

// runChatToResponsesTruncationCase is the same run with the upstream body
// supplied by the caller, so a case can keep the body open while it acts on the
// response. The returned context is the request the lane wrote to.
func runChatToResponsesTruncationCase(t *testing.T, body io.Reader) (*httptest.ResponseRecorder, *relaycommon.RelayInfo, chatToResponsesTruncationResult, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "responses-test")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(body),
	}
	info := &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAIResponses,
		IsStream:           true,
		DisablePing:        true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp)
	return recorder, info, chatToResponsesTruncationResult{usage: usage, err: apiErr}, c
}

// chatChunk builds one Chat Completions SSE frame.
func chatChunk(fields string) string {
	return `data: {"id":"chatcmpl_1","object":"chat.completion.chunk","created":1710000000,"model":"gpt-test",` + fields + "}\n\n"
}

// captureEndLogs redirects the two writers the relay logs to, so a test can tell
// the scanner's end line at INFO from the same line at ERR.
func captureEndLogs(t *testing.T) (infoLog, errorLog *bytes.Buffer) {
	t.Helper()
	infoLog, errorLog = &bytes.Buffer{}, &bytes.Buffer{}
	previousInfo, previousError := gin.DefaultWriter, gin.DefaultErrorWriter
	gin.DefaultWriter, gin.DefaultErrorWriter = infoLog, errorLog
	t.Cleanup(func() {
		gin.DefaultWriter, gin.DefaultErrorWriter = previousInfo, previousError
	})
	return infoLog, errorLog
}

// TestChatToResponsesTruncatedStreamIsNotACompletion pins the answer a chat
// upstream that closed mid-answer gets. Before the fix the lane finalized the
// converted state, whose status still read completed, and told the client
// response.completed with a partial answer: nothing in the stream said the
// answer had been cut short.
func TestChatToResponsesTruncatedStreamIsNotACompletion(t *testing.T) {
	infoLog, errorLog := captureEndLogs(t)

	body := chatChunk(`"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]`) +
		chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`)

	recorder, info, result := newChatToResponsesTruncationCase(t, body)

	require.Nil(t, result.err, "a stream that already reached the client settles instead of failing the request")
	require.NotNil(t, result.usage, "the usage the upstream produced is still settled")
	assert.Equal(t, 10, result.usage.PromptTokens, "the request settles for the prompt it cost")
	assert.Equal(t, 1, result.usage.CompletionTokens, "and the partial answer it produced")

	got := recorder.Body.String()
	assert.Contains(t, got, "event: response.created")
	assert.Contains(t, got, `"delta":"hello"`)
	assert.Contains(t, got, "event: response.failed", "the client is told the answer stopped early: %q", got)
	assert.Contains(t, got, chatToResponsesTruncatedStreamMessage)
	assert.NotContains(t, got, "event: response.completed",
		"a stream the upstream never finished is not reported as complete")

	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.OutcomeSnapshot().TerminalRequired,
		"this lane synthesizes its terminal after the scan, so it declares no protocol terminal")
	assert.Equal(t, string(relaycommon.ResponseOutcomeFailed), info.StreamStatus.ResponseOutcome())
	assert.True(t, info.StreamStatus.IncompleteEnd())
	assert.False(t, info.StreamStatus.Complete())
	assert.False(t, info.StreamStatus.DeliveredTerminal(), "a failed stream is not a delivered answer")
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))

	// The scanner wrote its end line from the pre-scan verdict, so the
	// truncated shape is the one where it is INFO while the readers say
	// error. The lane's own post-scan line carries the readers' verdict, and
	// it is the line an operator greps for.
	assert.Contains(t, errorLog.String(), chatToResponsesTruncatedStreamLog,
		"the post-scan failure is logged at ERR: %q", errorLog.String())
	assert.Contains(t, errorLog.String(), "reason=eof",
		"the line names the reason the status settled on")
	assert.Contains(t, infoLog.String(), "stream ended:",
		"the scanner's line is the documented pre-scan verdict for this lane")
	assert.NotContains(t, errorLog.String(), "stream ended:",
		"and it is not duplicated at ERR")
}

// TestChatToResponsesErrorFrameAfterContentKeepsItsClassification pins the shape
// where the upstream answers with content and then fails the stream with its own
// error frame. That frame is the failure the request has, and the scanner records
// it with its code and type. The truncation branch runs after the scan for the
// same stream, because an error frame names no ending either; it must not replace
// the recorded classification with its own, or a request the upstream rejected as
// an over-long context is sampled as a channel failure and can disable the
// channel. The scanner's end line is already the error line for this stream, so
// the branch must not add a second one.
func TestChatToResponsesErrorFrameAfterContentKeepsItsClassification(t *testing.T) {
	infoLog, errorLog := captureEndLogs(t)

	body := chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`) +
		"data: {\"error\":{\"message\":\"context too long\",\"type\":\"invalid_request_error\",\"code\":\"context_length_exceeded\"}}\n\n"

	recorder, info, result := newChatToResponsesTruncationCase(t, body)

	require.Nil(t, result.err, "a stream that already reached the client settles instead of failing the request")
	require.NotNil(t, result.usage)

	got := recorder.Body.String()
	assert.Contains(t, got, `"delta":"hello"`)
	assert.Contains(t, got, "event: response.failed", "the client is told the upstream failed: %q", got)
	assert.NotContains(t, got, "event: response.completed")

	require.NotNil(t, info.StreamStatus)
	outcome := info.StreamStatus.OutcomeSnapshot()
	assert.Equal(t, "context_length_exceeded", outcome.ErrorCode,
		"the code the upstream named decides what the request is, and it stays: %+v", outcome)
	assert.Equal(t, "invalid_request_error", outcome.ErrorType,
		"the type the scanner recorded stays too")
	assert.Equal(t, http.StatusInternalServerError, outcome.ErrorStatus)
	assert.True(t, info.StreamStatus.HasErrors(), "the failure the scanner recorded is kept")
	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil),
		"a request the upstream rejected for its context is not a health sample of the channel")

	assert.NotContains(t, errorLog.String(), chatToResponsesTruncatedStreamLog,
		"the stream failed for a reason the scanner already reported: %q", errorLog.String())
	assert.Equal(t, 1, strings.Count(got, "event: response.failed"),
		"the failure frame the scan wrote is the only one: %q", got)
	assert.Contains(t, errorLog.String(), "stream ended:",
		"the scanner reported this stream at ERR from the failure it recorded")
	assert.NotContains(t, infoLog.String(), "stream ended:",
		"and not at INFO, because the stream it ended was an error")
}

// TestChatToResponsesMalformedFrameAfterContentKeepsItsClassification pins the
// same rule for a frame the relay cannot read after it delivered content. The
// scanner logs the frame and records the failure with the code and type it
// assigned; the truncation branch must keep both and leave the reporting to the
// scanner's own lines.
func TestChatToResponsesMalformedFrameAfterContentKeepsItsClassification(t *testing.T) {
	_, errorLog := captureEndLogs(t)

	body := chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`) +
		"data: {not json\n\n"

	recorder, info, result := newChatToResponsesTruncationCase(t, body)

	require.Nil(t, result.err)
	require.NotNil(t, result.usage)

	got := recorder.Body.String()
	assert.Contains(t, got, `"delta":"hello"`)
	assert.Contains(t, got, "event: response.failed")
	assert.NotContains(t, got, "event: response.completed")

	require.NotNil(t, info.StreamStatus)
	outcome := info.StreamStatus.OutcomeSnapshot()
	assert.Equal(t, string(types.ErrorCodeBadResponseBody), outcome.ErrorCode)
	assert.Equal(t, string(types.ErrorCodeBadResponseBody), outcome.ErrorType,
		"the type the scanner recorded stays instead of the truncation branch's: %+v", outcome)
	assert.True(t, info.StreamStatus.HasErrors())

	assert.NotContains(t, errorLog.String(), chatToResponsesTruncatedStreamLog,
		"the stream already failed on the bad frame: %q", errorLog.String())
	assert.Contains(t, errorLog.String(), "failed to unmarshal chat stream response:")
	assert.Equal(t, 2, strings.Count(errorLog.String(), "\n"),
		"the bad frame and the scanner's end line are the two ERR lines, and there is no third: %q", errorLog.String())
}

// TestChatToResponsesIdleTimeoutKeepsItsRecord pins the third shape the branch
// sees after the scanner reported an error: an upstream that stops sending
// without closing the body. The scanner ends the stream on its timeout and writes
// the error line for it; the truncation branch must leave both the record and the
// line alone instead of restating the end as a truncated answer.
func TestChatToResponsesIdleTimeoutKeepsItsRecord(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 1
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	infoLog, errorLog := captureEndLogs(t)

	reader, writer := io.Pipe()
	defer writer.Close()
	go func() {
		_, _ = io.WriteString(writer, chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`))
	}()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "responses-test")
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       reader,
	}
	info := &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAIResponses,
		IsStream:           true,
		DisablePing:        true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)

	usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Contains(t, recorder.Body.String(), `"delta":"hello"`)

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonTimeout, info.StreamStatus.EndReason())
	outcome := info.StreamStatus.OutcomeSnapshot()
	assert.Equal(t, "", outcome.ErrorCode,
		"the timeout is the recorded cause, and no code the branch invents replaces it: %+v", outcome)
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))

	assert.NotContains(t, errorLog.String(), chatToResponsesTruncatedStreamLog,
		"the scanner's timeout line already reports this stream: %q", errorLog.String())
	assert.Equal(t, 1, strings.Count(errorLog.String(), "\n"),
		"the scanner's end line is the one ERR line: %q", errorLog.String())
	assert.NotContains(t, infoLog.String(), "stream ended:",
		"the scanner reported this end at ERR, not at INFO")
}

// TestChatToResponsesStreamThatNamesItsEndingKeepsItsTerminal pins the paths the
// fix must not change: a chat stream that named an ending keeps the event the
// bridge already chose for it. The upstream names it either on a chunk's
// finish_reason or with the [DONE] marker, and the marker is what most
// OpenAI-compatible relays send after the last chunk.
// The scanner's own end line must agree with the three readers that classify the
// same stream, so each healthy case is asserted at INFO, not at ERR.
func TestChatToResponsesStreamThatNamesItsEndingKeepsItsTerminal(t *testing.T) {
	doneOnlyBody := chatChunk(`"choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]`) +
		chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`) +
		"data: [DONE]\n\n"

	for _, tc := range []struct {
		name         string
		finishReason string
		done         bool
		body         string
		wantEvent    string
		wantReason   string
		wantComplete bool
		wantOutcome  perfmetrics.Outcome
	}{
		{
			// No chunk carries a finish_reason; the upstream closes the answer
			// with the marker. The scanner consumes [DONE] itself and never
			// hands it to the callback, so the lane reads it from the end
			// reason instead. This is the shape most OpenAI-compatible relays
			// and proxies send, and it was not cut short.
			name:         "no finish_reason closes on the done marker",
			body:         doneOnlyBody,
			wantEvent:    "event: response.completed",
			wantComplete: true,
			wantOutcome:  perfmetrics.OutcomeSuccess,
		},
		{
			name:         "stop completes",
			finishReason: "stop",
			done:         true,
			wantEvent:    "event: response.completed",
			wantComplete: true,
			wantOutcome:  perfmetrics.OutcomeSuccess,
		},
		{
			name:         "stop completes without the done marker",
			finishReason: "stop",
			// A chat upstream that named its ending and then closed is a
			// legitimate completion; the marker is an extra frame, not the fact.
			done:         false,
			wantEvent:    "event: response.completed",
			wantComplete: true,
			wantOutcome:  perfmetrics.OutcomeSuccess,
		},
		{
			name:         "length is incomplete on max tokens",
			finishReason: "length",
			done:         true,
			wantEvent:    "event: response.incomplete",
			wantReason:   `"reason":"max_output_tokens"`,
			// An incomplete the caller asked for by capping the answer is
			// explainable, so it is neither a failure nor an incomplete end.
			wantComplete: true,
			wantOutcome:  perfmetrics.OutcomeSuccess,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			infoLog, errorLog := captureEndLogs(t)

			body := tc.body
			if body == "" {
				body = chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`) +
					chatChunk(`"choices":[{"index":0,"delta":{},"finish_reason":"`+tc.finishReason+`"}]`)
				if tc.done {
					body += "data: [DONE]\n\n"
				}
			}

			recorder, info, result := newChatToResponsesTruncationCase(t, body)

			require.Nil(t, result.err)
			require.NotNil(t, result.usage)

			got := recorder.Body.String()
			assert.Contains(t, got, tc.wantEvent)
			assert.NotContains(t, got, "event: response.failed")
			if tc.wantEvent == "event: response.completed" {
				assert.NotContains(t, got, "event: response.incomplete")
			} else {
				assert.NotContains(t, got, "event: response.completed")
			}
			if tc.wantReason != "" {
				assert.Contains(t, got, tc.wantReason)
			}

			// The lane declares no protocol terminal, so a healthy stream must
			// not be reported as one that never ended: that report is the ERR
			// line, and this lane cannot satisfy it during the scan.
			assert.False(t, info.StreamStatus.OutcomeSnapshot().TerminalRequired)
			assert.False(t, info.StreamStatus.MissingTerminal())
			assert.Contains(t, infoLog.String(), "stream ended:",
				"a healthy bridged stream is logged at INFO")
			assert.NotContains(t, errorLog.String(), "stream ended:",
				"the scanner's end line must agree with the three readers")
			assert.NotContains(t, errorLog.String(), chatToResponsesTruncatedStreamLog,
				"a healthy stream is never reported as truncated")

			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, tc.wantComplete, info.StreamStatus.Complete())
			assert.Equal(t, tc.wantComplete, !info.StreamStatus.IncompleteEnd(),
				"neither case is an unexplained cut")
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
		})
	}
}

// TestChatToResponsesDepartedClientIsStillCharged pins the one shape the
// truncation is not closed for. A client that leaves mid-answer reads no more
// frames, and the billing rule charges the request rather than refunding it:
// the lane returns the usage it observed with no error, which is exactly the
// shape RefundFailedRequestBilling reads as "nothing to refund".
func TestChatToResponsesDepartedClientIsStillCharged(t *testing.T) {
	gin.SetMode(gin.TestMode)
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reader, writer := io.Pipe()
	defer writer.Close()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)
	signal := &firstWriteWriter{ResponseWriter: c.Writer, wrote: make(chan struct{})}
	c.Writer = signal

	info := &relaycommon.RelayInfo{
		RelayFormat:        types.RelayFormatOpenAIResponses,
		IsStream:           true,
		DisablePing:        true,
		ShouldIncludeUsage: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	info.SetEstimatePromptTokens(10)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       reader,
	}

	go func() {
		_, _ = io.WriteString(writer, chatChunk(`"choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]`))
	}()

	// Leave once the first frame reached the client, so the departure happens
	// mid-answer with no finish_reason.
	go func() {
		select {
		case <-signal.wrote:
			cancel()
		case <-time.After(5 * time.Second):
			cancel()
		}
	}()

	usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp)

	require.Nil(t, apiErr, "a client that left is charged, not refunded")
	require.NotNil(t, usage)
	assert.Equal(t, 10, usage.PromptTokens)

	got := recorder.Body.String()
	assert.NotContains(t, got, "event: response.failed",
		"no frame is written into a connection the client abandoned")
	assert.NotContains(t, got, "event: response.completed",
		"and the lane does not claim the answer finished")

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonClientGone, info.StreamStatus.EndReason())
	assert.False(t, info.StreamStatus.Complete())
	assert.Equal(t, perfmetrics.OutcomeIgnored, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil),
		"a client departure is not a health sample of the channel")
}

// firstWriteWriter reports the first write of the response, which is the moment
// a frame reached the client.
type firstWriteWriter struct {
	gin.ResponseWriter
	once  sync.Once
	wrote chan struct{}
}

func (w *firstWriteWriter) Write(b []byte) (int, error) {
	n, err := w.ResponseWriter.Write(b)
	w.once.Do(func() { close(w.wrote) })
	return n, err
}

// TestChatToResponsesTruncationPredicateExcludesADepartedClient pins the
// predicate half of the shape above without the timing a live departure needs.
func TestChatToResponsesTruncationPredicateExcludesADepartedClient(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(ctx)

	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonClientGone, context.Canceled)

	assert.False(t, chatStreamTruncated(c, status, false))
}

// TestChatToResponsesTruncationPredicateExcludesRecordedWriteFailures pins that
// a stream whose writes already failed closes no further frame: the frame would
// fail the same way and cannot reach the client.
func TestChatToResponsesTruncationPredicateExcludesRecordedWriteFailures(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	writeFailed := relaycommon.NewStreamStatus()
	writeFailed.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
	writeFailed.SetCancelSource(relaycommon.StreamCancelSourceWriteError)

	assert.False(t, chatStreamTruncated(c, writeFailed, false))

	intact := relaycommon.NewStreamStatus()
	intact.SetEndReason(relaycommon.StreamEndReasonEOF, nil)

	assert.True(t, chatStreamTruncated(c, intact, false))
}

// TestChatToResponsesTruncationPredicateAcceptsEitherEndingFact pins the two
// facts the predicate reads. A chat upstream names its ending on a chunk's
// finish_reason or with the [DONE] marker; the marker never reaches the scan
// callback, so a predicate that read only the callback's flag would call every
// marker-only stream truncated, and one that read only the end reason would call
// a stream that named its ending and then closed truncated.
func TestChatToResponsesTruncationPredicateAcceptsEitherEndingFact(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	closedAfterFinishReason := relaycommon.NewStreamStatus()
	closedAfterFinishReason.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	assert.False(t, chatStreamTruncated(c, closedAfterFinishReason, true),
		"finish_reason named the ending even though the upstream then closed")

	endedOnTheMarker := relaycommon.NewStreamStatus()
	endedOnTheMarker.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	assert.False(t, chatStreamTruncated(c, endedOnTheMarker, false),
		"the [DONE] marker named the ending on its own")

	closedMidAnswer := relaycommon.NewStreamStatus()
	closedMidAnswer.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	assert.True(t, chatStreamTruncated(c, closedMidAnswer, false),
		"neither fact was recorded, so the answer was cut short")
}
