package helper

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusesOnPayload cancels the request context and refuses only the frame whose
// bytes contain payload, the way a client that hangs up on that one frame looks
// to the helper: the context was live when the frame was classified and is done
// by the time its write fails.
type refusesOnPayload struct {
	gin.ResponseWriter
	cancel  func()
	payload string
}

func (w *refusesOnPayload) Write(p []byte) (int, error) { return w.write(p) }

func (w *refusesOnPayload) WriteString(s string) (int, error) { return w.write([]byte(s)) }

func (w *refusesOnPayload) write(p []byte) (int, error) {
	if w.payload != "" && strings.Contains(string(p), w.payload) {
		w.cancel()
		return 0, errClientGone
	}
	return w.ResponseWriter.Write(p)
}

var errClientGone = errors.New("client connection is gone")

// loggedStreamStatus is the status the consume log publishes for this request:
// the verdict the consume log and the request policy read.
func loggedStreamStatus(c *gin.Context, status *relaycommon.StreamStatus) string {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{}, StreamStatus: status}
	entry := service.GenerateTextOtherInfo(c, info, 1, 1, 1, 0, 1, 0, 1).Snapshot()["stream_status"]
	if entry == nil {
		return "<none>"
	}
	return entry.(map[string]any)["status"].(string)
}

// newClaudeFrameCase publishes a stream status and a writer that fails the frame
// carrying payload.
func newClaudeFrameCase(t *testing.T, payload string) (*gin.Context, *relaycommon.StreamStatus) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	requestCtx, cancel := contextWithCancel(t)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(requestCtx)
	c.Writer = &refusesOnPayload{ResponseWriter: c.Writer, cancel: cancel, payload: payload}
	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	commonSetStatus(c, status)
	return c, status
}

// TestClaudeMessageDeltaWriteFailureSettlesAsAClosingFrame pins the frame that
// carries the answer's conclusion without being a typed terminal. A client that
// hangs up on the message_delta read every content frame before it, and the
// frame only states the stop_reason and the usage, so the refusal is the
// client's departure and not this relay's failure.
func TestClaudeMessageDeltaWriteFailureSettlesAsAClosingFrame(t *testing.T) {
	stopReason := "end_turn"
	for _, tc := range []struct {
		name  string
		write func(c *gin.Context) error
	}{
		{
			name: "ClaudeChunkData",
			write: func(c *gin.Context) error {
				return ClaudeChunkData(c, dto.ClaudeResponse{Type: "message_delta",
					Delta: &dto.ClaudeMediaMessage{StopReason: &stopReason},
				}, `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":3}}`)
			},
		},
		{
			name: "ClaudeData",
			write: func(c *gin.Context) error {
				return ClaudeData(c, dto.ClaudeResponse{Type: "message_delta",
					Delta: &dto.ClaudeMediaMessage{StopReason: &stopReason}})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, status := newClaudeFrameCase(t, "message_delta")

			err := tc.write(c)

			require.Error(t, err, "the refused write must still reach the caller")
			assert.False(t, status.HandlingFailed(),
				"the frame only ended an answer the client already read")
			assert.False(t, status.IncompleteEnd(), "the answer was flushed before the frame")
			assert.False(t, status.Observation().DownstreamTerminalFlushed,
				"a frame that never reached the client is not a delivered terminal")
			assert.Equal(t, "ok", loggedStreamStatus(c, status),
				"the consume log reads the departure the way the bank does")
		})
	}
}

// TestClaudeMessageStopWriteFailureSettlesAsBefore is the control case: the
// typed terminal keeps the behaviour it had, settling a client that left.
func TestClaudeMessageStopWriteFailureSettlesAsBefore(t *testing.T) {
	c, status := newClaudeFrameCase(t, "message_stop")

	require.Error(t, ClaudeChunkData(c, dto.ClaudeResponse{Type: "message_stop"}, `{"type":"message_stop"}`))

	assert.False(t, status.HandlingFailed())
	assert.False(t, status.IncompleteEnd())
	assert.Equal(t, "ok", loggedStreamStatus(c, status))
}

// TestClaudeContentFrameWriteFailureStillRefunds is the guard against reading
// every Claude frame as a closing one: a content_block_delta carries answer text
// the client never read, so its refusal stays the handling failure it was.
func TestClaudeContentFrameWriteFailureStillRefunds(t *testing.T) {
	c, status := newClaudeFrameCase(t, "content_block_delta")

	require.Error(t, ClaudeChunkData(c,
		dto.ClaudeResponse{Type: "content_block_delta"},
		`{"type":"content_block_delta","delta":{"type":"text_delta","text":"the last words"}}`))

	assert.True(t, status.HandlingFailed(), "the refused frame carried text the client never read")
	assert.True(t, status.IncompleteEnd())
	assert.Equal(t, "error", loggedStreamStatus(c, status),
		"a lost content frame is refunded, and the log says so")
}

// TestResponsesContentFrameWriteFailureStillRefunds keeps the same guard for
// the Responses lane: passing the payload through never turns a content frame
// into a closing one.
func TestResponsesContentFrameWriteFailureStillRefunds(t *testing.T) {
	c, status := newClaudeFrameCase(t, "response.output_text.delta")

	require.Error(t, ResponseChunkData(c,
		dto.ResponsesStreamResponse{Type: "response.output_text.delta"},
		`{"type":"response.output_text.delta","delta":"the last words"}`))

	assert.True(t, status.HandlingFailed())
	assert.True(t, status.IncompleteEnd())
	assert.Equal(t, "error", loggedStreamStatus(c, status))
}
