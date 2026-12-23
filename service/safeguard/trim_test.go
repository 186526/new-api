package safeguard

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func trimPolicy() safeguard_setting.Policy {
	return safeguard_setting.Policy{
		Enabled:         true,
		Backend:         safeguard_setting.BackendLLM,
		Model:           "judge-model",
		Timeout:         30,
		AutoTimeout:     5,
		TranscriptChars: 60,
		EntryChars:      20,
		ToolResultChars: 10,
		MaxTokens:       512,
	}
}

func TestTrimTranscriptKeepsNewestEntries(t *testing.T) {
	policy := trimPolicy()
	policy.TranscriptChars = 32
	entries := []Entry{
		{Role: "user", Text: "aaaaaaaa"},
		{Role: "assistant", Text: "bbbbbbbb"},
		{Role: "user", Text: "cccccccc"},
	}
	trimmed := trimTranscript(entries, policy)
	require.Len(t, trimmed, 2)
	assert.Equal(t, "bbbbbbbb", trimmed[0].Text)
	assert.Equal(t, "cccccccc", trimmed[1].Text)
}

func TestTrimEntryBoundsToolResultAndText(t *testing.T) {
	policy := trimPolicy()
	entries := []Entry{
		{Role: "tool", ToolName: "read", ToolResult: "0123456789abcdef"},
		{Role: "user", Text: "0123456789abcdef0123456789abcdef"},
	}
	trimmed := trimTranscript(entries, policy)
	require.Len(t, trimmed, 2)
	assert.LessOrEqual(t, len(trimmed[0].ToolResult), policy.ToolResultChars)
	assert.Equal(t, "6789abcdef", trimmed[0].ToolResult)
	assert.LessOrEqual(t, len(trimmed[1].Text), policy.EntryChars)
	assert.True(t, strings.HasPrefix(trimmed[1].Text, truncationMarker))
	assert.True(t, strings.HasSuffix(trimmed[1].Text, "abcdef"))
}

func TestTrimTranscriptKeepsTailOfOneOversizedEntry(t *testing.T) {
	policy := trimPolicy()
	policy.TranscriptChars = 16
	trimmed := trimTranscript([]Entry{{Role: "user", Text: strings.Repeat("x", 200)}}, policy)
	require.Len(t, trimmed, 1)
	assert.LessOrEqual(t, entrySize(trimmed[0]), policy.TranscriptChars)
	assert.True(t, strings.HasSuffix(trimmed[0].Text, "x"))
}

func TestTrimTranscriptWithoutEntriesAnswersNil(t *testing.T) {
	assert.Nil(t, trimTranscript(nil, trimPolicy()))
}

func TestRenderTranscriptFlattensAnEntry(t *testing.T) {
	rendered := renderTranscript([]Entry{
		{Role: "assistant", ToolName: "bash", ToolResult: "ok"},
		{Role: "user", Text: "continue"},
	})
	assert.Equal(t, "assistant tool=bash: ok\nuser: continue", rendered)
}
