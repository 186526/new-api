package oairesponses

import (
	"maps"
	"slices"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	sharedopenai "github.com/186526/new-api/relaykit/relayconvert/internal/shared/openai"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

type ResponsesBufferedAccumulator struct {
	SkipCustomToolRecovery bool
	ambiguousOutput        bool
	items                  []*responsesBufferedItem
	outputIndexToItemIdx   map[int]int
	itemIDToItemIdx        map[string]int
	lastUnindexedItemIdx   int
	tools                  []*responsesBufferedTool
	outputIndexToToolIdx   map[int]int
	itemIDToToolIdx        map[string]int
	toolInputBuffer
}

type responsesBufferedItem struct {
	OutputIndex         *int
	Done                *dto.ResponsesOutput
	Type                string
	ID                  string
	Text                strings.Builder
	Annotations         []any
	ToolIndex           int
	NeedsReasoningBreak bool
}

type responsesBufferedTool struct {
	CallID string
	ItemID string
	Name   string
	input  *toolInput
}

func NewResponsesBufferedAccumulator() *ResponsesBufferedAccumulator {
	return &ResponsesBufferedAccumulator{
		outputIndexToItemIdx: make(map[int]int),
		itemIDToItemIdx:      make(map[string]int),
		lastUnindexedItemIdx: -1,
		outputIndexToToolIdx: make(map[int]int),
		itemIDToToolIdx:      make(map[string]int),
	}
}

func (a *ResponsesBufferedAccumulator) ProcessEvent(event *dto.ResponsesStreamResponse) {
	if a == nil || event == nil {
		return
	}
	switch event.Type {
	case responsesEventOutputTextDelta, responsesEventRefusalDelta:
		item := a.ensureItem(event, responsesOutputTypeMessage)
		item.Text.WriteString(event.Delta)
	case responsesEventOutputTextAnnotationAdded:
		item := a.ensureItem(event, responsesOutputTypeMessage)
		var annotation any
		if err := kitutil.Unmarshal(event.Annotation, &annotation); err == nil && annotation != nil {
			item.Annotations = append(item.Annotations, annotation)
		}
	case responsesEventReasoningSummaryDelta, responsesEventReasoningTextDelta:
		item := a.ensureItem(event, responsesOutputTypeReasoning)
		if item.NeedsReasoningBreak {
			appendSeparatedText(&item.Text, event.Delta)
			item.NeedsReasoningBreak = false
		} else {
			item.Text.WriteString(event.Delta)
		}
	case responsesEventReasoningSummaryDone, responsesEventReasoningTextDone:
		item := a.ensureItem(event, responsesOutputTypeReasoning)
		if item.Text.Len() == 0 && event.Text != nil {
			item.Text.WriteString(*event.Text)
		}
		if item.Text.Len() > 0 {
			item.NeedsReasoningBreak = true
		}
	case responsesEventOutputItemAdded, responsesEventOutputItemDone:
		if event.Item == nil {
			return
		}
		switch {
		case event.Item.Type == responsesOutputTypeReasoning:
			item := a.ensureItem(event, event.Item.Type)
			if item.Text.Len() == 0 {
				item.Text.WriteString(reasoningOutputText(event.Item))
			}
		case event.Item.Type == responsesOutputTypeMessage:
			item := a.ensureItem(event, event.Item.Type)
			snapshot := responseMessageText(event.Item)
			if rest, ok := strings.CutPrefix(snapshot, item.Text.String()); ok {
				item.Text.WriteString(rest)
			}
			if len(item.Annotations) == 0 {
				for _, content := range event.Item.Content {
					if content.Type == "output_text" || content.Type == "refusal" {
						item.Annotations = append(item.Annotations, content.Annotations...)
					}
				}
			}
		case isResponsesToolOutputType(event.Item.Type):
			tool := a.ensureTool(event)
			tool.input = a.bind(tool.input, event)
			if tool.input == nil {
				a.ambiguousOutput = true
			}
		case event.OutputIndex != nil && responseStreamEventItemID(event) != "":
			// Unknown and hosted items can anchor the terminal order. Keep
			// only the identity, never replay their payload as a new call.
			anchor := dto.ResponsesStreamResponse{OutputIndex: event.OutputIndex, ItemID: responseStreamEventItemID(event)}
			a.ensureItem(&anchor, event.Item.Type)
		}
	case responsesEventFunctionArgsDelta, responsesEventCustomToolInputDelta, responsesEventFunctionArgsDone, responsesEventCustomToolInputDone:
		var input *toolInput
		if idx, ok := a.findToolIndex(event); ok {
			input = a.tools[idx].input
		}
		if !a.arguments(input, event) {
			a.ambiguousOutput = true
		}
	}
}

func (a *ResponsesBufferedAccumulator) SupplementResponseOutput(resp *dto.OpenAIResponsesResponse) {
	if a == nil || resp == nil {
		return
	}
	status := resp.StatusString()
	if len(resp.Output) == 0 {
		// Keep partial text, but never promote failed or malformed calls to
		// executable output. Some compatible streams only provide deltas.
		output := slices.DeleteFunc(a.BuildOutput(), func(out dto.ResponsesOutput) bool {
			return isResponsesToolOutputType(out.Type) && (a.ambiguousOutput || !a.recoverableBufferedOutput(&out, status))
		})
		if conflictingOutputIDs(output) {
			output = slices.DeleteFunc(output, func(out dto.ResponsesOutput) bool {
				return isResponsesToolOutputType(out.Type)
			})
		}
		resp.Output = output
		return
	}
	if a.ambiguousOutput || (status != "" && status != "completed" && status != "incomplete") {
		return
	}
	// A full terminal list can omit call_id too. Restore identity independently
	// of whether we can safely recover missing output items.
	resp.Output = a.restoreCallIDs(resp.Output)
	if len(a.outputIndexToItemIdx) != len(a.items) || len(resp.Output) >= len(a.items) {
		return
	}

	// A partial terminal list must be an ordered subsequence of known items.
	// Keep its values authoritative, and never guess where to place a call.
	merged := make([]dto.ResponsesOutput, 0, len(a.outputIndexToItemIdx))
	next := 0
	for _, item := range a.orderedItems() {
		out := item.Done
		matched := false
		if next < len(resp.Output) {
			final := &resp.Output[next]
			sameID := item.ID != "" && item.ID == final.ID
			sameCall := out != nil && out.CallId != "" && out.CallId == final.CallId
			matched = item.Type == final.Type && (sameID || sameCall)
			if matched {
				out = final
				next++
			}
		}
		if !matched && !a.recoverableBufferedOutput(out, status) {
			continue
		}
		recovered := *out
		if !matched && out.Type == responsesOutputTypeMessage {
			recovered.Content = slices.Clone(out.Content)
			for i := range recovered.Content {
				recovered.Content[i].Annotations = recoverableAnnotations(out.Content[i].Annotations)
			}
		}
		merged = append(merged, recovered)
	}
	if next == len(resp.Output) && len(merged) > next && !conflictingOutputIDs(merged) {
		resp.Output = merged
	}
}

// Match only by a stable item ID. Positions may shift in a sparse terminal
// list, and the same function can be called more than once.
func (a *ResponsesBufferedAccumulator) restoreCallIDs(output []dto.ResponsesOutput) []dto.ResponsesOutput {
	var restored []dto.ResponsesOutput
	for i := range output {
		out := &output[i]
		if !isResponsesToolOutputType(out.Type) || strings.TrimSpace(out.CallId) != "" {
			continue
		}
		index, ok := a.itemIDToItemIdx[strings.TrimSpace(out.ID)]
		if !ok {
			continue
		}
		item := a.items[index]
		if item.Type != out.Type || item.ToolIndex < 0 {
			continue
		}
		tool := a.tools[item.ToolIndex]
		if tool.CallID == "" || tool.Name != strings.TrimSpace(out.Name) {
			continue
		}
		if restored == nil {
			restored = slices.Clone(output)
		}
		restored[i].CallId = tool.CallID
	}
	if restored == nil || conflictingOutputIDs(restored) {
		return output
	}
	return restored
}

// Item and call IDs have distinct namespaces, but a missing call ID falls
// back to the item ID when emitting a Chat or Claude tool invocation.
func conflictingOutputIDs(output []dto.ResponsesOutput) bool {
	seenIDs := make(map[string]bool)
	seenCalls := make(map[string]bool)
	for i := range output {
		out := &output[i]
		if id := strings.TrimSpace(out.ID); id != "" {
			if seenIDs[id] {
				return true
			}
			seenIDs[id] = true
		}
		if isResponsesToolOutputType(out.Type) {
			id := responsesToolCallID(out.CallId, out.ID)
			if seenCalls[id] {
				return true
			}
			seenCalls[id] = true
		}
	}
	return false
}

// Filter only recovered annotations. Leave original events and authoritative
// terminal messages untouched, including their normal validation path.
func recoverableAnnotations(annotations []any) []any {
	return slices.DeleteFunc(slices.Clone(annotations), func(annotation any) bool {
		converted, err := responseAnnotationToChat(annotation)
		return err != nil || converted == nil
	})
}

func (a *ResponsesBufferedAccumulator) recoverableBufferedOutput(out *dto.ResponsesOutput, responseStatus string) bool {
	if out == nil || (strings.TrimSpace(out.ID) == "" && strings.TrimSpace(out.CallId) == "") {
		return false
	}
	// An incomplete response may still contain useful text, but it must
	// never gain an executable tool call from the buffer.
	if responseStatus != "" && responseStatus != "completed" && isResponsesToolOutputType(out.Type) {
		return false
	}
	partialText := responseStatus == "incomplete" && out.Type == responsesOutputTypeMessage && out.Status == "incomplete"
	if out.Status != "" && out.Status != "completed" && !partialText {
		return false
	}
	switch out.Type {
	case responsesOutputTypeMessage:
		return (out.Role == "" || out.Role == "assistant") && len(out.Content) > 0
	case responsesOutputTypeReasoning:
		return len(out.Content) > 0 || len(out.Summary) > 0
	case responsesOutputTypeFunctionCall:
		return strings.TrimSpace(out.Name) != "" && sharedopenai.IsToolArgumentObject(out.ArgumentsString())
	case responsesOutputTypeCustomToolCall:
		return !a.SkipCustomToolRecovery && strings.TrimSpace(out.Name) != "" && kitutil.GetJsonType(out.Input) == "string" && kitutil.Valid(out.Input)
	}
	return false
}

// Preserve arrival order when an upstream omits indexes. Never allocate
// by the largest provider-supplied index.
func (a *ResponsesBufferedAccumulator) orderedItems() []*responsesBufferedItem {
	if a.ambiguousOutput || len(a.outputIndexToItemIdx) != len(a.items) {
		return a.items
	}
	ordered := make([]*responsesBufferedItem, 0, len(a.items))
	for _, index := range slices.Sorted(maps.Keys(a.outputIndexToItemIdx)) {
		ordered = append(ordered, a.items[a.outputIndexToItemIdx[index]])
	}
	return ordered
}

func (a *ResponsesBufferedAccumulator) BuildOutput() []dto.ResponsesOutput {
	if a == nil {
		return nil
	}
	out := make([]dto.ResponsesOutput, 0, len(a.items))
	for _, item := range a.orderedItems() {
		if item == nil {
			continue
		}
		switch item.Type {
		case responsesOutputTypeReasoning:
			if item.Text.Len() == 0 {
				continue
			}
			out = append(out, dto.ResponsesOutput{
				Type: item.Type,
				ID:   item.ID,
				Summary: []dto.ResponsesReasoningSummaryPart{
					{Type: "summary_text", Text: item.Text.String()},
				},
			})
		case responsesOutputTypeMessage:
			if item.Text.Len() == 0 {
				continue
			}
			out = append(out, dto.ResponsesOutput{
				Type: item.Type,
				ID:   item.ID,
				Role: "assistant",
				Content: []dto.ResponsesOutputContent{
					{Type: "output_text", Text: item.Text.String(), Annotations: recoverableAnnotations(item.Annotations)},
				},
			})
		case responsesOutputTypeFunctionCall, responsesOutputTypeCustomToolCall:
			if item.ToolIndex < 0 || item.ToolIndex >= len(a.tools) || a.tools[item.ToolIndex] == nil {
				continue
			}
			tool := a.tools[item.ToolIndex]
			if a.ambiguousOutput || !tool.input.complete() {
				continue
			}
			payloadRaw, _ := kitutil.Marshal(tool.input.data.String())
			output := dto.ResponsesOutput{
				Type:   item.Type,
				ID:     tool.ItemID,
				CallId: responsesToolCallID(tool.CallID, tool.ItemID),
				Name:   tool.Name,
			}
			if item.Done != nil {
				output.Status = item.Done.Status
			}
			if item.Type == responsesOutputTypeCustomToolCall {
				output.Input = payloadRaw
			} else {
				output.Arguments = payloadRaw
			}
			out = append(out, output)
		}
	}
	return out
}

func (a *ResponsesBufferedAccumulator) ensureItem(event *dto.ResponsesStreamResponse, itemType string) *responsesBufferedItem {
	if idx, ok := a.findItemIndex(event); ok {
		item := a.items[idx]
		if item.Type == "" {
			item.Type = itemType
		} else if item.Type != itemType {
			a.ambiguousOutput = true
		}
		a.applyItemMetadata(idx, item, event)
		return item
	}
	if event != nil && event.OutputIndex == nil && responseStreamEventItemID(event) == "" && a.lastUnindexedItemIdx >= 0 {
		item := a.items[a.lastUnindexedItemIdx]
		if item != nil && item.Type == itemType {
			return item
		}
	}
	item := &responsesBufferedItem{Type: itemType, ToolIndex: -1}
	idx := len(a.items)
	a.items = append(a.items, item)
	a.lastUnindexedItemIdx = idx
	a.applyItemMetadata(idx, item, event)
	return item
}

func (a *ResponsesBufferedAccumulator) applyItemMetadata(idx int, item *responsesBufferedItem, event *dto.ResponsesStreamResponse) {
	if item == nil || event == nil {
		return
	}
	if event.Type == responsesEventOutputItemDone && event.Item != nil {
		item.Done = event.Item
		if item.ToolIndex >= 0 && strings.TrimSpace(event.Item.CallId) == "" {
			// Preserve an explicitly announced ID without mutating the event.
			done := *event.Item
			done.CallId = a.tools[item.ToolIndex].CallID
			item.Done = &done
		}
	}
	if event.OutputIndex != nil {
		if *event.OutputIndex < 0 || (item.OutputIndex != nil && *item.OutputIndex != *event.OutputIndex) {
			a.ambiguousOutput = true
		}
		item.OutputIndex = event.OutputIndex
		a.outputIndexToItemIdx[*event.OutputIndex] = idx
	}
	if itemID := responseStreamEventItemID(event); itemID != "" {
		if item.ID != "" && item.ID != itemID {
			a.ambiguousOutput = true
		}
		item.ID = itemID
		a.itemIDToItemIdx[itemID] = idx
	}
}

func (a *ResponsesBufferedAccumulator) findItemIndex(event *dto.ResponsesStreamResponse) (int, bool) {
	if event == nil {
		return 0, false
	}
	if event.OutputIndex != nil {
		if idx, ok := a.outputIndexToItemIdx[*event.OutputIndex]; ok {
			return idx, true
		}
	}
	if itemID := responseStreamEventItemID(event); itemID != "" {
		idx, ok := a.itemIDToItemIdx[itemID]
		return idx, ok
	}
	return 0, false
}

func (a *ResponsesBufferedAccumulator) ensureTool(event *dto.ResponsesStreamResponse) *responsesBufferedTool {
	if idx, ok := a.findToolIndex(event); ok {
		tool := a.tools[idx]
		a.applyToolMetadata(tool, event)
		item := a.ensureItem(event, event.Item.Type)
		item.ToolIndex = idx
		return tool
	}
	tool := &responsesBufferedTool{}
	a.applyToolMetadata(tool, event)
	idx := len(a.tools)
	a.tools = append(a.tools, tool)
	item := a.ensureItem(event, event.Item.Type)
	item.ToolIndex = idx
	if event.OutputIndex != nil {
		a.outputIndexToToolIdx[*event.OutputIndex] = idx
	}
	if tool.ItemID != "" {
		a.itemIDToToolIdx[tool.ItemID] = idx
	}
	return tool
}

func (a *ResponsesBufferedAccumulator) applyToolMetadata(tool *responsesBufferedTool, event *dto.ResponsesStreamResponse) {
	if tool == nil || event == nil || event.Item == nil {
		return
	}
	if itemID := strings.TrimSpace(event.Item.ID); itemID != "" {
		tool.ItemID = itemID
	}
	if callID := strings.TrimSpace(event.Item.CallId); callID != "" {
		if tool.CallID != "" && tool.CallID != callID {
			a.ambiguousOutput = true
		}
		tool.CallID = callID
	}
	if name := strings.TrimSpace(event.Item.Name); name != "" {
		if tool.Name != "" && tool.Name != name {
			a.ambiguousOutput = true
		}
		tool.Name = name
	}
}

func (a *ResponsesBufferedAccumulator) findToolIndex(event *dto.ResponsesStreamResponse) (int, bool) {
	if event == nil {
		return 0, false
	}
	if event.OutputIndex != nil {
		if idx, ok := a.outputIndexToToolIdx[*event.OutputIndex]; ok {
			if id := responseStreamEventItemID(event); id != "" && a.tools[idx].ItemID != "" && a.tools[idx].ItemID != id {
				a.ambiguousOutput = true
			}
			return idx, true
		}
	}
	itemID := strings.TrimSpace(event.ItemID)
	if itemID == "" && event.Item != nil {
		itemID = strings.TrimSpace(event.Item.ID)
	}
	if itemID != "" {
		idx, ok := a.itemIDToToolIdx[itemID]
		return idx, ok
	}
	return 0, false
}
