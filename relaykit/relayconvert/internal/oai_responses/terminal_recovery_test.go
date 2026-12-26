package oairesponses

import (
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResponsesReasoningIsNotChatContent(t *testing.T) {
	reasoning := dto.ResponsesOutput{
		Type:    responsesOutputTypeReasoning,
		Content: []dto.ResponsesOutputContent{{Type: "reasoning_text", Text: "reasoning marker"}},
	}
	for _, tc := range []struct {
		name, status, finish, wantText, wantEstimate string
		extra                                        []dto.ResponsesOutput
	}{
		{name: "incomplete", status: "incomplete", finish: "length", wantEstimate: "reasoning marker"},
		{
			name: "tool call", status: "completed", finish: "tool_calls", wantEstimate: "reasoning marker",
			extra: []dto.ResponsesOutput{
				{Type: responsesOutputTypeFunctionCall, CallId: "call_1", Name: "lookup", Arguments: []byte("{}")},
			},
		},
		{
			name: "answer and reasoning", status: "completed", finish: "stop",
			wantText: "answer", wantEstimate: "answer",
			extra: []dto.ResponsesOutput{{Type: responsesOutputTypeMessage, Role: "assistant", Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "answer"}}}},
		},
		{
			name: "fallback text", status: "completed", finish: "stop",
			wantText: "answer", wantEstimate: "reasoning marker\n\nplananswer",
			extra: []dto.ResponsesOutput{
				{Type: responsesOutputTypeMessage, Role: "assistant", Content: []dto.ResponsesOutputContent{
					{Type: "reasoning_text", Text: "plan"},
					{Type: "text", Text: "answer"},
				}},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &dto.OpenAIResponsesResponse{
				Model:  "deepseek-flash",
				Status: []byte(`"` + tc.status + `"`),
				Output: append([]dto.ResponsesOutput{reasoning}, tc.extra...),
			}
			chat, _, err := ResponsesResponseToChatCompletionsResponse(resp, "chatcmpl_1")
			require.NoError(t, err)
			require.Len(t, chat.Choices, 1)
			choice := chat.Choices[0]
			assert.Equal(t, tc.finish, choice.FinishReason)
			assert.Equal(t, tc.wantText, choice.Message.StringContent())
			assert.Equal(t, "reasoning marker", choice.Message.GetReasoningContent())
			assert.Equal(t, tc.wantEstimate, ExtractOutputTextFromResponses(resp))
		})
	}
}

func TestResponsesBufferedAccumulatorPartialTerminalOutput(t *testing.T) {
	msg := dto.ResponsesOutput{Type: "message", ID: "m", Role: "assistant", Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "answer"}}}
	tool := dto.ResponsesOutput{Type: "function_call", ID: "fc", CallId: "call", Name: "read", Arguments: []byte(`"{}"`)}
	final := msg
	final.Content = []dto.ResponsesOutputContent{{Type: "output_text", Text: "canonical"}}
	alias := tool
	alias.ID = "new-id"
	unknown := msg
	unknown.ID = ""
	overlap := tool
	overlap.CallId = msg.ID
	incomplete := tool
	incomplete.Status = "incomplete"
	broken := tool
	broken.Arguments = []byte(`"{"`)
	nonJSONSpace := tool
	nonJSONSpace.Arguments = []byte(`"\u00a0{}\u00a0"`)
	jsonSpace := tool
	jsonSpace.Arguments = []byte(`" \t{}\r\n"`)
	for _, tc := range []struct {
		name           string
		last           dto.ResponsesOutput
		terminal, want []dto.ResponsesOutput
	}{
		{"empty with reverse completion", tool, nil, []dto.ResponsesOutput{msg, tool}},
		{"separate ID namespaces", overlap, []dto.ResponsesOutput{msg}, []dto.ResponsesOutput{msg, overlap}},
		{"tool missing", tool, []dto.ResponsesOutput{final}, []dto.ResponsesOutput{final, tool}},
		{"message missing", tool, []dto.ResponsesOutput{tool}, []dto.ResponsesOutput{msg, tool}},
		{"call id matches", tool, []dto.ResponsesOutput{alias}, []dto.ResponsesOutput{msg, alias}},
		{"complete", tool, []dto.ResponsesOutput{final, tool}, []dto.ResponsesOutput{final, tool}},
		{"unidentified terminal", tool, []dto.ResponsesOutput{unknown}, []dto.ResponsesOutput{unknown}},
		{"unfinished tool without terminal items", incomplete, nil, []dto.ResponsesOutput{msg}},
		{"invalid arguments without terminal items", broken, nil, []dto.ResponsesOutput{msg}},
		{"non-JSON whitespace around arguments", nonJSONSpace, nil, []dto.ResponsesOutput{msg}},
		{"JSON whitespace around arguments", jsonSpace, nil, []dto.ResponsesOutput{msg, jsonSpace}},
		{"unfinished tool", incomplete, []dto.ResponsesOutput{final}, []dto.ResponsesOutput{final}},
		{"partial arguments", broken, []dto.ResponsesOutput{final}, []dto.ResponsesOutput{final}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			acc := NewResponsesBufferedAccumulator()
			// Finishing in reverse order must not change the output order.
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &tc.last})
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &msg})
			resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: tc.terminal}
			acc.SupplementResponseOutput(resp)
			acc.SupplementResponseOutput(resp)
			assert.Equal(t, tc.want, resp.Output)
		})
	}
	t.Run("incomplete terminal preserves readable output only", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		partial := msg
		partial.ID, partial.Status = "partial", "incomplete"
		tail := final
		tail.ID = "tail"
		for i, item := range []dto.ResponsesOutput{msg, tool, partial, tail} {
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(i), Item: &item})
		}
		resp := &dto.OpenAIResponsesResponse{Status: []byte(`"incomplete"`), Output: []dto.ResponsesOutput{tail}}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{msg, partial, tail}, resp.Output)
		chat, _, err := ResponsesResponseToChatCompletionsResponse(resp, "chat")
		require.NoError(t, err)
		require.Len(t, chat.Choices, 1)
		assert.Equal(t, "length", chat.Choices[0].FinishReason)
		assert.Empty(t, chat.Choices[0].Message.ParseToolCalls())
	})
	t.Run("hosted item requires an order anchor", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		search := dto.ResponsesOutput{Type: dto.BuildInCallWebSearchCall, ID: "ws"}
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &msg})
		resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: []dto.ResponsesOutput{search}}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{search}, resp.Output)
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &search})
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{search, msg}, resp.Output)
		resp.Output = []dto.ResponsesOutput{msg}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{msg}, resp.Output)
	})
	t.Run("done retains the announced call ID", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		done := tool
		done.CallId = ""
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &msg})
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, OutputIndex: intPointer(1), Item: &tool})
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &done})
		resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: []dto.ResponsesOutput{msg}}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{msg, tool}, resp.Output)
		assert.Empty(t, done.CallId)
	})
	t.Run("bad annotation cannot invalidate terminal output", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		bad := msg
		citation := map[string]any{"type": "url_citation", "url": "https://example.org"}
		bad.Content = []dto.ResponsesOutputContent{{Type: "output_text", Text: "extra", Annotations: []any{"bad", citation}}}
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &bad})
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &tool})
		for _, terminal := range [][]dto.ResponsesOutput{nil, {tool}} {
			resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: terminal}
			acc.SupplementResponseOutput(resp)
			chat, _, err := ResponsesResponseToChatCompletionsResponse(resp, "chat")
			require.NoError(t, err)
			require.Len(t, chat.Choices, 1)
			assert.Len(t, chat.Choices[0].Message.ParseToolCalls(), 1)
			assert.Equal(t, "extra", chat.Choices[0].Message.StringContent())
			assert.Equal(t, []any{citation}, resp.Output[0].Content[0].Annotations)
			assert.Equal(t, []any{"bad", citation}, bad.Content[0].Annotations)
		}
	})
	t.Run("unusable tool does not hide another call", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		unnamed := tool
		unnamed.ID, unnamed.CallId, unnamed.Name = tool.CallId, "", ""
		for i, item := range []dto.ResponsesOutput{unnamed, tool} {
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(i), Item: &item})
		}
		resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`)}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{tool}, resp.Output)
	})
	t.Run("terminal omits a known call id", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &msg})
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, OutputIndex: intPointer(1), Item: &tool})
		without := tool
		without.CallId = ""
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &without})
		for _, terminal := range [][]dto.ResponsesOutput{{without}, {msg, without}} {
			resp := &dto.OpenAIResponsesResponse{Output: terminal}
			acc.SupplementResponseOutput(resp)
			assert.Equal(t, []dto.ResponsesOutput{msg, tool}, resp.Output)
			assert.Empty(t, terminal[len(terminal)-1].CallId)
		}
		corrected := tool
		corrected.CallId = "corrected"
		resp := &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{corrected}}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{msg, corrected}, resp.Output)
		other := tool
		other.ID = "different"
		resp.Output = []dto.ResponsesOutput{without, other}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{without, other}, resp.Output, "restoration must not duplicate a call ID")
	})
	t.Run("effective call IDs collide", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		fallback := tool
		fallback.ID = tool.CallId
		fallback.CallId = ""
		for i, item := range []dto.ResponsesOutput{msg, fallback, tool} {
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(i), Item: &item})
		}
		for _, terminal := range [][]dto.ResponsesOutput{nil, {msg}} {
			resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: terminal}
			acc.SupplementResponseOutput(resp)
			assert.Equal(t, []dto.ResponsesOutput{msg}, resp.Output)
		}
	})
	t.Run("conflicting identity at one index", func(t *testing.T) {
		acc := NewResponsesBufferedAccumulator()
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &msg})
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, OutputIndex: intPointer(1), Item: &alias})
		acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &tool})
		resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: []dto.ResponsesOutput{msg}}
		acc.SupplementResponseOutput(resp)
		assert.Equal(t, []dto.ResponsesOutput{msg}, resp.Output)
	})
	for _, first := range []string{"", "fc"} {
		t.Run("initial call id "+first, func(t *testing.T) {
			acc := NewResponsesBufferedAccumulator()
			added := tool
			added.CallId = first
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &msg})
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, OutputIndex: intPointer(1), Item: &added})
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(1), Item: &tool})
			resp := &dto.OpenAIResponsesResponse{Status: []byte(`"completed"`), Output: []dto.ResponsesOutput{msg}}
			acc.SupplementResponseOutput(resp)
			want := []dto.ResponsesOutput{msg}
			if first == "" {
				want = append(want, tool)
			}
			assert.Equal(t, want, resp.Output)
		})
	}
	for _, status := range []string{"failed", "incomplete", "cancelled", "completed"} {
		t.Run(status+" without a confirmed tool", func(t *testing.T) {
			acc := NewResponsesBufferedAccumulator()
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, OutputIndex: intPointer(0), Item: &msg})
			eventType := responsesEventOutputItemDone
			if status == "completed" {
				eventType = responsesEventOutputItemAdded
			}
			acc.ProcessEvent(&dto.ResponsesStreamResponse{Type: eventType, OutputIndex: intPointer(1), Item: &tool})
			resp := &dto.OpenAIResponsesResponse{Status: []byte(`"` + status + `"`), Output: []dto.ResponsesOutput{msg}}
			acc.SupplementResponseOutput(resp)
			assert.Equal(t, []dto.ResponsesOutput{msg}, resp.Output)
			if status != "completed" {
				resp.Output = nil
				acc.SupplementResponseOutput(resp)
				assert.Equal(t, []dto.ResponsesOutput{msg}, resp.Output)
			}
		})
	}
}

func TestStreamFailureSuppressesPendingToolsAndLateEvents(t *testing.T) {
	for _, event := range []dto.ResponsesStreamResponse{
		{Type: "response.cancelled"}, {Type: "response.canceled"}, {Type: "error"},
		{Type: "response.done", Response: &dto.OpenAIResponsesResponse{Status: []byte(`"canceled"`)}},
	} {
		t.Run(event.Type, func(t *testing.T) {
			chat := newTestResponsesStreamState()
			claude := NewResponsesToClaudeStreamState("r", "test")
			pending := &dto.ResponsesStreamResponse{Type: responsesEventFunctionArgsDelta, ItemID: "item", Delta: "{}"}
			mustStreamChunks(t, chat, pending)
			_, _, err := claude.ConvertChunk(pending, 0)
			require.NoError(t, err)
			_, err = ResponsesStreamEventToChatChunks(&event, chat)
			require.Error(t, err)
			_, _, err = claude.ConvertChunk(&event, 0)
			require.Error(t, err)
			require.Empty(t, FinalizeResponsesToChatStream(chat))
			require.Empty(t, mustStreamChunks(t, chat, &dto.ResponsesStreamResponse{Type: responsesEventOutputTextDelta, Delta: "late"}))
			events, err := claude.Finalize(0)
			require.NoError(t, err)
			require.Empty(t, events)
		})
	}
}

func TestStreamNeverConfirmsMalformedFunctionArguments(t *testing.T) {
	for _, arguments := range []string{"[]", "null", "{", `"quoted"`} {
		t.Run(arguments, func(t *testing.T) {
			chat := newTestResponsesStreamState()
			item := dto.ResponsesOutput{Type: "function_call", ID: "item", Name: "execute", CallId: "call"}
			mustStreamChunks(t, chat, &dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, Item: &item})
			mustStreamChunks(t, chat, &dto.ResponsesStreamResponse{Type: responsesEventFunctionArgsDelta, ItemID: item.ID, Delta: arguments})
			chunks := mustStreamChunks(t, chat, &dto.ResponsesStreamResponse{Type: responsesEventCompleted})
			for _, chunk := range chunks {
				for _, choice := range chunk.Choices {
					assert.Empty(t, choice.Delta.ToolCalls)
					if choice.FinishReason != nil {
						assert.NotEqual(t, "tool_calls", *choice.FinishReason)
					}
				}
			}
		})
	}
}

func TestResponsesStreamRestoresOnlyMissingStableMessages(t *testing.T) {
	for _, done := range []bool{true, false} {
		state := newTestResponsesStreamState()
		first := dto.ResponsesOutput{Type: "message", ID: "one", Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "A"}}}
		second := dto.ResponsesOutput{Type: "message", ID: "two", Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: "B"}}}
		chunks := mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventOutputTextDelta, ItemID: "one", Delta: "A"})
		if done {
			chunks = append(chunks, mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, Item: &second})...)
		}
		chunks = append(chunks, mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventCompleted, Response: &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{first, second}}})...)
		var text strings.Builder
		for _, chunk := range chunks {
			for _, choice := range chunk.Choices {
				text.WriteString(choice.Delta.GetContentString())
			}
		}
		assert.Equal(t, "AB", text.String())
	}
}

func TestResponsesStreamToolRejectsConflictingItemID(t *testing.T) {
	state := newTestResponsesStreamState()
	item := dto.ResponsesOutput{Type: "function_call", ID: "one", CallId: "call", Name: "lookup"}
	mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, OutputIndex: intPointer(0), Item: &item})
	chunks := mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventFunctionArgsDelta, OutputIndex: intPointer(0), ItemID: "other", Delta: "{}"})
	assert.Empty(t, chunks)
	for _, chunk := range FinalizeResponsesToChatStream(state) {
		for _, choice := range chunk.Choices {
			assert.Empty(t, choice.Delta.ToolCalls)
			if choice.FinishReason != nil {
				assert.NotEqual(t, "tool_calls", *choice.FinishReason)
			}
		}
	}
}

func TestResponsesStreamCompletesOnlyMatchingTextPrefixes(t *testing.T) {
	for _, tc := range []struct{ name, id, snapshot, want string }{
		{"by item", "msg", "hello world", "hello world"},
		{"by output index", "", "hello world", "hello world"},
		{"conflicting snapshot", "msg", "other", "hello"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := newTestResponsesStreamState()
			index := intPointer(0)
			item := dto.ResponsesOutput{Type: "message", ID: tc.id, Content: []dto.ResponsesOutputContent{{Type: "output_text", Text: tc.snapshot}}}
			events := []dto.ResponsesStreamResponse{
				{Type: responsesEventOutputTextDelta, ItemID: tc.id, OutputIndex: index, Delta: "hel"},
				{Type: responsesEventOutputTextDelta, ItemID: tc.id, OutputIndex: index, Delta: "lo"},
				{Type: responsesEventOutputItemDone, OutputIndex: index, Item: &item},
				{Type: responsesEventCompleted, Response: &dto.OpenAIResponsesResponse{Output: []dto.ResponsesOutput{item}}},
			}
			var text strings.Builder
			for i := range events {
				for _, chunk := range mustStreamChunks(t, state, &events[i]) {
					for _, choice := range chunk.Choices {
						text.WriteString(choice.Delta.GetContentString())
					}
				}
			}
			assert.Equal(t, tc.want, text.String())
			assert.Equal(t, tc.want, state.UsageText())
			require.Nil(t, state.toolByKey)
			require.Nil(t, state.pendingArgsByOutputIndex)
			buffered := NewResponsesBufferedAccumulator()
			for i := range events[:3] {
				buffered.ProcessEvent(&events[i])
			}
			output := buffered.BuildOutput()
			require.Len(t, output, 1)
			assert.Equal(t, tc.want, output[0].Content[0].Text)
		})
	}
}
