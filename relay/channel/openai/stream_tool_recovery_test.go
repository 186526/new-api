package openai

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// chunkFrame builds the Chat chunk an upstream sends for one content delta, so
// a check never hand-writes the escaping of its JSON.
func chunkFrame(t *testing.T, content string) string {
	t.Helper()
	var frame streamFramePatcher
	frame.Choices = []streamFrameChoice{{
		Index: 0,
		Delta: streamFrameDelta{Content: &content},
	}}
	encoded, err := common.Marshal(frame)
	require.NoError(t, err)
	return string(encoded)
}

const newline = "\n"

// enableTextToolRecovery switches the recovery on for the answer and restores
// the previous setting when the test ends.
func enableTextToolRecovery(t *testing.T, info *relaycommon.RelayInfo) {
	t.Helper()
	settings := model_setting.GetGlobalSettings()
	previous := settings.TextToolCallRecovery
	settings.TextToolCallRecovery = model_setting.ChatCompletionsToResponsesPolicy{Enabled: true, AllChannels: true}
	t.Cleanup(func() { settings.TextToolCallRecovery = previous })
}

func recoveryInfo() *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		RelayFormat: types.RelayFormatOpenAI,
		RelayMode:   relayconstant.RelayModeChatCompletions,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, ChannelType: 1},
	}
}

func mustRecover(t *testing.T, recovery *streamToolRecovery, data string) string {
	t.Helper()
	forwarded, err := recovery.recoverStreamToolDelta(data)
	require.NoError(t, err)
	return forwarded
}

// forwardedContent answers the content of the first choice, the text the
// client reads for that answer.
func forwardedContent(t *testing.T, frame string) string {
	t.Helper()
	var forwarded streamFramePatcher
	require.NoError(t, common.UnmarshalJsonStr(frame, &forwarded))
	require.NotEmpty(t, forwarded.Choices)
	require.NotNil(t, forwarded.Choices[0].Delta.Content)
	return *forwarded.Choices[0].Delta.Content
}

func TestStreamToolRecoveryHoldsATagSplitAcrossDeltas(t *testing.T) {
	recovery := &streamToolRecovery{}
	first := mustRecover(t, recovery, chunkFrame(t, "before "+newline+"<tool_call>"))
	assert.Equal(t, "before "+newline, forwardedContent(t, first), "the opening tag is held, never sent as prose")

	second := mustRecover(t, recovery, chunkFrame(t, `{"name":"Read","arguments":{"path":"a"}}</tool_call>`))
	calls := forwardedCalls(t, second)
	require.Len(t, calls, 1)
	assert.Equal(t, "Read", calls[0].Function.Name)
	assert.Equal(t, `{"path":"a"}`, calls[0].Function.Arguments)
	assert.NotContains(t, second, "tool_call>")
}

func forwardedCalls(t *testing.T, frame string) []dto.ToolCallResponse {
	t.Helper()
	var forwarded streamFramePatcher
	require.NoError(t, common.UnmarshalJsonStr(frame, &forwarded))
	require.NotEmpty(t, forwarded.Choices)
	return forwarded.Choices[0].Delta.ToolCalls
}

func TestStreamToolRecoveryLeavesFencedExamplesAlone(t *testing.T) {
	recovery := &streamToolRecovery{}
	content := "```" + newline + "<tool_call>" + `{"name":"Read","arguments":{}}` + "</tool_call>" + newline + "```"
	forwarded := mustRecover(t, recovery, chunkFrame(t, content))
	merged := forwardedContent(t, forwarded) + recovery.takeFlush()[0]
	assert.Equal(t, content, merged)
}

func TestStreamToolRecoveryStopsAtANativeCall(t *testing.T) {
	recovery := &streamToolRecovery{}
	native := `{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Read","arguments":"{}"}}]}}]}`
	forwarded, err := recovery.recoverStreamToolDelta(native)
	require.NoError(t, err)
	assert.JSONEq(t, native, forwarded)
	after := chunkFrame(t, "<tool_call>"+`{"name":"Read","arguments":{}}`+"</tool_call>")
	assert.Equal(t, after, mustRecover(t, recovery, after))
}

func TestStreamToolRecoveryFlushesHeldText(t *testing.T) {
	recovery := &streamToolRecovery{}
	mustRecover(t, recovery, chunkFrame(t, "partial "+newline+"<tool_call>"+`{"name":`))
	assert.Equal(t, map[int]string{0: "<tool_call>" + `{"name":`}, recovery.takeFlush())
	assert.Empty(t, recovery.takeFlush())
}

func TestStreamTextToolRecoveryFollowsTheChannelSwitch(t *testing.T) {
	info := recoveryInfo()
	var frame strings.Builder
	frame.WriteString(`{"id":"chunk-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"look `)
	frame.WriteString(`<tool_call>` + `{"name":"Read","arguments":{}}` + `</tool_call>`)
	frame.WriteString(`"}}]}`)
	chunk := frame.String()

	off := &streamToolRecovery{}
	assert.Equal(t, chunk, mustRecover(t, off, chunk), "a channel without the switch reads no call out of the text")

	enableTextToolRecovery(t, info)
	assert.True(t, enabled(info))
	assert.Equal(t, chunk, mustRecover(t, &streamToolRecovery{}, chunk), "a tag inside a sentence stays prose")
}

func TestRepeatedCycleNamesAStuckAnswer(t *testing.T) {
	delivered := strings.Repeat(`"message":"hello world",`, 6)
	assert.NotEmpty(t, repeatedCycle(delivered))
	assert.Empty(t, repeatedCycle("a short answer that does not repeat"))
	assert.Empty(t, repeatedCycle(strings.Repeat("ab", 5)))
}
