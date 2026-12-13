package codex

import (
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
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// codexFailingReader serves its bytes and then fails the read, the way a
// connection that breaks after a whole frame looks to the fold's line reader.
type codexFailingReader struct {
	data []byte
	err  error
}

func (r *codexFailingReader) Close() error { return nil }

func (r *codexFailingReader) Read(p []byte) (int, error) {
	if len(r.data) > 0 {
		n := copy(p, r.data)
		r.data = r.data[n:]
		return n, nil
	}
	return 0, r.err
}

// codexJSONClientRequest builds the state a JSON client of this channel runs
// with: RelayModeResponses and IsStream false, which is the branch of DoResponse
// that hands the answer to the fold. No StreamStatus is set, exactly as the
// relay builds it, so the test proves the fold itself is what publishes one.
func codexJSONClientRequest(t *testing.T, body io.ReadCloser, contentType string) (*gin.Context, *httptest.ResponseRecorder, *http.Response, *relaycommon.RelayInfo) {
	t.Helper()

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(common.RequestIdKey, "codex-fold-log-test")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       body,
		Header:     http.Header{"Content-Type": []string{contentType}},
	}
	info := &relaycommon.RelayInfo{
		OriginModelName:    "gpt-codex-test",
		ChannelMeta:        &relaycommon.ChannelMeta{ChannelType: 57, UpstreamModelName: "gpt-codex-test"},
		RelayFormat:        types.RelayFormatOpenAIResponses,
		RelayMode:          relayconstant.RelayModeResponses,
		IsStream:           false,
		ShouldIncludeUsage: true,
		DisablePing:        true,
		StartTime:          time.Now(),
	}
	info.SetEstimatePromptTokens(3)
	return c, recorder, resp, info
}

// loggedStreamStatus returns the stream_status member of the consume-log payload
// this request would record, or nil when the payload carries none.
func loggedStreamStatus(t *testing.T, c *gin.Context, info *relaycommon.RelayInfo) map[string]any {
	t.Helper()
	snapshot := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()
	value, ok := snapshot["stream_status"]
	if !ok {
		return nil
	}
	logged, ok := value.(map[string]any)
	require.True(t, ok, "stream_status is not a map")
	return logged
}

// TestCodexJSONClientRecordsTheUpstreamStreamEnd is the production-facing test
// for the gate in appendStreamStatus. A JSON client of the Codex channel reads
// OaiResponsesBufferedStreamHandler, the fold, which records the upstream's own
// end on a StreamStatus even though this lane sets IsStream false. Before the
// gate moved to the status, none of these four shapes reached the consume log,
// so a healthy answer and a cut stream were indistinguishable in production.
func TestCodexJSONClientRecordsTheUpstreamStreamEnd(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	const (
		deltaFrame  = `data: {"type":"response.output_text.delta","delta":"folded text"}` + "\n\n"
		answerFrame = `data: {"type":"response.completed","response":{"model":"gpt-codex-test","status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}` + "\n\n"
		doneFrame   = "data: [DONE]\n\n"
		failedFrame = `data: {"type":"response.failed","response":{"model":"gpt-codex-test","status":"failed","error":{"code":"server_error","type":"server_error","message":"upstream exploded"}}}` + "\n\n"
	)

	for _, tc := range []struct {
		name          string
		body          io.ReadCloser
		wantErr       bool
		wantStatus    string
		wantEndReason relaycommon.StreamEndReason
		wantOutcome   perfmetrics.Outcome
	}{
		{
			name:          "healthy fold ends on the buffered marker",
			body:          io.NopCloser(strings.NewReader(deltaFrame + answerFrame + doneFrame)),
			wantStatus:    "ok",
			wantEndReason: relaycommon.StreamEndReasonDone,
			wantOutcome:   perfmetrics.OutcomeSuccess,
		},
		{
			name:          "the upstream's own failure frame",
			body:          io.NopCloser(strings.NewReader(deltaFrame + failedFrame)),
			wantErr:       true,
			wantStatus:    "error",
			wantEndReason: relaycommon.StreamEndReasonResponseFailed,
			wantOutcome:   perfmetrics.OutcomeFailure,
		},
		{
			name:          "the body stops before any terminal frame",
			body:          io.NopCloser(strings.NewReader(deltaFrame)),
			wantStatus:    "error",
			wantEndReason: relaycommon.StreamEndReasonHandlerStop,
			wantOutcome:   perfmetrics.OutcomeFailure,
		},
		{
			name:          "the read fails before the terminal frame",
			body:          &codexFailingReader{data: []byte(deltaFrame), err: errors.New("read failed")},
			wantErr:       true,
			wantStatus:    "error",
			wantEndReason: relaycommon.StreamEndReasonScannerErr,
			wantOutcome:   perfmetrics.OutcomeFailure,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder, resp, info := codexJSONClientRequest(t, tc.body, "text/event-stream")
			adaptor := &Adaptor{}
			_, apiErr := adaptor.DoResponse(c, resp, info)

			if tc.wantErr {
				require.NotNil(t, apiErr)
			} else {
				require.Nil(t, apiErr)
				assert.Contains(t, recorder.Body.String(), "folded text",
					"the client still receives the folded answer")
			}
			assert.False(t, info.IsStream, "this lane never tells the client it is streaming")

			logged := loggedStreamStatus(t, c, info)
			require.NotNil(t, logged, "a lane that read an upstream stream must publish how it ended")
			assert.Equal(t, tc.wantStatus, logged["status"])
			assert.Equal(t, string(tc.wantEndReason), logged["end_reason"])
			assert.Equal(t, tc.wantOutcome, perfmetrics.ClassifyRelayOutcome(c.Request.Context(), info, apiErr),
				"the consume log and the health sample must agree about one request")
		})
	}
}

// TestCodexCompactionAnswerPublishesNoStreamStatus pins the shape the gate must
// not widen: a lane that reads one JSON answer and never builds a StreamStatus
// must publish nothing. Compaction is the Codex branch that answers straight
// from the body, so it is the concrete non-stream lane this change must leave
// byte-identical.
func TestCodexCompactionAnswerPublishesNoStreamStatus(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	body := `{"id":"cmp_1","object":"response.compaction","created_at":1,"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"compacted"}]}],"usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}`
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses/compact", nil)
	c.Set(common.RequestIdKey, "codex-compaction-log-test")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     http.Header{"Content-Type": []string{"application/json"}},
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "gpt-codex-test",
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelType: 57, UpstreamModelName: "gpt-codex-test"},
		RelayFormat:     types.RelayFormatOpenAIResponses,
		RelayMode:       relayconstant.RelayModeResponsesCompact,
		IsStream:        false,
		StartTime:       time.Now(),
	}

	adaptor := &Adaptor{}
	_, apiErr := adaptor.DoResponse(c, resp, info)

	require.Nil(t, apiErr)
	assert.Contains(t, recorder.Body.String(), "compacted")
	assert.Nil(t, info.StreamStatus, "a JSON answer is not a stream this relay consumed")
	assert.Nil(t, loggedStreamStatus(t, c, info),
		"a lane that never built a status must publish no stream_status")
}
