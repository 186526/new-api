package openai

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/require"
)

func TestStreamDeliveryLogDisabled(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previous := settings.StreamRepeatDetection
	settings.StreamRepeatDetection = false
	t.Cleanup(func() { settings.StreamRepeatDetection = previous })
	chunk := &dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{}},
	}
	chunk.Choices[0].Delta.SetContentString("ignored")
	require.Nil(t, newStreamDeliveryLog())
	require.Zero(t, testing.AllocsPerRun(100, func() {
		log := newStreamDeliveryLog()
		log.writeChunk(chunk)
		log.answers()
	}))
}

func TestStreamDeliveryLogChoiceTails(t *testing.T) {
	settings := operation_setting.GetGeneralSetting()
	previous := settings.StreamRepeatDetection
	settings.StreamRepeatDetection = true
	t.Cleanup(func() { settings.StreamRepeatDetection = previous })
	log := newStreamDeliveryLog()
	require.NotNil(t, log)
	chunk := &dto.ChatCompletionsStreamResponse{
		Choices: []dto.ChatCompletionsStreamResponseChoice{{Index: 4}, {Index: 7}},
	}
	chunk.Choices[1].Delta.SetContentString("unrelated")
	var answer string
	for _, delta := range []string{
		"short", strings.Repeat("测", 5460), "试", strings.Repeat("ab", 8191),
		"wrapped", strings.Repeat("超长", streamRepeatWindow), "tail",
	} {
		answer += delta
		chunk.Choices[0].Delta.SetContentString(delta)
		log.writeChunk(chunk)
		chunk.Choices[1].Delta.Content = nil
		tail := answer[max(0, len(answer)-streamRepeatWindow):]
		require.ElementsMatch(t, []string{tail, "unrelated"}, log.answers())
		require.LessOrEqual(t, cap(log.choices[4].buffer), streamRepeatWindow)
	}
}

func TestChatStreamFrameReadsErrorAndUsageDespiteMalformedDelta(t *testing.T) {
	frame := decodeChatStreamFrame(`{"choices":[{"delta":{"content":[1]}}],"error":{"message":"provider failed"},"usage":{"prompt_tokens":5,"completion_tokens":3}}`)
	require.Error(t, frame.err)
	require.NotNil(t, frame.refusal())
	require.Equal(t, 5, frame.usage().PromptTokens)
	require.Equal(t, 3, frame.usage().CompletionTokens)
}

func TestChatStreamFrameIdentifiesBothImageErrorShapes(t *testing.T) {
	calls := 0
	previous := SetImageCeilingRefusal(func(event string) *types.NewAPIError {
		calls++
		return nil
	})
	t.Cleanup(func() { SetImageCeilingRefusal(previous) })
	decodeChatStreamFrame(`{"choices":[{"delta":{"content":"ok"}}]}`).refusal()
	decodeChatStreamFrame(`{"choices":[],"error":null}`).refusal()
	require.Zero(t, calls)
	decodeChatStreamFrame(`{"error":{"message":"refused"}}`).refusal()
	decodeChatStreamFrame(`{"object":"error","message":"refused"}`).refusal()
	require.Equal(t, 2, calls)
}

func TestChatStreamFrameTracksEveryChoiceAndRewrittenBytes(t *testing.T) {
	frame := decodeChatStreamFrame(`{"choices":[{"index":0,"delta":{}},{"index":1,"delta":{},"finish_reason":"stop"}]}`)
	require.NoError(t, frame.err)
	require.True(t, frame.concludes(types.RelayFormatOpenAI, frame.raw))
	require.False(t, frame.concludes(types.RelayFormatOpenAI, `{"choices":[{"delta":{"content":"instead"}}]}`))
}
