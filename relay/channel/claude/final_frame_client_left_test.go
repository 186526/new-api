package claude

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// newClaudeFinalFrameCase builds the context and info HandleStreamFinalResponse
// writes its closing frame to: an OpenAI-format answer with usage, whose client
// is either gone or still there.
func newClaudeFinalFrameCase(t *testing.T, clientLeft bool) (*gin.Context, *relaycommon.RelayInfo, *ClaudeResponseInfo) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	ctx := context.Background()
	if clientLeft {
		canceled, cancel := context.WithCancel(ctx)
		cancel()
		ctx = canceled
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)
	c.Writer = &refusingFinalFrameWriter{ResponseWriter: c.Writer}

	info := &relaycommon.RelayInfo{
		RelayFormat:  types.RelayFormatOpenAI,
		IsStream:     true,
		StreamStatus: relaycommon.NewStreamStatus(),
		ChannelMeta:  &relaycommon.ChannelMeta{UpstreamModelName: "claude-opus-4-8"},
	}
	info.SetEstimatePromptTokens(10)
	claudeInfo := &ClaudeResponseInfo{
		ResponseId: "msg-1",
		Created:    1,
		Model:      "claude-opus-4-8",
		Usage:      &dto.Usage{PromptTokens: 9, CompletionTokens: 4, TotalTokens: 13},
		Done:       true,
	}
	claudeInfo.ResponseText.WriteString("the whole answer")
	return c, info, claudeInfo
}

// TestClaudeStreamFinalFrameSettlesForAClientThatLeft pins the one exception to
// a failed closing-frame write in this lane: the client is gone, so nothing the
// write carried could reach it and the request settles at the usage the
// upstream produced.
func TestClaudeStreamFinalFrameSettlesForAClientThatLeft(t *testing.T) {
	c, info, claudeInfo := newClaudeFinalFrameCase(t, true)

	apiErr := HandleStreamFinalResponse(c, info, claudeInfo)

	require.Nil(t, apiErr, "a client that left cannot lose a frame, so the request settles")
}

// TestClaudeStreamFinalFrameFailsForAClientThatStayed is the counter-case: the
// client is still connected, so the closing frame it never received is the
// write failure it always was and the controller refunds the request.
func TestClaudeStreamFinalFrameFailsForAClientThatStayed(t *testing.T) {
	c, info, claudeInfo := newClaudeFinalFrameCase(t, false)

	apiErr := HandleStreamFinalResponse(c, info, claudeInfo)

	require.NotNil(t, apiErr, "a refused closing frame for a live client is still a failure")
	assert.ErrorIs(t, apiErr, io.ErrClosedPipe)
	assert.True(t, types.IsSkipRetryError(apiErr))
	assert.True(t, strings.Contains(apiErr.Error(), "closed pipe"))
}
