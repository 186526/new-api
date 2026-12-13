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
// share. The stream is marked as one because the fold reads an upstream event
// stream, which is what makes the consume log publish stream_status at all.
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

// TestBufferedResponsesStreamRecordsItsEndReason pins the four shapes the fold
// can end in, and the agreement between the two readers of the same status:
// the channel's health sample and the consume log. Before the fold recorded an
// end reason the log wrote status=error beside a completed answer while the
// metrics called the same request a success.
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
			assert.Equal(t, tc.wantLogStatus == "ok", outcome == perfmetrics.OutcomeSuccess,
				"the consume log and the health sample must agree on one request")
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
func TestBufferedResponsesFoldReturnsWhileTheBodyStaysOpen(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	deltaFrame := `data: {"type":"response.output_text.delta","delta":"buffered text"}` + "\n\n"
	answerFrame := `data: {"type":"response.completed","response":{"model":"gpt-test","status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}` + "\n\n"

	// releaseBody is closed by the handler only after the fold has returned, so
	// the server goroutine can exit and the test cannot leak it.
	releaseBody := make(chan struct{})
	frameWritten := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, deltaFrame+answerFrame)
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
		require.Nil(t, got.apiErr)
		assert.Contains(t, recorder.Body.String(), "buffered text",
			"the folded answer must reach the client while the body is still open")
		require.Less(t, got.took, 2*time.Second, "the fold must not wait on a body that never closes")
		assert.Equal(t, relaycommon.StreamEndReasonEOF, info.StreamStatus.EndReason(),
			"a terminal frame without a buffered [DONE] ends on eof")
	case <-time.After(3 * time.Second):
		close(releaseBody)
		t.Fatal("the fold blocked after the terminal frame while the body stayed open")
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
