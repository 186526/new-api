package claudemessages

import (
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/dto"
	sharedopenai "github.com/186526/new-api/relaykit/relayconvert/internal/shared/openai"
	"github.com/stretchr/testify/require"
)

func TestClaudeStreamToolValidationBuffer(t *testing.T) {
	state := NewClaudeToChatStreamState()
	index := 5
	handle := func(event dto.ClaudeResponse) error {
		event.Index = &index
		_, err := state.ConvertChunk(&event)
		return err
	}
	require.NoError(t, handle(dto.ClaudeResponse{Type: "content_block_start", ContentBlock: &dto.ClaudeMediaMessage{Type: "text"}}))
	require.Nil(t, state.openTools)
	start := dto.ClaudeResponse{Type: "content_block_start", ContentBlock: &dto.ClaudeMediaMessage{Type: "tool_use", Id: "call", Name: "read"}}
	require.NoError(t, handle(start))
	payload := "{}" + strings.Repeat(" ", sharedopenai.MaxToolCallBufferBytes-2)
	delta := dto.ClaudeResponse{Type: "content_block_delta", Delta: &dto.ClaudeMediaMessage{Type: "input_json_delta", PartialJson: &payload}}
	require.NoError(t, handle(delta))
	require.Equal(t, sharedopenai.MaxToolCallBufferBytes, state.toolBytes)
	payload = " "
	require.ErrorContains(t, handle(delta), "buffer limit")
	require.NoError(t, handle(dto.ClaudeResponse{Type: "content_block_stop"}))
	require.Zero(t, state.toolBytes)
	require.Empty(t, state.openTools)
	index++
	require.NoError(t, handle(start))
	payload = "{}"
	require.NoError(t, handle(delta))
	require.NoError(t, handle(dto.ClaudeResponse{Type: "content_block_stop"}))
	require.False(t, state.HasIncompleteTool())
}
