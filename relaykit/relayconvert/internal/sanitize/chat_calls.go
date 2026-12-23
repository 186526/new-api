package sanitize

import (
	"context"
	"fmt"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/internal/convdiag"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// ChatMessages repairs a Chat Completions history:
//
//   - An assistant tool call with no later tool message gains one, carrying
//     NoResultText, directly after the contiguous tool batch that follows it.
//     A call whose answer is separated from its assistant turn by other
//     messages is left to that answer and reported instead.
//   - A tool message whose tool_call_id names no earlier call becomes user
//     text.
//
// Only placeholder insertion changes the message order.
func ChatMessages(ctx context.Context, messages []dto.Message) ([]dto.Message, error) {
	repair := chatRepair{
		ctx:         ctx,
		messages:    messages,
		answers:     chatAnswers(messages),
		callOwners:  chatCallOwners(messages),
		queued:      make(map[string]struct{}),
		insertAfter: make(map[int][]dto.Message),
	}
	for index, message := range messages {
		if message.Role == "assistant" {
			repair.assistantTurn(index, message)
		}
	}
	return repair.repaired(), nil
}

// chatRepair holds the indexes and placeholder ids gathered from one history.
type chatRepair struct {
	ctx         context.Context
	messages    []dto.Message
	answers     map[string][]int
	callOwners  map[string]int
	queued      map[string]struct{}
	insertAfter map[int][]dto.Message
}

// assistantTurn queues the stand-in tool messages this assistant message needs.
func (repair *chatRepair) assistantTurn(index int, message dto.Message) {
	if len(message.ToolCalls) == 0 {
		return
	}
	batchEnd := contiguousToolBatch(repair.messages, index)
	for _, call := range message.ParseToolCalls() {
		if call.ID == "" {
			continue
		}
		if _, known := repair.queued[call.ID]; known {
			continue
		}
		repair.queued[call.ID] = struct{}{}
		answerIndex, answered := firstAnswerAfter(repair.answers, call.ID, index)
		if answered {
			if answerIndex > batchEnd {
				repair.outOfOrder(call.ID)
			}
			continue
		}
		placeholder := dto.Message{Role: "tool", ToolCallId: call.ID}
		placeholder.SetStringContent(NoResultText)
		repair.insertAfter[batchEnd] = append(repair.insertAfter[batchEnd], placeholder)
	}
}

func (repair *chatRepair) outOfOrder(id string) {
	convdiag.Add(repair.ctx, types.ConversionDiagnostic{
		Code:     "tool_result_out_of_order",
		Path:     "messages",
		Message:  fmt.Sprintf("tool result %q arrives after an intervening turn; no placeholder was written", id),
		Severity: types.ConversionDiagnosticWarning,
	})
}

// repaired writes the history back with placeholders after their batches and
// orphan tool messages rewritten to user text.
func (repair *chatRepair) repaired() []dto.Message {
	repaired := make([]dto.Message, 0, len(repair.messages))
	for index, message := range repair.messages {
		if message.Role == "tool" && !repair.namesEarlierCall(message.ToolCallId, index) {
			repair.orphan(index, message)
			message = chatToolMessageAsUser(message)
		}
		repaired = append(repaired, message)
		repaired = append(repaired, repair.insertAfter[index]...)
	}
	return repaired
}

func (repair *chatRepair) orphan(index int, message dto.Message) {
	convdiag.Add(repair.ctx, types.ConversionDiagnostic{
		Code:     "tool_result_without_call",
		Path:     fmt.Sprintf("messages[%d]", index),
		Message:  fmt.Sprintf("tool message %q names no earlier tool call; its text was sent as user text", message.ToolCallId),
		Severity: types.ConversionDiagnosticWarning,
	})
}

func (repair *chatRepair) namesEarlierCall(id string, index int) bool {
	owner, ok := repair.callOwners[id]
	return ok && owner < index
}

// chatAnswers maps a call id to the indices of the tool messages answering it.
func chatAnswers(messages []dto.Message) map[string][]int {
	answers := make(map[string][]int)
	for index, message := range messages {
		if message.Role == "tool" && message.ToolCallId != "" {
			answers[message.ToolCallId] = append(answers[message.ToolCallId], index)
		}
	}
	return answers
}

// chatCallOwners maps a call id to the index of the assistant message that
// first declares it.
func chatCallOwners(messages []dto.Message) map[string]int {
	owners := make(map[string]int)
	for index, message := range messages {
		if message.Role != "assistant" || len(message.ToolCalls) == 0 {
			continue
		}
		for _, call := range message.ParseToolCalls() {
			if call.ID == "" {
				continue
			}
			if _, known := owners[call.ID]; !known {
				owners[call.ID] = index
			}
		}
	}
	return owners
}

// contiguousToolBatch returns the last index of the run of tool messages that
// directly follows the assistant turn; it is the assistant index when no tool
// message follows.
func contiguousToolBatch(messages []dto.Message, assistantIndex int) int {
	end := assistantIndex
	for end+1 < len(messages) && messages[end+1].Role == "tool" {
		end++
	}
	return end
}

func firstAnswerAfter(answers map[string][]int, id string, index int) (int, bool) {
	for _, position := range answers[id] {
		if position > index {
			return position, true
		}
	}
	return 0, false
}

func chatToolMessageAsUser(message dto.Message) dto.Message {
	message.Role = "user"
	message.ToolCallId = ""
	return message
}
