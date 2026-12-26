package claude

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestClaudeToChatThinkingBlocks(t *testing.T) {
	var in dto.ClaudeResponse
	require.NoError(t, common.UnmarshalJsonStr(`{"type":"message","id":"msg_1","stop_reason":"tool_use","content":[
		{"type":"thinking","thinking":"first "},{"type":"text","text":"answer"},
		{"type":"redacted_thinking","data":"hidden"},{"type":"thinking","thinking":"second"},
		{"type":"tool_use","id":"t","name":"read","input":{}}]}`, &in))
	out := ResponseClaude2OpenAI(&in)
	require.Len(t, out.Choices, 1)
	msg := out.Choices[0].Message
	assert.Equal(t, "first second", msg.GetReasoningContent())
	assert.Equal(t, "answer", msg.StringContent())
	assert.Len(t, msg.ParseToolCalls(), 1)
}

func TestClaudeToChatStreamFinishesOnlyOnConfirmedStop(t *testing.T) {
	const (
		start      = `{"type":"message_start","message":{"id":"msg_1","model":"claude","usage":{"input_tokens":11}}}`
		text       = `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"answer"}}`
		think      = `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"first "}}`
		delta      = `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"second"}}`
		sig        = `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig"}}`
		call       = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"read","input":{}}}`
		closeBlock = `{"type":"content_block_stop","index":0}`
		partial    = `{"type":"message_delta","delta":{},"usage":{"output_tokens":9}}`
		limit      = `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`
		stop       = `{"type":"message_stop"}`
	)
	for _, tc := range []struct {
		name              string
		events            []string
		finish, reasoning string
	}{
		{"text", []string{text, closeBlock, stop, stop}, "stop", ""},
		{"tool", []string{call, closeBlock, stop}, "tool_calls", ""},
		{"explicit stop wins", []string{call, closeBlock, limit, stop}, "length", ""},
		{"metadata only deltas", []string{think, delta, sig, closeBlock, partial, stop}, "stop", "first second"},
		{"bare EOF", []string{text, closeBlock}, "", ""},
		{"unclosed tool", []string{call, stop}, "", ""},
		{"empty", []string{stop}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude"}, StreamStatus: relaycommon.NewStreamStatus()}
			state := &ClaudeResponseInfo{Usage: &dto.Usage{}}
			require.Nil(t, HandleStreamResponseData(c, info, state, start, nil))
			for _, ev := range tc.events {
				require.Nil(t, HandleStreamResponseData(c, info, state, ev, nil))
			}
			apiErr := HandleStreamFinalResponse(c, info, state)
			usage := state.Usage
			require.Nil(t, apiErr)
			var finishes []string
			var reasoning strings.Builder
			for line := range strings.SplitSeq(w.Body.String(), "\n") {
				data, ok := strings.CutPrefix(line, "data: ")
				if !ok || data == "[DONE]" {
					continue
				}
				var chunk dto.ChatCompletionsStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(data, &chunk))
				assert.Equal(t, "msg_1", chunk.Id)
				for _, choice := range chunk.Choices {
					d := choice.Delta
					reasoning.WriteString(d.GetReasoningContent())
					if choice.FinishReason != nil {
						finishes = append(finishes, *choice.FinishReason)
					} else {
						assert.True(t, d.Role != "" || d.Content != nil || d.GetReasoningContent() != "" || len(d.ToolCalls) > 0, "empty delta: %s", data)
					}
				}
			}
			assert.Equal(t, tc.reasoning, reasoning.String())
			if tc.finish == "" {
				assert.Empty(t, finishes)
			} else {
				assert.Equal(t, []string{tc.finish}, finishes)
			}
			if tc.reasoning != "" {
				require.NotNil(t, usage)
				assert.Equal(t, 9, usage.CompletionTokens)
			}
		})
	}
}

func TestClaudeToolCompletionByFormat(t *testing.T) {
	const (
		start      = `{"type":"message_start","message":{"id":"msg","model":"claude"}}`
		call       = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"read","input":{}}}`
		part       = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"id\":"}}`
		rest       = `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"7}"}}`
		closeBlock = `{"type":"content_block_stop","index":0}`
		stop       = `{"type":"message_stop"}`
	)
	for _, tc := range []struct {
		name     string
		frames   []string
		complete bool
	}{
		{"complete", []string{call, part, rest, closeBlock, stop}, true},
		{"no parameters", []string{call, closeBlock, stop}, true},
		{"missing ID", []string{strings.Replace(call, `"id":"t",`, "", 1), closeBlock, stop}, false},
		{"missing name", []string{strings.Replace(call, `"name":"read",`, "", 1), closeBlock, stop}, false},
		{"truncated JSON", []string{call, part, closeBlock, stop}, false},
		{"explicit limit", []string{call, part, closeBlock, `{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}`, stop}, false},
		{"replayed start", []string{call, part, call, rest, closeBlock, stop}, true},
		{"conflicting start", []string{call, strings.Replace(call, `"id":"t"`, `"id":"other"`, 1), closeBlock, stop}, false},
		{"unclosed block", []string{call, part, rest, stop}, false},
		{"bare EOF", []string{call, part, rest, closeBlock}, false},
	} {
		for _, format := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatGemini} {
			t.Run(tc.name+"/"+string(format), func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest(http.MethodPost, "/", nil)
				info := &relaycommon.RelayInfo{RelayFormat: format, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude"}, StreamStatus: relaycommon.NewStreamStatus()}
				stream := &ClaudeResponseInfo{Usage: &dto.Usage{}}
				require.Nil(t, HandleStreamResponseData(c, info, stream, start, nil))
				for _, data := range tc.frames {
					require.Nil(t, HandleStreamResponseData(c, info, stream, data, nil))
				}
				err := HandleStreamFinalResponse(c, info, stream)
				require.Nil(t, err)
				body := w.Body.String()
				if format == types.RelayFormatGemini {
					// The fork delivers a valid, explicitly closed tool block at EOF.
					complete := tc.complete || tc.name == "bare EOF"
					assert.Equal(t, complete, strings.Contains(body, `"functionCall":`), body)
					assert.Equal(t, complete, strings.Contains(body, `"finishReason":"STOP"`), body)
					if tc.name == "complete" || tc.name == "replayed start" {
						assert.Contains(t, body, `"id":7`)
						assert.Equal(t, 1, strings.Count(body, `"functionCall":`))
					}
					if tc.name == "explicit limit" {
						assert.Contains(t, body, `"finishReason":"MAX_TOKENS"`)
					}
				} else {
					assert.Equal(t, tc.complete, strings.Contains(body, `"finish_reason":"tool_calls"`), body)
					assert.NotContains(t, body, `"finish_reason":"stop"`)
					if tc.name == "explicit limit" {
						assert.Contains(t, body, `"finish_reason":"length"`)
					}
				}
			})
		}
	}
}

func TestClaudeChatRejectsLateBlocksBeforeAccounting(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "claude"}, StreamStatus: relaycommon.NewStreamStatus()}
	state := &ClaudeResponseInfo{Usage: &dto.Usage{}}
	require.Nil(t, HandleStreamResponseData(c, info, state, `{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`, nil))
	err := HandleStreamResponseData(c, info, state, `{"type":"content_block_start","content_block":{"type":"tool_use","id":"late","name":"read","input":{}}}`, nil)
	require.NotNil(t, err)
	assert.Zero(t, state.ToolUseCount)
	assert.Empty(t, state.ResponseText.String())
}
