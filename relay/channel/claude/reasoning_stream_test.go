package claude

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestClaudeReasoningStreamToChat(t *testing.T) {
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{UserId: 9, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 8, UpstreamModelName: "claude-test"}, RelayFormat: types.RelayFormatOpenAI}
	meta := &ClaudeResponseInfo{}
	for _, event := range []string{
		`{"type":"message_start","message":{"id":"msg_1","model":"claude-test"}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"thought"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"original-signature"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"call_1","name":"read","input":{}}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"n\":1}"}}`,
		`{"type":"content_block_stop","index":1}`,
		`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}`,
	} {
		require.Nil(t, HandleStreamResponseData(ctx, info, meta, event, nil))
	}
	body := recorder.Body.String()
	require.NotContains(t, body, "original-signature")
	require.Equal(t, 1, strings.Count(body, dto.GatewayEnvelopePrefix))
	var terminal dto.ChatCompletionsStreamResponse
	require.NoError(t, json.Unmarshal([]byte(strings.TrimSpace(body[strings.LastIndex(body, "data: ")+6:])), &terminal))
	message := dto.Message{Role: "assistant", ReasoningDetails: terminal.Choices[0].Delta.ReasoningDetails}
	message.SetToolCalls([]dto.ToolCallRequest{{ID: "call_1", Type: "function", Function: dto.FunctionRequest{Name: "read", Arguments: `{"n":1}`}}})
	history := &dto.GeneralOpenAIRequest{Model: "claude-test", Messages: []dto.Message{{Role: "user", Content: "start"}, message, {Role: "tool", ToolCallId: "call_1", Content: "ok"}}}
	info.Request = history
	request, err := service.ConvertRequest(ctx, info, types.RelayFormatClaude, history)
	require.NoError(t, err)
	raw, err := json.Marshal(request.Value)
	require.NoError(t, err)
	require.Contains(t, string(raw), "original-signature")
	require.NotContains(t, string(raw), dto.GatewayEnvelopePrefix)
	_, ok := relayconvert.ChatCarrier(message.ReasoningDetails)
	require.True(t, ok)
}
