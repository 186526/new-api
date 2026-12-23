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

func TestDanglingToolUseGainsAnErrorResult(t *testing.T) {
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "list the files"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
	}
	repaired, err := ClaudeMessages(context.Background(), messages)
	require.NoError(t, err)
	require.Len(t, repaired, 3)
	assert.Equal(t, "user", repaired[2].Role)
	blocks, err := repaired[2].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "tool_result", blocks[0].Type)
	assert.Equal(t, "toolu_1", blocks[0].ToolUseId)
	assert.Equal(t, NoResultText, blocks[0].Content)
	require.NotNil(t, blocks[0].IsError)
	assert.True(t, *blocks[0].IsError)
}

func TestAnsweredToolUseIsNotTouched(t *testing.T) {
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "list the files"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_1", Content: "a.go"}}},
	}
	repaired, err := ClaudeMessages(context.Background(), messages)
	require.NoError(t, err)
	assert.Len(t, repaired, 3)
}

func TestOrphanToolResultBecomesUserText(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_missing", Content: "boom"}}},
		{Role: "user", Content: "continue"},
	}
	repaired, err := ClaudeMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 2)
	blocks, err := repaired[0].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "text", blocks[0].Type)
	assert.Equal(t, "boom", blocks[0].GetText())
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "tool_result_without_call", collector.Diagnostics()[0].Code)
}

// An unanswered call that a system message interrupts is left alone when a
// later turn carries its real result: the result is what the upstream needs,
// and inserting a placeholder before the system message would rewrite the
// prompt prefix and lose the upstream cache.
func TestOrderIsKeptWhenASystemMessageInterruptsTheBatch(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "list the files"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
		{Role: "system", Content: "reminder"},
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_1", Content: "a.go"}}},
	}
	repaired, err := ClaudeMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 4)
	assert.Equal(t, "system", repaired[2].Role)
	last, err := repaired[3].ParseContent()
	require.NoError(t, err)
	require.Len(t, last, 1)
	assert.Equal(t, "a.go", last[0].Content)
	codes := make([]string, 0, len(collector.Diagnostics()))
	for _, diagnostic := range collector.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.NotContains(t, codes, "tool_result_without_call")
}

func TestStringContentMessagesKeepTheirShape(t *testing.T) {
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "hi"},
		{Role: "assistant", Content: "hello"},
	}
	repaired, err := ClaudeMessages(context.Background(), messages)
	require.NoError(t, err)
	require.Len(t, repaired, 2)
	assert.Equal(t, "hi", repaired[0].Content)
	assert.Equal(t, "hello", repaired[1].Content)
}

func TestEmptyToolResultTextUsesThePlaceholder(t *testing.T) {
	converted, ok := toolResultAsText(dto.ClaudeMediaMessage{Content: ""})
	require.True(t, ok)
	assert.Equal(t, NoResultText, converted.GetText())
	assert.Equal(t, "text", converted.Type)
}

// A client's own result may repeat the placeholder sentence; identity, not
// text, decides which blocks the repair may drop.
func TestClientResultWithPlaceholderTextSurvives(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "run it"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_1", Content: NoResultText}}},
	}
	repaired, err := ClaudeMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 3)
	blocks, err := repaired[2].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, NoResultText, blocks[0].Content)
	assert.Nil(t, blocks[0].IsError)
	assert.Empty(t, collector.Diagnostics())
}

// A duplicated tool_use id gets one placeholder, not one per declaration.
func TestDuplicateToolUseIDIsQueuedOnce(t *testing.T) {
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "run it"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
	}
	repaired, err := ClaudeMessages(context.Background(), messages)
	require.NoError(t, err)
	placeholders := 0
	for _, message := range repaired {
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			if block.Type == "tool_result" && block.ToolUseId == "toolu_1" {
				placeholders++
			}
		}
	}
	assert.Equal(t, 1, placeholders)
}

// A result that arrives after an intervening turn is left where the client put
// it: the call is reported, no placeholder is inserted before the interruption.
func TestOutOfOrderAnsweredCallIsReported(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "run it"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{}}}},
		{Role: "system", Content: "reminder"},
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_1", Content: "a.go"}}},
	}
	repaired, err := ClaudeMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 4)
	codes := make([]string, 0, len(collector.Diagnostics()))
	for _, diagnostic := range collector.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "tool_result_out_of_order")
	assert.NotContains(t, codes, "tool_result_interrupted")
	assert.NotContains(t, codes, "tool_result_pending")
}

func TestAnsweredHistoryIsByteIdentical(t *testing.T) {
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "run it"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "text", Text: pointerToString("running")},
			{Type: "tool_use", Id: "toolu_1", Name: "ls", Input: map[string]any{"path": "/"}},
		}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_1", Content: "a.go"}}},
	}
	before, err := json.Marshal(messages)
	require.NoError(t, err)
	repaired, err := ClaudeMessages(context.Background(), messages)
	require.NoError(t, err)
	after, err := json.Marshal(repaired)
	require.NoError(t, err)
	assert.JSONEq(t, string(before), string(after))
	assert.Equal(t, string(before), string(after))
}

func pointerToString(value string) *string {
	return &value
}

// A split batch reports each answered call and still flushes a placeholder for
// the call no turn answers.
func TestSplitBatchReportsAnsweredAndFlushesUnanswered(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "run both"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "tool_use", Id: "toolu_answered", Name: "ls", Input: map[string]any{}},
			{Type: "tool_use", Id: "toolu_dropped", Name: "ls", Input: map[string]any{}},
		}},
		{Role: "assistant", Content: "one moment"},
		{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "tool_result", ToolUseId: "toolu_answered", Content: "a.go"}}},
	}
	repaired, err := ClaudeMessages(ctx, messages)
	require.NoError(t, err)
	require.Len(t, repaired, 5)
	flushed, err := repaired[2].ParseContent()
	require.NoError(t, err)
	require.Len(t, flushed, 1)
	assert.Equal(t, "toolu_dropped", flushed[0].ToolUseId)
	codes := make([]string, 0, len(collector.Diagnostics()))
	for _, diagnostic := range collector.Diagnostics() {
		codes = append(codes, diagnostic.Code)
	}
	assert.Contains(t, codes, "tool_result_out_of_order")
	assert.Contains(t, codes, "tool_result_interrupted")
	for _, diagnostic := range collector.Diagnostics() {
		if diagnostic.Code == "tool_result_out_of_order" {
			assert.Equal(t, "messages", diagnostic.Path)
			assert.Contains(t, diagnostic.Message, "toolu_answered")
		}
	}
}
