package openai

import (
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/tokenkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesReasoningOnlyPreservesEstimatedUsage(t *testing.T) {
	const response = `{"model":"gpt-test","status":"incomplete","output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"plan only"}]}]}`
	const summary = `{"model":"gpt-test","status":"incomplete","output":[{"type":"reasoning","summary":[{"type":"summary_text","text":"plan only"}]}]}`
	const delta = "data: " + `{"type":"response.reasoning_text.delta","item_id":"rs","output_index":0,"delta":"plan only"}` + "\n\n"
	const empty = "data: " + `{"type":"response.incomplete","response":{"output":[]}}` + "\n\n"
	for _, tc := range []struct {
		name, body string
		wantOutput int
	}{
		{"json", response, 2},
		{"json summary", summary, 2},
		{"buffered summary", "data: " + `{"type":"response.incomplete","response":` + summary + "}\n\n", 2},
		{"recovered delta", delta + empty, 2},
		{"upstream usage", delta + strings.Replace(empty, `"output":[]`, `"output":[],"usage":{"input_tokens":7,"output_tokens":12,"total_tokens":19}`, 1), 12},
		{"buffered", "data: " + `{"type":"response.incomplete","response":` + response + "}\n\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := newResponsesChatTestContext(t, tc.body, false)
			info.SetEstimatePromptTokens(7)
			handle := OaiResponsesToChatBufferedStreamHandler
			if strings.HasPrefix(tc.name, "json") {
				resp.Header.Set("Content-Type", "application/json")
				handle = OaiResponsesToChatHandler
			}
			usage, err := handle(c, info, resp)
			require.Nil(t, err)
			require.NotNil(t, usage)
			var chat dto.OpenAITextResponse
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &chat))
			require.Len(t, chat.Choices, 1)
			choice := chat.Choices[0]
			assert.Empty(t, choice.Message.StringContent())
			assert.Equal(t, "plan only", choice.Message.GetReasoningContent())
			assert.Equal(t, "length", choice.FinishReason)
			assert.Equal(t, 7, usage.PromptTokens)
			assert.Equal(t, tc.wantOutput, usage.CompletionTokens)
			assert.Equal(t, tc.wantOutput, chat.Usage.CompletionTokens)
			assert.Equal(t, 7+tc.wantOutput, usage.TotalTokens)
			assert.Equal(t, usage.TotalTokens, chat.Usage.TotalTokens)
		})
	}
}

func TestBufferedResponsesEstimateIncludesRecoveredMessage(t *testing.T) {
	const body = `data: {"type":"response.output_text.delta","output_index":0,"item_id":"m1","delta":"Hello"}
data: {"type":"response.output_item.done","output_index":0,"item":{"type":"message","id":"m1","role":"assistant","content":[{"type":"output_text","text":"Hello"}]}}
data: {"type":"response.output_item.done","output_index":1,"item":{"type":"message","id":"m2","role":"assistant","content":[{"type":"output_text","text":"Here is the rest of the answer."}]}}
data: {"type":"response.completed","response":{"status":"completed","output":[]}}
`
	c, w, resp, info := newResponsesChatTestContext(t, body, false)
	usage, err := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
	require.Nil(t, err)
	var result dto.OpenAITextResponse
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
	require.Len(t, result.Choices, 1)
	answer := result.Choices[0].Message.StringContent()
	assert.Equal(t, "Hello\n\nHere is the rest of the answer.", answer)
	want := tokenkit.Count(info.UpstreamModelName, answer)
	require.NotNil(t, usage)
	assert.Equal(t, want, usage.CompletionTokens)
	assert.Equal(t, want, result.Usage.CompletionTokens)
	assert.True(t, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
}

func TestResponsesBufferedToolRecoveryByFormat(t *testing.T) {
	const text = `{"type":"message","id":"m","role":"assistant","content":[{"type":"output_text","text":"answer"}]}`
	const pre = "data: " + `{"type":"response.output_item.done","output_index":0,"item":` + text + "}\n\n" +
		"data: " + `{"type":"response.output_item.done","output_index":1,"item":{"type":"custom_tool_call","id":"fc","call_id":"call","name":"read","input":"raw input"}}` + "\n\n"
	for _, tc := range []struct {
		name                  string
		format                types.RelayFormat
		event, status, finish string
	}{
		{"Chat preserves custom input", types.RelayFormatOpenAI, "response.completed", `"completed"`, `"finish_reason":"tool_calls"`},
		{"Claude cannot return custom results", types.RelayFormatClaude, "response.completed", `"completed"`, `"stop_reason":"end_turn"`},
		{"incomplete with null status", types.RelayFormatOpenAI, "response.incomplete", "null", `"finish_reason":"length"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := pre + "data: " + `{"type":"` + tc.event + `","response":{"status":` + tc.status + `,"output":[` + text + "]}}\n\n"
			c, w, resp, info := newResponsesChatTestContext(t, body, false)
			info.RelayFormat = tc.format
			_, apiErr := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
			require.Nil(t, apiErr)
			got := w.Body.String()
			assert.Contains(t, got, tc.finish)
			assert.Contains(t, got, "answer")
			if tc.event == "response.completed" && tc.format == types.RelayFormatOpenAI {
				assert.Contains(t, got, "raw input")
			} else {
				assert.NotContains(t, got, `"name":"read"`)
			}
		})
	}
}

func TestResponsesFailureBeforeGeminiOutput(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const (
		created = `data: {"type":"response.created","response":{"id":"r","model":"gpt-test"}}` + "\n\n"
		call    = `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc","call_id":"call","name":"read"}}` + "\n\n"
		args    = `data: {"type":"response.function_call_arguments.delta","output_index":0,"delta":"{}"}` + "\n\n"
		think   = `data: {"type":"response.reasoning_summary_text.delta","output_index":0,"delta":"plan"}` + "\n\n"
	)
	for _, tc := range []struct{ name, pending, failure string }{
		{"pending tool", call + args, `{"type":"response.failed","response":{"status":"failed","usage":{"input_tokens":8,"output_tokens":3,"total_tokens":11}}}`},
		{"hidden reasoning", think, `{"type":"error","code":"server_error","message":"unavailable"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := newResponsesChatTestContext(t, created+tc.pending+"data: "+tc.failure+"\n\n", true)
			info.RelayFormat = types.RelayFormatGemini
			usage, err := OaiResponsesToChatStreamHandler(c, info, resp)
			require.NotNil(t, err)
			assert.False(t, types.IsSkipRetryError(err))
			assert.Nil(t, usage)
			assert.False(t, c.Writer.Written())
			assert.Empty(t, w.Body.String())

			assert.True(t, info.StreamStatus.ResponseFailed())
		})
	}
}

func TestResponsesCancellationNeverReplaysTools(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })

	const item = `{"type":"function_call","status":"completed","id":"fc","call_id":"c","name":"read","arguments":"{}"}`
	const call = `data: {"type":"response.output_item.done","output_index":0,"item":` + item + "}\n\n"
	for _, tc := range []struct {
		name, body string
		cancelled  bool
	}{
		{"JSON", `{"status":"cancelled","output":[` + item + `]}`, true},
		{"typed error", `{"status":"canceled","error":{"type":"server_error","message":"cancelled"}}`, true},
		{"invalid payload", `{"status":"cancelled","output":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := newResponsesChatTestContext(t, tc.body, false)
			resp.Header.Set("Content-Type", "application/json")
			usage, err := OaiResponsesToChatHandler(c, info, resp)
			if tc.name == "JSON" {
				require.Nil(t, err)
				require.NotNil(t, usage)
				assert.NotContains(t, w.Body.String(), "read")
				return
			}
			require.NotNil(t, err)
			assert.Equal(t, tc.cancelled, types.IsSkipRetryError(err))
			assert.Nil(t, usage)
			assert.Empty(t, w.Body.String())
		})
	}
	for _, tc := range []struct{ name, terminal string }{
		{"cancelled", `{"type":"response.cancelled","response":{"status":"cancelled","output":[]}}`},
		{"canceled", `{"type":"response.canceled"}`},
		{"nested", `{"type":"response.done","response":{"status":"canceled","output":[]}}`},
	} {
		for _, stream := range []bool{false, true} {
			name := "buffered"
			handle := OaiResponsesToChatBufferedStreamHandler
			if stream {
				name = "gemini"
				handle = OaiResponsesToChatStreamHandler
			}
			t.Run(tc.name+"/"+name, func(t *testing.T) {
				c, w, resp, info := newResponsesChatTestContext(t, call+"data: "+tc.terminal+"\n\n", stream)
				if stream {
					info.RelayFormat = types.RelayFormatGemini
				}
				usage, err := handle(c, info, resp)
				require.Nil(t, err)
				require.NotNil(t, usage)
				assert.NotContains(t, w.Body.String(), "read")
				assert.NotContains(t, w.Body.String(), "functionCall")
				assert.Equal(t, "cancelled", info.StreamStatus.ResponseOutcome())
			})
		}
	}
}

func TestBufferedResponsesReuseStreamUsage(t *testing.T) {
	const (
		reason  = `{"type":"reasoning","id":"rs","content":[{"type":"reasoning_text","text":"plan only"}],"summary":[{"type":"summary_text","text":"same thought"}]}`
		message = `{"type":"message","id":"m","role":"assistant","content":[{"type":"output_text","text":"ANSWER"}]}`
		body    = "data: " + `{"type":"response.output_item.done","output_index":0,"item":` + reason + "}\n\n" +
			"data: " + `{"type":"response.output_item.done","output_index":1,"item":` + message + "}\n\n" +
			"data: " + `{"type":"response.completed","response":{"status":"completed","output":[` + reason + "]}}\n\n"
	)
	for _, tc := range []struct {
		name, prefix string
		want         int
		estimated    bool
	}{
		{"recovered answer takes priority over reasoning", "", tokenkit.Count("gpt-test", "ANSWER"), true},
		{"earlier usage", "data: " + `{"type":"response.in_progress","response":{"usage":{"input_tokens":7,"output_tokens":12,"total_tokens":19}}}` + "\n\n", 12, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := newResponsesChatTestContext(t, tc.prefix+body, false)
			info.SetEstimatePromptTokens(7)
			usage, err := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
			require.Nil(t, err)
			var result dto.OpenAITextResponse
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
			require.Len(t, result.Choices, 1)
			assert.Equal(t, "ANSWER", result.Choices[0].Message.StringContent())
			assert.Equal(t, "plan only", result.Choices[0].Message.GetReasoningContent())
			require.NotNil(t, usage)
			assert.Equal(t, tc.want, usage.CompletionTokens)
			assert.Equal(t, tc.want, result.Usage.CompletionTokens)
			assert.Equal(t, tc.estimated, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
		})
	}
}

func TestBufferedResponsesMergePromptOnlyTerminal(t *testing.T) {
	const (
		early  = `data: {"type":"response.in_progress","response":{"usage":{"input_tokens":7,"input_tokens_details":{"cached_tokens":4},"output_tokens":12,"total_tokens":19}}}` + "\n"
		prefix = `data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":9,"total_tokens":9`
		end    = `},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"OK"}]}]}}` + "\n"
	)
	for _, tc := range []struct {
		name, previous, details string
		cached, output          int
		estimated               bool
	}{
		{"terminal updates cache", early, `,"input_tokens_details":{"cached_tokens":3}`, 3, 12, false},
		{"omitted cache preserves snapshot", early, "", 4, 12, false},
		{"explicit zero clears cache", early, `,"input_tokens_details":{"cached_tokens":0}`, 0, 12, false},
		{"estimated output", "", "", 0, tokenkit.Count("gpt-test", "OK"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, resp, info := newResponsesChatTestContext(t, tc.previous+prefix+tc.details+end, false)
			usage, err := OaiResponsesToChatBufferedStreamHandler(c, info, resp)
			require.Nil(t, err)
			var result dto.OpenAITextResponse
			require.NoError(t, common.Unmarshal(w.Body.Bytes(), &result))
			for _, u := range []*dto.Usage{usage, &result.Usage} {
				require.NotNil(t, u)
				assert.Equal(t, 9, u.PromptTokens)
				assert.Equal(t, tc.cached, u.PromptTokensDetails.CachedTokens)
				assert.Equal(t, tc.output, u.CompletionTokens)
				assert.Equal(t, 9+tc.output, u.TotalTokens)
			}
			assert.Equal(t, tc.estimated, common.GetContextKeyBool(c, constant.ContextKeyLocalCountTokens))
		})
	}
}

func TestFirstTerminalKeepsCancelledUsage(t *testing.T) {
	oldTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = oldTimeout })
	const body = "data: " + `{"type":"response.in_progress","response":{"usage":{"input_tokens":7,"output_tokens":3,"total_tokens":10}}}` + "\n\n" +
		"data: " + `{"type":"response.done","response":{"status":"canceled","usage":{"output_tokens":5}}}` + "\n\n" +
		"data: " + `{"type":"response.completed","response":{"status":"completed","usage":{"output_tokens":99}}}` + "\n\n"
	for _, stream := range []bool{true, false} {
		c, w, resp, info := newResponsesChatTestContext(t, body, stream)
		handle := OaiResponsesToChatBufferedStreamHandler
		if stream {
			handle = OaiResponsesToChatStreamHandler
		}
		usage, err := handle(c, info, resp)
		require.Nil(t, err)
		require.NotNil(t, usage)
		assert.Equal(t, 7, usage.PromptTokens)
		assert.Equal(t, 5, usage.CompletionTokens)
		assert.Equal(t, 12, usage.TotalTokens)
		assert.Equal(t, "cancelled", info.StreamStatus.ResponseOutcome())
		assert.NotContains(t, w.Body.String(), "99")
	}
}
