// Package sanitize repairs histories that a strict upstream would reject,
// without changing their order.
package sanitize

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// NoResultText stands in for a tool call the client never answered. Its
// is_error flag tells the model the call failed, so it can retry instead of
// reading an empty result as success.
const NoResultText = "[no result: the tool call did not complete]"

// ClaudeMessages repairs a Claude Messages history:
//
//   - A tool_use with no later tool_result gains one, marked is_error, in the
//     next user turn. Anthropic rejects the whole request otherwise
//     ("tool_use ids were found without tool_result blocks").
//   - A tool_result whose id names no earlier tool_use keeps its text as user
//     text.
//
// The message order never changes: moving blocks across a system message would
// rewrite the prompt prefix and lose the upstream cache. A call whose result a
// later turn still carries is answered by that result; a placeholder is only
// written when no turn answers the call at all.
func ClaudeMessages(ctx context.Context, messages []dto.ClaudeMessage) ([]dto.ClaudeMessage, error) {
	contents, parsed, err := parseContents(messages)
	if err != nil {
		return nil, err
	}
	callOwners := indexToolUses(contents)
	repair := claudeRepair{ctx: ctx, messages: messages, contents: contents, parsed: parsed, callOwners: callOwners}
	for index := range messages {
		repair.turn(index)
	}
	repair.flushPending("pending")
	return repair.repaired, nil
}

// claudeRepair walks a history once, writing the repaired messages to
// repaired and holding unanswered calls in pending until the next user turn.
type claudeRepair struct {
	ctx        context.Context
	messages   []dto.ClaudeMessage
	contents   [][]dto.ClaudeMediaMessage
	parsed     []bool
	callOwners map[string]int
	repaired   []dto.ClaudeMessage
	pending    []dto.ClaudeMediaMessage
}

func (repair *claudeRepair) turn(index int) {
	message := repair.messages[index]
	isUser := message.Role == "user"
	if !isUser && len(repair.pending) > 0 {
		repair.flushPending("interrupted")
	}
	if !repair.parsed[index] {
		repair.plainTurn(message, isUser)
		return
	}
	repair.repaired = append(repair.repaired, dto.ClaudeMessage{Role: message.Role, Content: repair.contentBlocks(index, isUser)})
	if !isUser {
		appendDanglingCalls(&repair.pending, repair.contents, index)
	}
}

// plainTurn keeps a string-content message, annexing pending placeholders to
// a user turn so the call still reaches the model.
func (repair *claudeRepair) plainTurn(message dto.ClaudeMessage, isUser bool) {
	if isUser && len(repair.pending) > 0 {
		text := fmt.Sprint(message.Content)
		blocks := append([]dto.ClaudeMediaMessage(nil), repair.pending...)
		repair.pending = nil
		blocks = append(blocks, dto.ClaudeMediaMessage{Type: "text", Text: &text})
		repair.repaired = append(repair.repaired, dto.ClaudeMessage{Role: message.Role, Content: blocks})
		return
	}
	repair.repaired = append(repair.repaired, message)
}

// contentBlocks returns one turn's blocks with placeholders first in a user
// turn and orphan tool_result blocks rewritten to text.
func (repair *claudeRepair) contentBlocks(index int, isUser bool) []dto.ClaudeMediaMessage {
	blocks := repair.contents[index]
	kept := make([]dto.ClaudeMediaMessage, 0, len(blocks)+len(repair.pending))
	if isUser {
		kept = append(kept, repair.pending...)
	}
	repair.pending = nil
	answeredHere := make(map[string]struct{})
	for _, block := range blocks {
		if block.Type == "tool_result" {
			answeredHere[block.ToolUseId] = struct{}{}
		}
	}
	kept = withoutAnsweredPlaceholders(kept, answeredHere)
	for _, block := range blocks {
		if block.Type != "tool_result" || answersEarlierCall(repair.callOwners, block.ToolUseId, index) {
			kept = append(kept, block)
			continue
		}
		convdiag.Add(repair.ctx, types.ConversionDiagnostic{
			Code:     "tool_result_without_call",
			Path:     fmt.Sprintf("messages[%d].content", index),
			Message:  fmt.Sprintf("tool_result %q names no earlier tool_use; its text was sent as user text", block.ToolUseId),
			Severity: types.ConversionDiagnosticWarning,
		})
		if converted, ok := toolResultAsText(block); ok {
			kept = append(kept, converted)
		}
	}
	return kept
}

func (repair *claudeRepair) flushPending(reason string) {
	if len(repair.pending) == 0 {
		return
	}
	convdiag.Add(repair.ctx, types.ConversionDiagnostic{
		Code:     "tool_result_" + reason,
		Path:     "messages",
		Message:  fmt.Sprintf("%d tool call(s) had no user turn at the expected position; placeholder results were written here", len(repair.pending)),
		Severity: types.ConversionDiagnosticWarning,
	})
	repair.repaired = append(repair.repaired, dto.ClaudeMessage{Role: "user", Content: repair.pending})
	repair.pending = nil
}

// withoutAnsweredPlaceholders drops stand-in results whose call the same turn
// answers for real, which the upstream would read as a duplicate.
func withoutAnsweredPlaceholders(blocks []dto.ClaudeMediaMessage, answered map[string]struct{}) []dto.ClaudeMediaMessage {
	kept := blocks[:0]
	for _, block := range blocks {
		if block.Type == "tool_result" && block.Content == NoResultText {
			if _, ok := answered[block.ToolUseId]; ok {
				continue
			}
		}
		kept = append(kept, block)
	}
	return kept
}

func parseContents(messages []dto.ClaudeMessage) ([][]dto.ClaudeMediaMessage, []bool, error) {
	contents := make([][]dto.ClaudeMediaMessage, len(messages))
	parsed := make([]bool, len(messages))
	for index := range messages {
		if messages[index].IsStringContent() {
			continue
		}
		blocks, err := messages[index].ParseContent()
		if err != nil {
			return nil, nil, err
		}
		contents[index] = blocks
		parsed[index] = true
	}
	return contents, parsed, nil
}

func indexToolUses(contents [][]dto.ClaudeMediaMessage) map[string]int {
	owners := make(map[string]int)
	for index, blocks := range contents {
		for _, block := range blocks {
			if block.Type == "tool_use" && block.Id != "" {
				owners[block.Id] = index
			}
		}
	}
	return owners
}

// appendDanglingCalls queues a stand-in result for every call in the given
// turn that no later turn answers.
func appendDanglingCalls(pending *[]dto.ClaudeMediaMessage, contents [][]dto.ClaudeMediaMessage, index int) {
	for _, block := range contents[index] {
		if block.Type != "tool_use" || block.Id == "" {
			continue
		}
		if laterAnswered(contents, block.Id, index) {
			continue
		}
		*pending = append(*pending, dto.ClaudeMediaMessage{
			Type:      "tool_result",
			ToolUseId: block.Id,
			Content:   NoResultText,
			IsError:   boolPointer(true),
		})
	}
}

// laterAnswered reports whether a turn after index carries a tool_result for
// this call.
func laterAnswered(contents [][]dto.ClaudeMediaMessage, id string, index int) bool {
	for later := index + 1; later < len(contents); later++ {
		for _, block := range contents[later] {
			if block.Type == "tool_result" && block.ToolUseId == id {
				return true
			}
		}
	}
	return false
}

func answersEarlierCall(callOwners map[string]int, id string, index int) bool {
	owner, ok := callOwners[id]
	return ok && owner < index
}

func toolResultAsText(block dto.ClaudeMediaMessage) (dto.ClaudeMediaMessage, bool) {
	var text string
	switch content := block.Content.(type) {
	case nil:
		text = ""
	case string:
		text = content
	default:
		encoded, err := json.Marshal(content)
		if err != nil {
			return dto.ClaudeMediaMessage{}, false
		}
		text = string(encoded)
	}
	if text == "" {
		text = NoResultText
	}
	return dto.ClaudeMediaMessage{Type: "text", Text: &text}, true
}

func boolPointer(value bool) *bool {
	return &value
}
