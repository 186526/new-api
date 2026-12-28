package service

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestReasoningRoundTripScopedToUserAndChannel(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{
		UserId: 9, RelayFormat: types.RelayFormatOpenAI,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 8, UpstreamModelName: "claude-test"},
	}
	answer := "answer"
	native := &dto.ClaudeResponse{Type: "message", Role: "assistant", Content: []dto.ClaudeMediaMessage{
		{Type: "redacted_thinking", Data: "opaque"},
		{Type: "text", Text: &answer},
	}}
	response, err := ConvertResponse(ctx, info, types.RelayFormatOpenAI, native)
	require.NoError(t, err)
	require.False(t, info.HasConversionError())
	chat := response.Value.(*dto.OpenAITextResponse)
	require.Len(t, chat.Choices, 1)
	history := &dto.GeneralOpenAIRequest{Model: "claude-test", Messages: []dto.Message{
		{Role: "user", Content: "start"},
		chat.Choices[0].Message,
		{Role: "user", Content: "continue"},
	}}
	info.Request = history
	token, ok := relayconvert.ChatCarrier(history.Messages[1].ReasoningDetails)
	require.True(t, ok)
	for _, test := range []struct {
		name              string
		user, channel     int
		restored, refused bool
	}{
		{"different user", 10, 8, false, false},
		{"different channel", 9, 7, false, false},
		{"same user and channel", 9, 8, true, false},
		{"after upstream refusal", 9, 8, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx.Set("gateway_carrier_stripped", test.refused)
			info.UserId, info.ChannelId = test.user, test.channel
			attempt := *history
			attempt.Messages = append([]dto.Message{}, history.Messages...)
			relayconvert.StripNativeReasoningCarriers(&attempt)
			request, err := ConvertRequest(ctx, info, types.RelayFormatClaude, &attempt)
			require.NoError(t, err)
			converted := request.Value.(*dto.ClaudeRequest)
			payload, err := json.Marshal(converted.Messages)
			require.NoError(t, err)
			require.NotContains(t, string(payload), token)
			require.Contains(t, string(payload), answer)
			if test.restored {
				require.Contains(t, string(payload), "opaque")
			} else {
				require.NotContains(t, string(payload), "opaque")
			}
			require.Contains(t, string(history.Messages[1].ReasoningDetails), token)
		})
	}
}

func TestReasoningResponsesStreamToChat(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{UserId: 9, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 8}}
	state, err := relayconvert.NewResponseStreamState(types.RelayFormatOpenAIResponses, types.RelayFormatOpenAI, relayconvert.ResponseStreamOptions{IncludeUsage: true})
	require.NoError(t, err)
	opaque := "opaque"
	event := &dto.ResponsesStreamResponse{Type: "response.completed", Response: &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{{Type: "reasoning", EncryptedContent: &opaque}}}}
	results, err := ConvertStreamResponseChunk(ctx, info, state, event)
	require.NoError(t, err)
	found := false
	for _, result := range results {
		raw, err := json.Marshal(result.Value)
		require.NoError(t, err)
		var chunk dto.ChatCompletionsStreamResponse
		require.NoError(t, json.Unmarshal(raw, &chunk))
		if !chunk.IsFinished() {
			require.NotContains(t, string(raw), dto.GatewayEnvelopePrefix)
			continue
		}
		_, found = relayconvert.ChatCarrier(chunk.Choices[0].Delta.ReasoningDetails)
	}
	require.True(t, found)
}

func TestReasoningDoesNotMaskContinuationLoss(t *testing.T) {
	for _, test := range []struct {
		name string
		user int
		stop string
	}{
		{"unbound user", 0, "end_turn"}, {"nonportable stop", 9, "pause_turn"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{UserId: test.user, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 8}}
			native := &dto.ClaudeResponse{Type: "message", Role: "assistant", StopReason: test.stop, Content: []dto.ClaudeMediaMessage{{Type: "redacted_thinking", Data: "opaque"}}}
			_, err := ConvertResponse(ctx, info, types.RelayFormatOpenAI, native)
			require.NoError(t, err)
			require.True(t, info.HasConversionError())
		})
	}
}
