package contextmgmt

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// roughEstimate is a stable stand-in for a tokenizer: every block costs one
// token and its content costs one per four bytes, so removing a block or
// emptying an input always lowers the number.
func roughEstimate(request dto.ClaudeRequest) int {
	total := 0
	for _, message := range request.Messages {
		if message.IsStringContent() {
			total += 1 + len(message.GetStringContent())/4
			continue
		}
		blocks, err := message.ParseContent()
		if err != nil {
			continue
		}
		for _, block := range blocks {
			total += 1
			switch block.Type {
			case "text":
				total += len(block.GetText()) / 4
			case "tool_use":
				total += len(block.Name) / 4
				encoded, _ := json.Marshal(block.Input)
				total += len(encoded) / 4
			case "tool_result":
				total += contentWeight(block.Content)
			}
		}
	}
	return total
}

func contentWeight(content any) int {
	switch value := content.(type) {
	case nil:
		return 0
	case string:
		return len(value) / 4
	default:
		encoded, _ := json.Marshal(value)
		return len(encoded) / 4
	}
}

func toolCall(id string, name string, input any) dto.ClaudeMediaMessage {
	return dto.ClaudeMediaMessage{Type: "tool_use", Id: id, Name: name, Input: input}
}

func toolResult(id string, content any) dto.ClaudeMediaMessage {
	return dto.ClaudeMediaMessage{Type: "tool_result", ToolUseId: id, Content: content}
}

// history builds one user message followed by an assistant tool_use and a user
// tool_result turn per call.
func history(calls ...dto.ClaudeMediaMessage) []dto.ClaudeMessage {
	messages := []dto.ClaudeMessage{{Role: "user", Content: "start"}}
	for index := range calls {
		messages = append(messages,
			dto.ClaudeMessage{Role: "assistant", Content: []dto.ClaudeMediaMessage{calls[index]}},
			dto.ClaudeMessage{Role: "user", Content: []dto.ClaudeMediaMessage{toolResult(calls[index].Id, "result of "+calls[index].Id)}},
		)
	}
	return messages
}

func editJSON(t *testing.T, edits ...map[string]any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(map[string]any{"edits": edits})
	require.NoError(t, err)
	return encoded
}

// labels renders a history as role:type:id so a test can assert what survived.
func labels(t *testing.T, messages []dto.ClaudeMessage) []string {
	t.Helper()
	rendered := make([]string, 0, len(messages))
	for index := range messages {
		if messages[index].IsStringContent() {
			rendered = append(rendered, messages[index].Role+":string")
			continue
		}
		blocks, err := messages[index].ParseContent()
		require.NoError(t, err)
		for _, block := range blocks {
			rendered = append(rendered, messages[index].Role+":"+block.Type+":"+block.Id+block.ToolUseId)
		}
	}
	return rendered
}

func textPointer(value string) *string {
	return &value
}

func TestParseAcceptsBothShapesAndRejectsOtherEdits(t *testing.T) {
	tests := []struct {
		name     string
		raw      string
		wantOK   bool
		wantKeep int
	}{
		{name: "edits array", raw: `{"edits":[{"type":"clear_tool_uses_20250919","keep":{"type":"tool_uses","value":2}}]}`, wantOK: true, wantKeep: 2},
		{name: "bare strategy", raw: `{"type":"clear_tool_uses_20250919","trigger":{"type":"input_tokens","value":500}}`, wantOK: true, wantKeep: 3},
		{name: "other edit only", raw: `{"edits":[{"type":"clear_thinking_20251015"}]}`},
		{name: "absent", raw: ``},
		{name: "null", raw: `null`},
		{name: "unparsable", raw: `{"edits":`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			edit, ok := Parse(json.RawMessage(test.raw))
			assert.Equal(t, test.wantOK, ok)
			if !test.wantOK {
				assert.Nil(t, edit)
				return
			}
			require.NotNil(t, edit)
			assert.Equal(t, StrategyClearToolUses, edit.Type)
			assert.Equal(t, test.wantKeep, keepValue(edit))
		})
	}
}

func TestApplySkipsWhenNoEditIsPresent(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request := &dto.ClaudeRequest{Messages: history(toolCall("toolu_1", "ls", map[string]any{}))}
	before := labels(t, request.Messages)

	result, err := Apply(ctx, request, roughEstimate, 1)
	require.NoError(t, err)
	assert.False(t, result.Applied)
	assert.Empty(t, result.RemovedPairs)
	assert.Equal(t, before, labels(t, request.Messages))
	require.Len(t, collector.Diagnostics(), 1)
	assert.Equal(t, "context_management_skipped", collector.Diagnostics()[0].Code)
}

func TestApplySkipsWhenTheEstimatorIsMissing(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages:          history(toolCall("toolu_1", "ls", map[string]any{})),
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses}),
	}
	result, err := Apply(context.Background(), request, nil, 1)
	require.NoError(t, err)
	assert.False(t, result.Applied)
	assert.Len(t, request.Messages, 3)
}

func TestApplyLeavesHistoryBelowTheTrigger(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request := &dto.ClaudeRequest{
		Messages:          history(toolCall("toolu_1", "ls", map[string]any{})),
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses}),
	}
	before := labels(t, request.Messages)

	result, err := Apply(ctx, request, roughEstimate, 1000000)
	require.NoError(t, err)
	assert.False(t, result.Applied)
	assert.Empty(t, result.RemovedPairs)
	assert.Equal(t, before, labels(t, request.Messages))
	require.NotEmpty(t, collector.Diagnostics())
	assert.Equal(t, "context_management_skipped", collector.Diagnostics()[0].Code)
	assert.Contains(t, collector.Diagnostics()[0].Message, "below the trigger")
}

func TestApplyUsesTheRequestTriggerOverTheMinimum(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "read", map[string]any{"path": "a"}),
			toolCall("toolu_2", "read", map[string]any{"path": "b"}),
		),
		ContextManagement: editJSON(t, map[string]any{
			"type":    StrategyClearToolUses,
			"trigger": map[string]any{"type": "input_tokens", "value": 100000},
			"keep":    map[string]any{"type": "tool_uses", "value": 0},
		}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	assert.False(t, result.Applied, "the request trigger of 100000 wins over a minimum of 1")
	assert.Len(t, request.Messages, 5)
}

func TestApplyKeepsTheNewestPairs(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "read", map[string]any{"path": "a"}),
			toolCall("toolu_2", "read", map[string]any{"path": "b"}),
			toolCall("toolu_3", "read", map[string]any{"path": "c"}),
			toolCall("toolu_4", "read", map[string]any{"path": "d"}),
		),
		ContextManagement: editJSON(t, map[string]any{
			"type": StrategyClearToolUses,
			"keep": map[string]any{"type": "tool_uses", "value": 2},
		}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	assert.Equal(t, 2, result.RemovedPairs)
	assert.Positive(t, result.RecoveredTokens)

	remaining := labels(t, request.Messages)
	assert.NotContains(t, remaining, "assistant:tool_use:toolu_1")
	assert.NotContains(t, remaining, "user:tool_result:toolu_1")
	assert.NotContains(t, remaining, "assistant:tool_use:toolu_2")
	assert.Contains(t, remaining, "assistant:tool_use:toolu_3")
	assert.Contains(t, remaining, "user:tool_result:toolu_3")
	assert.Contains(t, remaining, "assistant:tool_use:toolu_4")
	assert.Contains(t, remaining, "user:tool_result:toolu_4")
}

func TestApplyDefaultsToKeepingTheNewestThree(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "read", map[string]any{"path": "a"}),
			toolCall("toolu_2", "read", map[string]any{"path": "b"}),
			toolCall("toolu_3", "read", map[string]any{"path": "c"}),
			toolCall("toolu_4", "read", map[string]any{"path": "d"}),
			toolCall("toolu_5", "read", map[string]any{"path": "e"}),
		),
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	assert.Equal(t, 2, result.RemovedPairs)
	assert.Contains(t, labels(t, request.Messages), "assistant:tool_use:toolu_3")
}

func TestApplyRemovesPairsTogetherAndDropsEmptyTurns(t *testing.T) {
	messages := []dto.ClaudeMessage{
		{Role: "user", Content: "start"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{
			{Type: "text", Text: textPointer("checking")},
			toolCall("toolu_1", "read", map[string]any{"path": "a"}),
		}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{toolResult("toolu_1", "content")}},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{toolCall("toolu_2", "read", map[string]any{"path": "b"})}},
		{Role: "user", Content: []dto.ClaudeMediaMessage{toolResult("toolu_2", "content")}},
	}
	request := &dto.ClaudeRequest{
		Messages:          messages,
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses, "keep": map[string]any{"type": "tool_uses", "value": 0}}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	assert.Equal(t, 2, result.RemovedPairs)

	require.Len(t, request.Messages, 2, "the assistant text turn survives, every emptied turn is dropped")
	assert.Equal(t, "start", request.Messages[0].Content)
	blocks, err := request.Messages[1].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "text", blocks[0].Type)
	assert.Equal(t, "checking", blocks[0].GetText())
}

func TestApplyLeavesAnUnansweredCallAlone(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "start"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{toolCall("toolu_open", "read", map[string]any{"path": "a"})}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{toolCall("toolu_2", "read", map[string]any{"path": "b"})}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{toolResult("toolu_2", "content")}},
		},
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses, "keep": map[string]any{"type": "tool_uses", "value": 0}}),
	}
	_, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	assert.Contains(t, labels(t, request.Messages), "assistant:tool_use:toolu_open")
}

func TestApplyNeverTouchesStringContentMessages(t *testing.T) {
	messages := history(toolCall("toolu_1", "read", map[string]any{"path": "a"}))
	messages = append(messages, dto.ClaudeMessage{Role: "user", Content: "please continue"})
	request := &dto.ClaudeRequest{
		Messages:          messages,
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses, "keep": map[string]any{"type": "tool_uses", "value": 0}}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	last := request.Messages[len(request.Messages)-1]
	assert.True(t, last.IsStringContent())
	assert.Equal(t, "please continue", last.Content)
}

func TestApplyExcludedToolsAreNeverCleared(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "memory", map[string]any{"key": "important"}),
			toolCall("toolu_2", "read", map[string]any{"path": "b"}),
			toolCall("toolu_3", "read", map[string]any{"path": "c"}),
		),
		ContextManagement: editJSON(t, map[string]any{
			"type":          StrategyClearToolUses,
			"keep":          map[string]any{"type": "tool_uses", "value": 0},
			"exclude_tools": []string{"memory"},
		}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	assert.Equal(t, 2, result.RemovedPairs)

	remaining := labels(t, request.Messages)
	assert.Contains(t, remaining, "assistant:tool_use:toolu_1")
	assert.Contains(t, remaining, "user:tool_result:toolu_1")
	assert.NotContains(t, remaining, "assistant:tool_use:toolu_2")
	assert.NotContains(t, remaining, "assistant:tool_use:toolu_3")
}

func TestClearToolInputsKeepsRequiredKeys(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "read", map[string]any{"path": "a.go", "offset": 40, "limit": 20}),
			toolCall("toolu_2", "read", map[string]any{"path": "b.go"}),
		),
		Tools: []any{dto.Tool{
			Name:        "read",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"offset":{"type":"integer"},"limit":{"type":"integer"}},"required":["path"]}`),
		}},
		ContextManagement: editJSON(t, map[string]any{
			"type":              StrategyClearToolUses,
			"keep":              map[string]any{"type": "tool_uses", "value": 1},
			"clear_tool_inputs": true,
		}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.Equal(t, 1, result.RemovedPairs)

	cleared, err := request.Messages[1].ParseContent()
	require.NoError(t, err)
	require.Len(t, cleared, 1)
	assert.Equal(t, "tool_use", cleared[0].Type, "the call stays visible so the model knows the tool ran")
	assert.Equal(t, map[string]any{"path": "a.go"}, cleared[0].Input)

	assert.NotContains(t, labels(t, request.Messages), "user:tool_result:toolu_1")
	kept, err := request.Messages[2].ParseContent()
	require.NoError(t, err)
	require.Len(t, kept, 1)
	assert.Equal(t, map[string]any{"path": "b.go"}, kept[0].Input, "the kept tail is untouched")
}

func TestClearToolInputsLeavesNonObjectInputAlone(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "raw", "not-an-object"),
			toolCall("toolu_2", "raw", map[string]any{"path": "b"}),
		),
		Tools: []any{dto.Tool{Name: "raw", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		ContextManagement: editJSON(t, map[string]any{
			"type":              StrategyClearToolUses,
			"keep":              map[string]any{"type": "tool_uses", "value": 1},
			"clear_tool_inputs": true,
		}),
	}
	_, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)

	blocks, err := request.Messages[1].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, "not-an-object", blocks[0].Input)
}

func TestClearToolInputsLeavesInputWhenSchemaIsMissing(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "unknown", map[string]any{"path": "a"}),
			toolCall("toolu_2", "unknown", map[string]any{"path": "b"}),
		),
		ContextManagement: editJSON(t, map[string]any{
			"type":              StrategyClearToolUses,
			"keep":              map[string]any{"type": "tool_uses", "value": 1},
			"clear_tool_inputs": true,
		}),
	}
	_, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	blocks, err := request.Messages[1].ParseContent()
	require.NoError(t, err)
	require.Len(t, blocks, 1)
	assert.Equal(t, map[string]any{"path": "a"}, blocks[0].Input)
}

func TestClearAtLeastInsufficientLeavesHistoryUnchanged(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "read", map[string]any{"path": "a"}),
			toolCall("toolu_2", "read", map[string]any{"path": "b"}),
		),
		ContextManagement: editJSON(t, map[string]any{
			"type":           StrategyClearToolUses,
			"keep":           map[string]any{"type": "tool_uses", "value": 0},
			"clear_at_least": map[string]any{"type": "input_tokens", "value": 100000},
		}),
	}
	before := labels(t, request.Messages)

	result, err := Apply(ctx, request, roughEstimate, 1)
	require.NoError(t, err)
	assert.False(t, result.Applied)
	assert.Zero(t, result.RemovedPairs)
	assert.Positive(t, result.RecoveredTokens, "the declined amount is reported so the caller can explain it")
	assert.Equal(t, before, labels(t, request.Messages))
	require.NotEmpty(t, collector.Diagnostics())
	assert.Equal(t, "context_management_skipped", collector.Diagnostics()[0].Code)
	assert.Contains(t, collector.Diagnostics()[0].Message, "less than clear_at_least")
}

func TestClearAtLeastMetAppliesTheEdit(t *testing.T) {
	request := &dto.ClaudeRequest{
		Messages: history(
			toolCall("toolu_1", "read", map[string]any{"path": "a"}),
			toolCall("toolu_2", "read", map[string]any{"path": "b"}),
		),
		ContextManagement: editJSON(t, map[string]any{
			"type":           StrategyClearToolUses,
			"keep":           map[string]any{"type": "tool_uses", "value": 0},
			"clear_at_least": map[string]any{"type": "input_tokens", "value": 1},
		}),
	}
	result, err := Apply(context.Background(), request, roughEstimate, 1)
	require.NoError(t, err)
	assert.True(t, result.Applied)
	assert.Equal(t, 2, result.RemovedPairs)
	assert.Positive(t, result.RecoveredTokens)
	assert.Len(t, request.Messages, 1)
}

func TestApplyRecordsAnAppliedDiagnostic(t *testing.T) {
	ctx, collector := convdiag.WithCollector(context.Background())
	request := &dto.ClaudeRequest{
		Messages:          history(toolCall("toolu_1", "read", map[string]any{"path": "a"})),
		ContextManagement: editJSON(t, map[string]any{"type": StrategyClearToolUses, "keep": map[string]any{"type": "tool_uses", "value": 0}}),
	}
	result, err := Apply(ctx, request, roughEstimate, 1)
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.NotEmpty(t, collector.Diagnostics())
	assert.Equal(t, "context_management_applied", collector.Diagnostics()[0].Code)
	assert.Equal(t, "context_management", collector.Diagnostics()[0].Path)
	require.NotEmpty(t, result.Reasons)
}

func TestParseCompactionReadsTheCompactEdit(t *testing.T) {
	envelope := json.RawMessage(`{"edits":[{"type":"compact_20260112"}]}`)
	if !ParseCompaction(envelope) {
		t.Fatal("an edits envelope naming compact_20260112 must be read as a compaction")
	}
	bare := json.RawMessage(`{"type":"compact_20260112"}`)
	if !ParseCompaction(bare) {
		t.Fatal("a bare compact_20260112 object must be read as a compaction")
	}
	for name, raw := range map[string]json.RawMessage{
		"clear only": json.RawMessage(`{"edits":[{"type":"clear_tool_uses_20250919","trigger":{"type":"input_tokens","value":1}}]}`),
		"empty":      nil,
		"null":       json.RawMessage(`null`),
		"garbage":    json.RawMessage(`[1,2]`),
	} {
		t.Run(name, func(t *testing.T) {
			if ParseCompaction(raw) {
				t.Fatalf("%s must not read as a compaction", name)
			}
		})
	}
}
