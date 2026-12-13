package openai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// bufferedFailingReader serves its bytes and then fails the read, the way a
// connection that breaks after a whole frame looks to the scanner.
type bufferedFailingReader struct {
	data []byte
	err  error
}

func (r *bufferedFailingReader) Close() error { return nil }

func (r *bufferedFailingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

// newBufferedResponsesTestContext builds the request state both folded lanes
// share. Both production callers reach the fold with IsStream false — codex
// takes this branch in the else of its IsStream check, and the chat lane
// clears it before calling — so setting it true here is incidental request
// state, not a claim about the caller. The consume-log field comes from the
// status the fold records, not from this flag.
func newBufferedResponsesTestContext(t *testing.T, body io.ReadCloser) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "buffered-end-test")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       body,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
	}
	info := &relaycommon.RelayInfo{
		OriginModelName:    "gpt-test",
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
		IsStream:           true,
		RelayFormat:        types.RelayFormatOpenAIResponses,
		ShouldIncludeUsage: true,
		DisablePing:        true,
		StartTime:          time.Now(),
	}
	info.SetEstimatePromptTokens(3)
	return c, recorder, resp, info
}

// TestBufferedResponsesStreamRecordsItsEndReason pins every shape the fold
// classifies, and the agreement between the two readers of the same status:
// the channel's health sample and the consume log. Before the fold recorded an
// end reason the log wrote status=error beside a completed answer while the
// metrics called the same request a success.
//
// Agreement means the log calls the request an error exactly when the health
// sample calls it a failure. A sample the classifier ignores is not a failure,
// so the log's "ok" and the sample's "ignored" agree; a log "ok" beside a
// sample failure is the disagreement this table exists to catch.
func TestBufferedResponsesStreamRecordsItsEndReason(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	const (
		deltaFrame  = `data: {"type":"response.output_text.delta","delta":"buffered text"}` + "\n\n"
		answerFrame = `data: {"type":"response.completed","response":{"model":"gpt-test","status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}` + "\n\n"
		doneFrame   = "data: [DONE]\n\n"
	)

	for _, tc := range []struct {
		name          string
		body          io.ReadCloser
		wantEnd       relaycommon.StreamEndReason
		wantErr       bool
		wantLogStatus string
		wantClassify  perfmetrics.Outcome
	}{
		{
			name:          "terminal then DONE",
			body:          io.NopCloser(strings.NewReader(deltaFrame + answerFrame + doneFrame)),
			wantEnd:       relaycommon.StreamEndReasonDone,
			wantLogStatus: "ok",
			wantClassify:  perfmetrics.OutcomeSuccess,
		},
		{
			name:          "terminal then bare EOF",
			body:          io.NopCloser(strings.NewReader(deltaFrame + answerFrame)),
			wantEnd:       relaycommon.StreamEndReasonEOF,
			wantLogStatus: "ok",
			wantClassify:  perfmetrics.OutcomeSuccess,
		},
		{
			name:          "read failure before the terminal",
			body:          &bufferedFailingReader{data: []byte(deltaFrame), err: errors.New("read failed")},
			wantEnd:       relaycommon.StreamEndReasonScannerErr,
			wantErr:       true,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeFailure,
		},
		{
			name:          "no terminal at all",
			body:          io.NopCloser(strings.NewReader(deltaFrame)),
			wantEnd:       relaycommon.StreamEndReasonHandlerStop,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeFailure,
		},
		{
			// The upstream's own failure terminal. It is not in the normal end
			// reasons, so the stream stays incomplete even though the frame
			// recorded a protocol outcome.
			name: "failure frame",
			body: io.NopCloser(strings.NewReader(deltaFrame +
				`data: {"type":"response.failed","response":{"model":"gpt-test","status":"failed","error":{"code":"server_error","type":"server_error","message":"upstream exploded"}}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonResponseFailed,
			wantErr:       true,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeFailure,
		},
		{
			// The upstream abandoned the answer. It is a typed terminal in
			// relay/common, so the fold must stop there instead of parking on a
			// body the upstream may hold open, and the reason names the
			// cancellation rather than the reader giving up. The folded body is
			// the upstream's own cancelled response, so the request still ends
			// as a cancellation rather than as a channel failure.
			name:          "cancelled frame",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"response.cancelled","response":{"model":"gpt-test","status":"cancelled"}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonResponseCancelled,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeIgnored,
		},
		{
			name:          "canceled spelling",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"response.canceled","response":{"model":"gpt-test","status":"cancelled"}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonResponseCancelled,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeIgnored,
		},
		{
			// A bare error event is a protocol failure frame in this tree:
			// ObserveResponsesOutcome marks it failed through MarkFailed, which
			// documents itself as the upstream saying the stream is over.
			name:          "bare error event",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"error","code":"server_error","message":"upstream exploded"}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonResponseFailed,
			wantErr:       true,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeFailure,
		},
		{
			// A truncation the protocol announced with its own terminal frame.
			// The log says ok and the sample is a success.
			name:          "incomplete at the output limit",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"response.incomplete","response":{"model":"gpt-test","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"}}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonEOF,
			wantLogStatus: "ok",
			wantClassify:  perfmetrics.OutcomeSuccess,
		},
		{
			// A content filter is neither a success nor a failure sample; the
			// log's "ok" says only that the stream did not end short.
			name:          "incomplete on a content filter",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"response.incomplete","response":{"model":"gpt-test","status":"incomplete","incomplete_details":{"reason":"content_filter"}}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonEOF,
			wantLogStatus: "ok",
			wantClassify:  perfmetrics.OutcomeIgnored,
		},
		{
			// An incomplete the upstream never explained: the sample counts it
			// a failure, so the log must not call the request ok.
			name:          "incomplete with no reason",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"response.incomplete","response":{"model":"gpt-test","status":"incomplete"}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonEOF,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeFailure,
		},
		{
			// The upstream did name a reason, and it is one this tree does not
			// accept as an explanation, so the two readers must still agree:
			// the sample calls it a failure and the log must say error.
			name:          "incomplete on an unlisted reason",
			body:          io.NopCloser(strings.NewReader(deltaFrame + `data: {"type":"response.incomplete","response":{"model":"gpt-test","status":"incomplete","incomplete_details":{"reason":"server_error"}}}` + "\n\n")),
			wantEnd:       relaycommon.StreamEndReasonEOF,
			wantLogStatus: "error",
			wantClassify:  perfmetrics.OutcomeFailure,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, _, resp, info := newBufferedResponsesTestContext(t, tc.body)
			_, apiErr := OaiResponsesBufferedStreamHandler(c, info, resp)

			if tc.wantErr {
				require.NotNil(t, apiErr)
			} else {
				require.Nil(t, apiErr)
			}
			require.NotNil(t, info.StreamStatus)
			assert.Equal(t, tc.wantEnd, info.StreamStatus.EndReason(),
				"the fold is the only reader of this stream, so it must say how the stream ended")

			log := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"].(map[string]any)
			assert.Equal(t, tc.wantLogStatus, log["status"])
			assert.Equal(t, string(tc.wantEnd), log["end_reason"],
				"the log names the same reason the status recorded")

			outcome := perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, apiErr)
			assert.Equal(t, tc.wantClassify, outcome)
			// A request the health sample counts as a failure must never reach
			// the consume log as ok; that is the disagreement this table exists
			// to catch. The other direction is legitimate: a cancellation is a
			// failure for the log's readers and not a health sample.
			if outcome == perfmetrics.OutcomeFailure {
				assert.Equal(t, "error", tc.wantLogStatus,
					"the consume log may not call ok a request the health sample calls a failure")
			}
		})
	}
}

// TestBufferedResponsesChatStreamRecordsAHealthyEnd covers the other folded
// lane: the Chat-to-Responses upgrade reads the same fold through its own
// handler, so a healthy answer must reach both readers as a success there too.
func TestBufferedResponsesChatStreamRecordsAHealthyEnd(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"buffered text"}`,
		`data: {"type":"response.completed","response":{"model":"gpt-test","status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newBufferedResponsesTestContext(t, io.NopCloser(strings.NewReader(body)))
	info.RelayFormat = types.RelayFormatOpenAI
	usage, apiErr := OaiResponsesToChatBufferedStreamHandler(c, info, resp)

	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	assert.Contains(t, recorder.Body.String(), `"content":"buffered text"`)

	require.NotNil(t, info.StreamStatus)
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason())

	log := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"].(map[string]any)
	assert.Equal(t, "ok", log["status"], "a folded answer must not be logged as an error")
	assert.Equal(t, perfmetrics.OutcomeSuccess, perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil))
}

// TestBufferedResponsesFoldReturnsWhileTheBodyStaysOpen is the liveness
// regression. An upstream is allowed to hold the connection open after its
// terminal frame, and RELAY_TIMEOUT defaults to 0, so a fold that reads past
// the answer would park the request, the consume log and the client on a body
// that may never close. The answer and its usage are already folded at that
// point, so the fold must return without another read.
//
// A cancelled terminal and a bare error event are the same hazard: both are
// frames after which the upstream may hold the body open, and both already say
// what the stream's result is. Reading past either one is the parking this
// probe exists to prevent.
func TestBufferedResponsesFoldReturnsWhileTheBodyStaysOpen(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	deltaFrame := `data: {"type":"response.output_text.delta","delta":"buffered text"}` + "\n\n"

	for _, tc := range []struct {
		name          string
		terminalFrame string
		wantEnd       relaycommon.StreamEndReason
		wantErr       bool
	}{
		{
			name:          "completed terminal",
			terminalFrame: `data: {"type":"response.completed","response":{"model":"gpt-test","status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}` + "\n\n",
			wantEnd:       relaycommon.StreamEndReasonEOF,
		},
		{
			name:          "cancelled terminal",
			terminalFrame: `data: {"type":"response.cancelled","response":{"model":"gpt-test","status":"cancelled"}}` + "\n\n",
			wantEnd:       relaycommon.StreamEndReasonResponseCancelled,
		},
		{
			name:          "bare error event",
			terminalFrame: `data: {"type":"error","code":"server_error","message":"upstream exploded"}` + "\n\n",
			wantEnd:       relaycommon.StreamEndReasonResponseFailed,
			wantErr:       true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// releaseBody is closed by the handler only after the fold has
			// returned, so the server goroutine can exit and the test cannot
			// leak it.
			releaseBody := make(chan struct{})
			frameWritten := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, deltaFrame+tc.terminalFrame)
				w.(http.Flusher).Flush()
				close(frameWritten)
				// Hold the body open exactly as a stalled upstream would.
				select {
				case <-releaseBody:
				case <-r.Context().Done():
				}
			}))
			t.Cleanup(server.Close)

			upstream, err := http.Get(server.URL)
			require.NoError(t, err)
			t.Cleanup(func() { _ = upstream.Body.Close() })

			c, recorder, _, info := newBufferedResponsesTestContext(t, upstream.Body)
			type result struct {
				apiErr *types.NewAPIError
				took   time.Duration
			}
			done := make(chan result, 1)
			go func() {
				started := time.Now()
				_, apiErr := OaiResponsesBufferedStreamHandler(c, info, upstream)
				done <- result{apiErr: apiErr, took: time.Since(started)}
			}()

			<-frameWritten
			select {
			case got := <-done:
				close(releaseBody)
				if tc.wantErr {
					require.NotNil(t, got.apiErr)
				} else {
					require.Nil(t, got.apiErr)
					assert.Contains(t, recorder.Body.String(), "buffered text",
						"the folded answer must reach the client while the body is still open")
				}
				require.Less(t, got.took, 2*time.Second, "the fold must not wait on a body that never closes")
				assert.Equal(t, tc.wantEnd, info.StreamStatus.EndReason())
				t.Logf("fold returned %s after the terminal frame with the body still open", got.took)
			case <-time.After(3 * time.Second):
				close(releaseBody)
				t.Fatal("the fold blocked after the terminal frame while the body stayed open")
			}
		})
	}
}

// TestBufferedResponsesFoldReadsTheDoneMarkerInTheSameRead pins the other half
// of the split: a marker the upstream already returned before the fold stopped
// is still recorded as done, so a normal upstream is not downgraded to eof.
func TestBufferedResponsesFoldReadsTheDoneMarkerInTheSameRead(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"buffered text"}`,
		`data: {"type":"response.completed","response":{"model":"gpt-test","status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, _, resp, info := newBufferedResponsesTestContext(t, io.NopCloser(strings.NewReader(body)))
	_, apiErr := OaiResponsesBufferedStreamHandler(c, info, resp)
	require.Nil(t, apiErr)
	assert.Equal(t, relaycommon.StreamEndReasonDone, info.StreamStatus.EndReason(),
		"a marker written after the terminal frame in the same read is still done")
}

// TestBufferedResponsesIncompletePredicateAgreesWithTheHealthSample covers the
// shapes the fold returns as a completed terminal without a frame to read an
// end reason from. The consume log reads IncompleteEnd and the health sample
// reads ClassifyRelayOutcome, so the two must not disagree about the same
// status; before this the log called a reasonless incomplete ok while the
// sample called it a failure.
func TestBufferedResponsesIncompletePredicateAgreesWithTheHealthSample(t *testing.T) {
	for _, tc := range []struct {
		name         string
		reason       string
		wantLogError bool
		wantOutcome  perfmetrics.Outcome
	}{
		{name: "at the output limit", reason: "max_output_tokens", wantLogError: false, wantOutcome: perfmetrics.OutcomeSuccess},
		{name: "on a content filter", reason: "content_filter", wantLogError: false, wantOutcome: perfmetrics.OutcomeIgnored},
		{name: "with no reason", reason: "", wantLogError: true, wantOutcome: perfmetrics.OutcomeFailure},
		{name: "on an unlisted reason", reason: "server_error", wantLogError: true, wantOutcome: perfmetrics.OutcomeFailure},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := relaycommon.NewStreamStatus()
			status.RequireProtocolTerminal()
			status.MarkIncomplete(tc.reason)
			status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)

			info := &relaycommon.RelayInfo{StreamStatus: status}
			outcome := perfmetrics.ClassifyRelayOutcome(context.Background(), info, nil)
			assert.Equal(t, tc.wantOutcome, outcome)
			assert.Equal(t, tc.wantLogError, status.IncompleteEnd(),
				"the log may only call this request an error when the sample calls it a failure")
		})
	}
}

// TestBufferedResponsesFoldRecordsAFailedFrameAsAFailure pins the reason a
// response.failed frame records. The verdict was already right while the end
// reason said eof, which made the consume log describe a completed transport
// for a response the upstream reported as failed.
func TestBufferedResponsesFoldRecordsAFailedFrameAsAFailure(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := strings.Join([]string{
		`data: {"type":"response.output_text.delta","delta":"partial"}`,
		`data: {"type":"response.failed","response":{"model":"gpt-test","status":"failed","error":{"code":"server_error","type":"server_error","message":"upstream exploded"}}}`,
		``,
	}, "\n")

	c, _, resp, info := newBufferedResponsesTestContext(t, io.NopCloser(strings.NewReader(body)))
	_, apiErr := OaiResponsesBufferedStreamHandler(c, info, resp)

	require.NotNil(t, apiErr)
	assert.Equal(t, relaycommon.StreamEndReasonResponseFailed, info.StreamStatus.EndReason(),
		"a failure frame names the answer that failed, not a way the bytes stopped")
	assert.True(t, info.StreamStatus.ResponseFailed())

	log := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"].(map[string]any)
	assert.Equal(t, "error", log["status"])
	assert.Equal(t, string(relaycommon.StreamEndReasonResponseFailed), log["end_reason"])
	assert.Equal(t, perfmetrics.OutcomeFailure, perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, apiErr))
}
