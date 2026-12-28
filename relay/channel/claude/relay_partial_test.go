package claude

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/186526/new-api/constant"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestFailedClaudeStreamWithToolCharge(t *testing.T) {
	writer := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(writer)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	info := &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatClaude, IsStream: true,
		ChannelMeta:        &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"},
		StreamStatus:       relaycommon.NewStreamStatus(),
		ResponsesUsageInfo: &relaycommon.ResponsesUsageInfo{BuiltInTools: map[string]*relaycommon.BuildInToolInfo{"web_search": {CallCount: 1}}},
	}
	info.ChannelSetting.NoChargeEmptyFailure = true
	info.StreamStatus.MarkProtocolFailure("overloaded_error", "api_error", 502)
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonHandlerStop, nil)
	event := types.WithClaudeError(types.ClaudeError{Type: "overloaded_error", Message: "busy"}, 502)
	response := &ClaudeResponseInfo{Usage: &dto.Usage{PromptTokens: 12}}
	usage, failure := FinishFailedStream(ctx, info, response, event)
	require.Nil(t, failure)
	require.NotNil(t, usage)
	require.Equal(t, 12, usage.PromptTokens)
	require.True(t, info.StreamStatus.EmptyFailure())
	require.Equal(t, 1, strings.Count(writer.Body.String(), "event: error"))
}

func TestClaudeReadErrorAfterDelivery(t *testing.T) {
	previous := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previous })
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	reader := io.MultiReader(strings.NewReader(claudeTextChunk("partial content")), iotest.ErrReader(io.ErrUnexpectedEOF))
	resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(reader)}
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude-test"}, IsStream: true, DisablePing: true, RelayFormat: types.RelayFormatClaude}
	usage, apiErr := ClaudeStreamHandler(ctx, resp, info)
	require.Nil(t, apiErr)
	require.Positive(t, usage.CompletionTokens)
	require.Contains(t, recorder.Body.String(), "partial content")
	require.Equal(t, 1, strings.Count(recorder.Body.String(), "event: error"))
}

func TestClaudeStreamPartialDelivery(t *testing.T) {
	start := claudeEvent("message_start", `{"type":"message_start","message":{"id":"msg_partial","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":19,"output_tokens":0}}}`)
	failure := claudeErrorEvent("overloaded_error", "busy upstream")
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses} {
		t.Run(string(format), func(t *testing.T) {
			recorder, info, usage, apiErr := runClaudeStrictStreamWithUsage(t, format, start+claudeTextChunk("meaningful output")+failure+failure)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			require.Equal(t, 19, usage.PromptTokens)
			require.Positive(t, usage.CompletionTokens)
			require.True(t, info.StreamStatus.IncompleteEnd())
			require.Contains(t, recorder.Body.String(), "meaningful output")
			require.Equal(t, 1, strings.Count(recorder.Body.String(), "busy upstream"), recorder.Body.String())
			require.NotContains(t, recorder.Body.String(), "message_stop")
		})
	}
	t.Run("only metadata", func(t *testing.T) {
		recorder, _, usage, apiErr := runClaudeStrictStreamWithUsage(t, types.RelayFormatClaude, start+failure)
		require.NotNil(t, apiErr)
		require.True(t, types.IsSkipRetryError(apiErr))
		require.Nil(t, usage)
		require.NotContains(t, recorder.Body.String(), "busy upstream")
	})
}
