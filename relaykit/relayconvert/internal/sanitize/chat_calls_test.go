package sanitize

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assistantWithCalls(ids ...string) dto.Message {
	calls := make([]dto.ToolCallRequest, 0, len(ids))
	for _, id := range ids {
		calls = append(calls, dto.ToolCallRequest{ID: id, Type: "function", Function: dto.FunctionRequest{Name: "ls", Arguments: "{}"}})
	}
	message := dto.Message{Role: "assistant"}
	message.SetToolCalls(calls)
	return message
}

func toolAnswer(id, text string) dto.Message {
	message := dto.Message{Role: "tool", ToolCallId: id}
	message.SetStringContent(text)
	return message
}

func TestChatDanglingCallGainsAToolMessage(t *testing.T) {
	messages := []dto.Message{
		{Role: "user", Content: "list the files"},
		assistantWithCalls("call_1"),
	}
	repaired, err := ChatMessages(context.Background(), messages)
	require.NoError(t, err)
	require.Len(t, repaired, 3)
	assert.Equal(t, "tool", repaired[2].Role)
	assert.Equal(t, "call_1", repaired[2].ToolCallId)
	assert.Equal(t, NoResultText, repaired[2].StringContent())
}

func TestChatPlaceholderFollowsTheContiguousToolBatch(t *testing.T) {
	messages := []dto.Message{
		{Role: "user", Content: "list the files"},
		assistantWithCalls("call_1", "call_2"),
		toolAnswer("call_1", "a.go"),
		{Role: "user", Content: "thanks"},
	}
	repaired, err := ChatMessages(context.Background(), messages)
	require.NoError(t, err)
	require.Len(t, repaired, 5)
	assert.Equal(t, "call_2", repaired[3].ToolCallId)
	assert.Equal(t, "user", repaired[4].Role)
}

func TestChatOrphanToolMessageBecomesUserText(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.Message{
		toolAnswer("call_missing", "boom"),
		{Role: "user", Content: "continue"},
	}
	repaired, err := ChatMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 2)
	assert.Equal(t, "user", repaired[0].Role)
	assert.Equal(t, "", repaired[0].ToolCallId)
	assert.Equal(t, "boom", repaired[0].StringContent())
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "tool_result_without_call", collector.Diagnostics()[0].Code)
}

func TestChatDuplicateCallIDIsAnsweredOnce(t *testing.T) {
	messages := []dto.Message{
		{Role: "user", Content: "list the files"},
		assistantWithCalls("call_1"),
		assistantWithCalls("call_1"),
	}
	repaired, err := ChatMessages(context.Background(), messages)
	require.NoError(t, err)
	placeholders := 0
	for _, message := range repaired {
		if message.Role == "tool" && message.ToolCallId == "call_1" {
			placeholders++
		}
	}
	assert.Equal(t, 1, placeholders)
}

func TestChatDuplicateCallWithOneAnswerGainsNoPlaceholder(t *testing.T) {
	messages := []dto.Message{
		{Role: "user", Content: "list the files"},
		assistantWithCalls("call_1"),
		assistantWithCalls("call_1"),
		toolAnswer("call_1", "a.go"),
	}
	repaired, err := ChatMessages(context.Background(), messages)
	require.NoError(t, err)
	for _, message := range repaired {
		assert.NotEqual(t, NoResultText, message.StringContent())
	}
}

func TestChatOutOfOrderAnswerIsReported(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.Message{
		{Role: "user", Content: "list the files"},
		assistantWithCalls("call_1"),
		{Role: "user", Content: "meanwhile"},
		toolAnswer("call_1", "a.go"),
	}
	repaired, err := ChatMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 4)
	codes := make([]string, 0, len(collector.Diagnostics()))
	for _, diagnostic := range collector.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "tool_result_out_of_order")
}

func TestChatPairedHistoryIsByteIdentical(t *testing.T) {
	messages := []dto.Message{
		{Role: "user", Content: "list the files"},
		assistantWithCalls("call_1"),
		toolAnswer("call_1", "a.go"),
		{Role: "assistant", Content: "done"},
	}
	before, err := json.Marshal(messages)
	require.NoError(t, err)
	repaired, err := ChatMessages(context.Background(), messages)
	require.NoError(t, err)
	after, err := json.Marshal(repaired)
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after))
}
