package cachebreak

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func markedRequest() *dto.ClaudeRequest {
	marker := json.RawMessage(`{"type":"ephemeral"}`)
	return &dto.ClaudeRequest{
		Model:  "claude-sonnet-4",
		System: []dto.ClaudeMediaMessage{{Type: "text", Text: pointer("sys")}},
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "text", CacheControl: marker}}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "text", CacheControl: marker}}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "text", CacheControl: marker}}},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "text", CacheControl: marker}}},
			{Role: "user", Content: []dto.ClaudeMediaMessage{{Type: "text", CacheControl: marker}}},
		},
	}
}

func pointer(value string) *string { return &value }

func TestTrimKeepsTheFourEarliestBreakpoints(t *testing.T) {
	request := markedRequest()
	require.Equal(t, 5, Count(request))
	removed := Trim(request, DefaultLimit)
	require.Len(t, removed, 1)
	assert.Equal(t, "messages[4].content[0]", removed[0])
	assert.Equal(t, 4, Count(request))
	assert.Equal(t, []string{"messages[0].content[0]", "messages[1].content[0]", "messages[2].content[0]", "messages[3].content[0]"}, BreaksOf(request))
}

func TestInjectDoesNotExceedTheLimitWhenTheClientMarkedFour(t *testing.T) {
	request := markedRequest()
	Trim(request, DefaultLimit)
	before := BreaksOf(request)
	assert.Empty(t, Inject(request, 100_000, DefaultMinimumTokens, DefaultLimit))
	assert.Equal(t, before, BreaksOf(request))
}

func TestInjectMarksSystemToolAndSecondToLastAssistant(t *testing.T) {
	request := &dto.ClaudeRequest{
		Model:  "claude-sonnet-4",
		System: []dto.ClaudeMediaMessage{{Type: "text", Text: pointer("sys")}},
		Tools:  []dto.Tool{{Name: "ls", InputSchema: json.RawMessage(`{"type":"object"}`)}},
		Messages: []dto.ClaudeMessage{
			{Role: "user", Content: "one"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "text", Text: pointer("first answer")}}},
			{Role: "user", Content: "two"},
			{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "text", Text: pointer("second answer")}}},
			{Role: "user", Content: "three"},
		},
	}
	assert.Empty(t, Inject(request, 100, DefaultMinimumTokens, DefaultLimit), "a prefix below the minimum is not marked")
	injected := Inject(request, 20_000, DefaultMinimumTokens, DefaultLimit)
	assert.Len(t, injected, 3)
	assert.Equal(t, []string{"system[0]", "tools[0]", "messages[1].content[0]"}, injected)
	assert.NotContains(t, BreaksOf(request), "messages[3].content[0]", "the newest assistant turn is never marked")
}
