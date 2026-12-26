package oairesponses

import (
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	sharedopenai "github.com/186526/new-api/relaykit/relayconvert/internal/shared/openai"
	"github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

// Argument events can precede the tool declaration. Keep a single buffer
// through that transition, and count only newly appended bytes.
type toolInputBuffer struct {
	pendingArgsByOutputIndex map[int]*toolInput
	pendingArgsByItemID      map[string]*toolInput
	size                     int
}

type toolInput struct {
	itemID      string
	outputIndex *int
	custom      bool
	confirmed   bool
	present     bool
	data        strings.Builder
}

func (input *toolInput) matches(event *dto.ResponsesStreamResponse, custom bool) bool {
	if input.custom != custom {
		return false
	}
	if index := event.OutputIndex; index != nil {
		if *index < 0 || (input.outputIndex != nil && *index != *input.outputIndex) {
			return false
		}
		if input.outputIndex == nil {
			input.outputIndex = kitutil.GetPointer(*index)
		}
	}
	if id := responseStreamEventItemID(event); id != "" {
		if input.itemID != "" && input.itemID != id {
			return false
		}
		input.itemID = id
	}
	return true
}

func customToolInput(item *dto.ResponsesOutput) (string, bool) {
	var text string
	if kitutil.GetJsonType(item.Input) != "string" || kitutil.Unmarshal(item.Input, &text) != nil {
		return "", false
	}
	return text, true
}

func (input *toolInput) complete() bool {
	if input == nil || !input.present {
		return false
	}
	if input.custom {
		return input.confirmed
	}
	return sharedopenai.IsToolArgumentObject(input.data.String())
}

func (buffer *toolInputBuffer) append(input *toolInput, delta string) bool {
	if len(delta) > sharedopenai.MaxToolCallBufferBytes-buffer.size {
		return false
	}
	buffer.size += len(delta)
	input.present = true
	input.data.WriteString(delta)
	return true
}

func (buffer *toolInputBuffer) snapshot(input *toolInput, text string) bool {
	suffix, ok := strings.CutPrefix(text, input.data.String())
	return ok && buffer.append(input, suffix)
}

func (buffer *toolInputBuffer) bind(input *toolInput, event *dto.ResponsesStreamResponse) *toolInput {
	id := responseStreamEventItemID(event)
	if event.OutputIndex != nil {
		index := *event.OutputIndex
		if pending := buffer.pendingArgsByOutputIndex[index]; pending != nil {
			if input != nil {
				return nil
			}
			input = pending
			delete(buffer.pendingArgsByOutputIndex, index)
		}
	}
	if pending := buffer.pendingArgsByItemID[id]; pending != nil {
		// Two unrelated argument streams cannot be concatenated safely.
		if input != nil {
			return nil
		}
		input = pending
		delete(buffer.pendingArgsByItemID, id)
	}
	custom := event.Item.Type == responsesOutputTypeCustomToolCall
	if input == nil {
		input = &toolInput{custom: custom}
	}
	if !input.matches(event, custom) {
		return nil
	}
	// Added events carry an empty placeholder even when no input ever arrives.
	if input.custom && event.Type != responsesEventOutputItemAdded {
		input.confirmed = true
	}
	if !buffer.applySnapshot(input, event.Item) {
		return nil
	}
	return input
}

func (buffer *toolInputBuffer) applySnapshot(input *toolInput, item *dto.ResponsesOutput) bool {
	if input.custom {
		if len(item.Input) == 0 {
			return true
		}
		text, ok := customToolInput(item)
		return ok && ((!input.confirmed && text == "") || buffer.snapshot(input, text))
	}
	text := item.ArgumentsString()
	return text == "" || buffer.snapshot(input, text)
}

func (buffer *toolInputBuffer) pending(event *dto.ResponsesStreamResponse, custom bool) *toolInput {
	id := strings.TrimSpace(event.ItemID)
	if event.OutputIndex != nil {
		index := *event.OutputIndex
		if buffer.pendingArgsByOutputIndex == nil {
			buffer.pendingArgsByOutputIndex = make(map[int]*toolInput)
		}
		if buffer.pendingArgsByOutputIndex[index] == nil {
			buffer.pendingArgsByOutputIndex[index] = &toolInput{custom: custom}
		}
		return buffer.pendingArgsByOutputIndex[index]
	}
	if id == "" {
		return nil
	}
	if buffer.pendingArgsByItemID == nil {
		buffer.pendingArgsByItemID = make(map[string]*toolInput)
	}
	if buffer.pendingArgsByItemID[id] == nil {
		buffer.pendingArgsByItemID[id] = &toolInput{custom: custom}
	}
	return buffer.pendingArgsByItemID[id]
}

func (buffer *toolInputBuffer) arguments(input *toolInput, event *dto.ResponsesStreamResponse) bool {
	custom := event.Type == responsesEventCustomToolInputDelta || event.Type == responsesEventCustomToolInputDone
	if input == nil {
		input = buffer.pending(event, custom)
		if input == nil {
			return true
		}
	}
	if !input.matches(event, custom) {
		return false
	}
	if event.Type == responsesEventFunctionArgsDelta || event.Type == responsesEventCustomToolInputDelta {
		return buffer.append(input, event.Delta)
	}
	final := event.Arguments
	if custom {
		final = event.Input
		input.confirmed = true
	}
	if final != nil && !buffer.snapshot(input, *final) {
		return false
	}
	return input.complete()
}
