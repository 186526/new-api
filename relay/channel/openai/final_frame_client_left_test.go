package openai

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// refusingFinalFrameWriter refuses every write the way a connection that is
// already closed does.
type refusingFinalFrameWriter struct {
	gin.ResponseWriter
}

func (w *refusingFinalFrameWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func (w *refusingFinalFrameWriter) WriteString(string) (int, error) { return 0, io.ErrClosedPipe }

// newClientLeftFinalResponseContext builds the context HandleFinalResponse
// writes to with a request whose client already left.
func newClientLeftFinalResponseContext(t *testing.T) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil).WithContext(ctx)
	c.Writer = &refusingFinalFrameWriter{ResponseWriter: c.Writer}

	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	info := &relaycommon.RelayInfo{
		RelayFormat:  types.RelayFormatOpenAI,
		StreamStatus: status,
		ChannelMeta:  &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	return c, info
}

// TestHandleFinalResponseSettlesForAClientThatLeft pins the one exception to a
// failed closing-frame write: the client is gone, so nothing the write carried
// could reach it and the request settles at the usage the upstream produced.
func TestHandleFinalResponseSettlesForAClientThatLeft(t *testing.T) {
	c, info := newClientLeftFinalResponseContext(t)
	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}

	err := HandleFinalResponse(c, info, "", "chatcmpl-test", 7, "gpt-test", "", usage, false)

	require.NoError(t, err, "a client that left cannot lose a frame, so the request settles")
}

// TestHandleFinalResponseFailsForAClientThatStayed is the counter-case: the
// client is still connected, so a closing frame it never received is the write
// failure it always was and the controller refunds the request.
func TestHandleFinalResponseFailsForAClientThatStayed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Writer = &refusingFinalFrameWriter{ResponseWriter: c.Writer}

	status := relaycommon.NewStreamStatus()
	status.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	info := &relaycommon.RelayInfo{
		RelayFormat:  types.RelayFormatOpenAI,
		StreamStatus: status,
		ChannelMeta:  &relaycommon.ChannelMeta{UpstreamModelName: "gpt-test"},
	}
	usage := &dto.Usage{PromptTokens: 1, CompletionTokens: 1, TotalTokens: 2}

	err := HandleFinalResponse(c, info, "", "chatcmpl-test", 7, "gpt-test", "", usage, false)

	require.Error(t, err, "a refused closing frame for a live client is still a failure")
	assert.ErrorIs(t, err, io.ErrClosedPipe)
}
