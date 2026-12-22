package pipeline

import (
	"context"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStepOrderIsFixed(t *testing.T) {
	want := []string{"decode_sidecar", "contextmgmt", "sanitize", "cachebreak_trim", "outbound_strip"}
	assert.Equal(t, want, Steps)
	assert.Less(t, slices.Index(Steps, "sanitize"), slices.Index(Steps, "cachebreak_trim"),
		"pair repair runs before breakpoint trimming, so a placeholder block can never be trimmed away from its call")
}

func TestClaudeMessagesRepairsDanglingCalls(t *testing.T) {
	repaired, err := ClaudeMessages(context.Background(), []dto.ClaudeMessage{
		{Role: "user", Content: "list"},
		{Role: "assistant", Content: []dto.ClaudeMediaMessage{{Type: "tool_use", Id: "toolu_1", Name: "ls"}}},
	})
	require.NoError(t, err)
	require.Len(t, repaired, 3)
	assert.Equal(t, "user", repaired[2].Role)
}
