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
//   - A tool_use with no result gains one, marked is_error, in the next user
//     turn. Anthropic rejects the whole request otherwise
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
	repair := claudeRepair{
		ctx:          ctx,
		messages:     messages,
		contents:     contents,
		parsed:       parsed,
		callOwners:   callOwners,
		placeholders: make(map[string]struct{}),
	}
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
	// placeholders records the ids this repair wrote into pending, so a
	// client's own tool_result with the same text is never mistaken for one.
	placeholders map[string]struct{}
}

func (repair *claudeRepair) turn(index int) {
	message := repair.messages[index]
	isUser := message.Role == "user"
	if !isUser && len(repair.pending) > 0 {
		repair.releasePending(index)
	}
	if !repair.parsed[index] {
		repair.plainTurn(message, index, isUser)
		return
	}
	repair.repaired = append(repair.repaired, dto.ClaudeMessage{Role: message.Role, Content: repair.contentBlocks(index, isUser)})
	if !isUser {
		appendDanglingCalls(&repair.pending, repair.placeholders, repair.contents, index)
	}
}

// plainTurn keeps a string-content message, annexing pending placeholders to
// a user turn so the call still reaches the model.
func (repair *claudeRepair) plainTurn(message dto.ClaudeMessage, index int, isUser bool) {
	if isUser && len(repair.pending) > 0 {
		blocks := repair.takePending(index, nil)
		if len(blocks) > 0 {
			text := fmt.Sprint(message.Content)
			blocks = append(blocks, dto.ClaudeMediaMessage{Type: "text", Text: &text})
			repair.repaired = append(repair.repaired, dto.ClaudeMessage{Role: message.Role, Content: blocks})
			return
		}
	}
	repair.repaired = append(repair.repaired, message)
}

// contentBlocks returns one turn's blocks with placeholders first in a user
// turn and orphan tool_result blocks rewritten to text.
func (repair *claudeRepair) contentBlocks(index int, isUser bool) []dto.ClaudeMediaMessage {
	blocks := repair.contents[index]
	kept := make([]dto.ClaudeMediaMessage, 0, len(blocks)+len(repair.pending))
	if isUser {
		kept = append(kept, repair.takePending(index, toolResultsIn(blocks))...)
	}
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

// takePending removes this turn's answered placeholders and drops placeholders
// whose real result arrives after an intervening turn. The remaining placeholder
// blocks are returned for this user turn.
func (repair *claudeRepair) takePending(index int, answeredHere map[string]struct{}) []dto.ClaudeMediaMessage {
	blocks := append([]dto.ClaudeMediaMessage(nil), repair.pending...)
	repair.pending = nil
	kept := blocks[:0]
	for _, block := range blocks {
		if _, isPlaceholder := repair.placeholders[block.ToolUseId]; !isPlaceholder {
			kept = append(kept, block)
			continue
		}
		if _, answered := answeredHere[block.ToolUseId]; answered {
			continue
		}
		if laterAnsweredFrom(repair.contents, block.ToolUseId, index+1) {
			repair.outOfOrder(block.ToolUseId)
			continue
		}
		kept = append(kept, block)
	}
	return kept
}

// releasePending drops calls a later turn answers and flushes placeholders for
// the calls no turn answers.
func (repair *claudeRepair) releasePending(index int) {
	kept := repair.pending[:0]
	for _, block := range repair.pending {
		if laterAnsweredFrom(repair.contents, block.ToolUseId, index) {
			repair.outOfOrder(block.ToolUseId)
			continue
		}
		kept = append(kept, block)
	}
	repair.pending = kept
	repair.flushPending("interrupted")
}

func (repair *claudeRepair) outOfOrder(id string) {
	convdiag.Add(repair.ctx, types.ConversionDiagnostic{
		Code:     "tool_result_out_of_order",
		Path:     "messages",
		Message:  fmt.Sprintf("tool_result %q arrives after an intervening turn; no placeholder was written", id),
		Severity: types.ConversionDiagnosticWarning,
	})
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

func toolResultsIn(blocks []dto.ClaudeMediaMessage) map[string]struct{} {
	answered := make(map[string]struct{})
	for _, block := range blocks {
		if block.Type == "tool_result" {
			answered[block.ToolUseId] = struct{}{}
		}
	}
	return answered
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
// turn that this repair has not queued yet. A call a later turn answers is
// queued too: takePending drops the stand-in when that result arrives, and
// releasePending reports the result that arrives after an intervening turn.
func appendDanglingCalls(pending *[]dto.ClaudeMediaMessage, placeholders map[string]struct{}, contents [][]dto.ClaudeMediaMessage, index int) {
	for _, block := range contents[index] {
		if block.Type != "tool_use" || block.Id == "" {
			continue
		}
		if _, queued := placeholders[block.Id]; queued {
			continue
		}
		placeholders[block.Id] = struct{}{}
		*pending = append(*pending, dto.ClaudeMediaMessage{
			Type:      "tool_result",
			ToolUseId: block.Id,
			Content:   NoResultText,
			IsError:   boolPointer(true),
		})
	}
}

func laterAnsweredFrom(contents [][]dto.ClaudeMediaMessage, id string, from int) bool {
	if from < 0 {
		from = 0
	}
	for later := from; later < len(contents); later++ {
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
