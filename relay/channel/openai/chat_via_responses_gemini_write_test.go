package openai

import (
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// foldedGeminiRefusingWriter fails every write, the way a connection the client
// already closed looks to the handler.
type foldedGeminiRefusingWriter struct {
	gin.ResponseWriter
}

func (w *foldedGeminiRefusingWriter) Write([]byte) (int, error)       { return 0, io.ErrClosedPipe }
func (w *foldedGeminiRefusingWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }
func (w *foldedGeminiRefusingWriter) Flush()                          {}

// TestFoldedResponsesGeminiWriteFailureIsNotDelivered pins the folded lane's
// Gemini copy of the discarded write error. A Responses channel folded into a
// Gemini answer writes each frame through helper.StringData, which reports a
// failed render and flush; before that change the frame went through
// c.Render plus a discarded FlushWriter, so the fold carried on after the
// client was gone and the request settled as delivered.
func TestFoldedResponsesGeminiWriteFailureIsNotDelivered(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-test","created_at":1710000000}}`,
		`data: {"type":"response.output_text.delta","delta":"hello"}`,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
	info.RelayFormat = types.RelayFormatGemini
	c.Writer = &foldedGeminiRefusingWriter{ResponseWriter: c.Writer}

	_, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)

	require.NotNil(t, apiErr, "a Gemini frame the writer refused is not a delivered answer")
	assert.Zero(t, recorder.Body.Len(), "nothing reached the client")

	require.NotNil(t, info.StreamStatus)
	assert.False(t, info.StreamStatus.DeliveredTerminal(),
		"the frame the client never received must not be counted as delivered")
	assert.True(t, info.StreamStatus.HandlingFailed(), "the refused write is a handling failure")
	assert.Equal(t, relaycommon.StreamCancelSourceWriteError, info.StreamStatus.Observation().CancelSource)
}

// TestFoldedResponsesGeminiFrameStillReachesAClientThatReads is the control:
// the same fold with a writer that accepts the bytes must deliver the Gemini
// frame and report no error, so the assertion above fails for the right reason.
func TestFoldedResponsesGeminiFrameStillReachesAClientThatReads(t *testing.T) {
	oldMode := gin.Mode()
	gin.SetMode(gin.TestMode)
	t.Cleanup(func() { gin.SetMode(oldMode) })

	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	body := strings.Join([]string{
		`data: {"type":"response.created","response":{"id":"resp_1","model":"gpt-test","created_at":1710000000}}`,
		`data: {"type":"response.output_text.delta","delta":"hello"}`,
		`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":2,"output_tokens":3,"total_tokens":5}}}`,
		`data: [DONE]`,
		``,
	}, "\n")

	c, recorder, resp, info := newResponsesChatTestContext(t, body, true)
	info.RelayFormat = types.RelayFormatGemini

	_, apiErr := OaiResponsesToChatStreamHandler(c, info, resp)
	require.Nil(t, apiErr)

	got := recorder.Body.String()
	require.NotEmpty(t, got)
	assert.Contains(t, got, `"text":"hello"`)
	assert.False(t, info.StreamStatus.HandlingFailed())
}
