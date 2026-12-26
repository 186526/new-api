package oairesponses

import (
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/dto"
	sharedopenai "github.com/186526/new-api/relaykit/relayconvert/internal/shared/openai"
	"github.com/stretchr/testify/require"
)

func TestStreamToolInputContract(t *testing.T) {
	custom := dto.ResponsesOutput{Type: responsesOutputTypeCustomToolCall, ID: "tool", Name: "execute"}
	function := custom
	function.Type = responsesOutputTypeFunctionCall
	object := custom
	object.Input = []byte("{}")
	text := custom
	text.Input = []byte("\"echo\"")
	empty := custom
	empty.Input = []byte("\"\"")
	added := func(item dto.ResponsesOutput) dto.ResponsesStreamResponse {
		return dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, Item: &item}
	}
	done := func(item dto.ResponsesOutput) dto.ResponsesStreamResponse {
		return dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, Item: &item}
	}
	arg := "{}"
	unconfirmed := empty
	unconfirmed.Status = "in_progress"
	blank := ""
	delta := dto.ResponsesStreamResponse{Type: responsesEventFunctionArgsDelta, ItemID: "tool", Delta: "{}"}
	indexed := added(function)
	indexed.OutputIndex = intPointer(0)
	otherIndex := delta
	otherIndex.OutputIndex = intPointer(1)
	for _, test := range []struct {
		name   string
		events []dto.ResponsesStreamResponse
		valid  bool
	}{
		{"different output index", []dto.ResponsesStreamResponse{indexed, otherIndex}, false},
		{"placeholder", []dto.ResponsesStreamResponse{added(unconfirmed)}, false},
		{"pending custom delta", []dto.ResponsesStreamResponse{added(unconfirmed), {Type: responsesEventCustomToolInputDelta, ItemID: custom.ID, Delta: "ech"}}, false},
		{"confirmed blank", []dto.ResponsesStreamResponse{added(unconfirmed), {Type: responsesEventCustomToolInputDone, ItemID: custom.ID, Input: &blank}}, true},
		{"object input", []dto.ResponsesStreamResponse{done(object)}, false},
		{"missing input", []dto.ResponsesStreamResponse{done(custom)}, false},
		{"different item type", []dto.ResponsesStreamResponse{added(function), done(text)}, false},
		{"different delta type", []dto.ResponsesStreamResponse{added(custom), delta}, false},
		{"different pending type", []dto.ResponsesStreamResponse{delta, added(custom)}, false},
		{"different completion type", []dto.ResponsesStreamResponse{added(function), delta, {Type: responsesEventCustomToolInputDone, ItemID: "tool", Input: &arg}}, false},
		{"string input", []dto.ResponsesStreamResponse{added(custom), done(text)}, true},
		{"empty string", []dto.ResponsesStreamResponse{done(empty)}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			checkToolOutput(t, test.events, test.valid)
		})
	}
}

func checkToolOutput(t *testing.T, events []dto.ResponsesStreamResponse, valid bool) {
	t.Helper()
	state := newTestResponsesStreamState()
	buffered := NewResponsesBufferedAccumulator()
	for i := range events {
		mustStreamChunks(t, state, &events[i])
		buffered.ProcessEvent(&events[i])
	}
	chunks := FinalizeResponsesToChatStream(state)
	last := chunks[len(chunks)-1].Choices[0]
	require.NotNil(t, last.FinishReason)
	require.Equal(t, valid, *last.FinishReason == "tool_calls", "stream")
	response := &dto.OpenAIResponsesResponse{}
	buffered.SupplementResponseOutput(response)
	require.Equal(t, valid, len(response.Output) == 1, "buffer")
}

func TestStreamToolInputBound(t *testing.T) {
	item := dto.ResponsesOutput{Type: responsesOutputTypeFunctionCall, ID: "tool", Name: "execute"}
	payload := "{}" + strings.Repeat(" ", sharedopenai.MaxToolCallBufferBytes-2)
	events := []dto.ResponsesStreamResponse{
		{Type: responsesEventFunctionArgsDelta, ItemID: item.ID, Delta: payload},
		{Type: responsesEventOutputItemAdded, Item: &item},
		{Type: responsesEventFunctionArgsDelta, ItemID: item.ID, Delta: " "},
	}
	checkToolOutput(t, events[:2], true)
	checkToolOutput(t, events, false)
}

func TestStreamToolRetainsEmittedID(t *testing.T) {
	state := newTestResponsesStreamState()
	item := dto.ResponsesOutput{Type: responsesOutputTypeFunctionCall, ID: "item", Name: "lookup"}
	chunks := mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventOutputItemAdded, Item: &item})
	item.CallId = "later"
	item.Arguments = []byte("{}")
	chunks = append(chunks, mustStreamChunks(t, state, &dto.ResponsesStreamResponse{Type: responsesEventOutputItemDone, Item: &item})...)
	var ids []string
	for _, chunk := range chunks {
		for _, choice := range chunk.Choices {
			for _, call := range choice.Delta.ToolCalls {
				ids = append(ids, call.ID)
			}
		}
	}
	require.Equal(t, []string{"item", "item"}, ids)
}
