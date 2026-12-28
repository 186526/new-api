package claudemessages

import (
	"strings"
	"testing"

	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/internal/carry"
	"github.com/stretchr/testify/require"
)

func TestReasoningOnlyClosedBoundedStreamBlocks(t *testing.T) {
	for _, test := range []struct {
		name, data               string
		closed, failed, expected bool
	}{
		{"complete", "opaque", true, false, true},
		{"partial", "opaque", false, false, false},
		{"too large", strings.Repeat("x", carry.MaxCarrierBytes), true, false, false},
		{"upstream failure", "opaque", true, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := NewClaudeToChatStreamState()
			index := 0
			_, err := state.ConvertChunk(&dto.ClaudeResponse{Type: "content_block_start", Index: &index, ContentBlock: &dto.ClaudeMediaMessage{Type: "redacted_thinking", Data: test.data}})
			require.NoError(t, err)
			if test.closed {
				_, err = state.ConvertChunk(&dto.ClaudeResponse{Type: "content_block_stop", Index: &index})
				require.NoError(t, err)
			}
			stop := "end_turn"
			terminal := &dto.ClaudeResponse{Type: "message_delta", Delta: &dto.ClaudeMediaMessage{StopReason: &stop}}
			if test.failed {
				terminal = &dto.ClaudeResponse{Type: "error"}
			}
			_, err = state.ConvertChunk(terminal)
			require.NoError(t, err)
			source, chat := state.ReasoningTurn()
			require.Equal(t, test.expected, source != nil && chat != nil)
		})
	}
}
