package oairesponses

import (
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
)

func (s *ResponsesToChatStreamState) toolItem(event *dto.ResponsesStreamResponse) []dto.ChatCompletionsStreamResponse {
	if event.Type == responsesEventOutputItemDone && event.Item.Status != "" && event.Item.Status != "completed" {
		s.invalidTool = true
		return nil
	}
	tool := s.ensureToolForEvent(event)
	if tool == nil {
		return nil
	}
	tool.input = s.bind(tool.input, event)
	if tool.input == nil || (event.Type == responsesEventOutputItemDone && !tool.input.complete()) {
		s.invalidTool = true
		return nil
	}
	return s.toolDelta(tool)
}

func (s *ResponsesToChatStreamState) toolArguments(event *dto.ResponsesStreamResponse) []dto.ChatCompletionsStreamResponse {
	tool := s.findToolForEvent(event)
	if s.invalidTool {
		return nil
	}
	var input *toolInput
	if tool != nil {
		input = tool.input
	}
	if !s.arguments(input, event) {
		s.invalidTool = true
		return nil
	}
	return s.toolDelta(tool)
}

func (s *ResponsesToChatStreamState) ensureToolForEvent(event *dto.ResponsesStreamResponse) *responsesStreamTool {
	if event == nil || event.Item == nil {
		return nil
	}
	key := s.keyForEvent(event)
	if key == "" {
		key = fallbackToolKey(event.Item.ID, event.Item.CallId, event.OutputIndex)
	}
	if key == "" {
		return nil
	}

	if s.toolByKey == nil {
		s.toolByKey = make(map[string]*responsesStreamTool)
		s.outputIndexToKey = make(map[int]string)
		s.itemIDToKey = make(map[string]string)
		s.callIDToKey = make(map[string]string)
	}
	tool := s.toolByKey[key]
	if tool == nil {
		if itemID := responseStreamEventItemID(event); itemID != "" {
			if existingKey := s.itemIDToKey[itemID]; existingKey != "" {
				tool = s.toolByKey[existingKey]
			}
		}
		if tool == nil {
			if callID := strings.TrimSpace(event.Item.CallId); callID != "" {
				if existingKey := s.callIDToKey[callID]; existingKey != "" {
					tool = s.toolByKey[existingKey]
				}
			}
		}
		if tool != nil {
			s.toolByKey[key] = tool
		}
	}
	if tool == nil {
		tool = &responsesStreamTool{Index: s.nextToolIndex}
		s.nextToolIndex++
		s.toolByKey[key] = tool
	}

	if event.OutputIndex != nil {
		s.outputIndexToKey[*event.OutputIndex] = key
	}
	if itemID := responseStreamEventItemID(event); itemID != "" {
		if tool.ItemID != "" && tool.ItemID != itemID {
			s.invalidTool = true
			return nil
		}
		tool.ItemID = itemID
		s.itemIDToKey[itemID] = key
	}
	if callID := strings.TrimSpace(event.Item.CallId); callID != "" {
		if tool.CallID != "" && tool.CallID != callID {
			s.invalidTool = true
			return nil
		}
		tool.CallID = callID
		s.callIDToKey[callID] = key
	}
	if name := strings.TrimSpace(event.Item.Name); name != "" {
		if tool.Name != "" && tool.Name != name {
			s.invalidTool = true
			return nil
		}
		tool.Name = name
	}
	return tool
}

func (s *ResponsesToChatStreamState) findToolForEvent(event *dto.ResponsesStreamResponse) *responsesStreamTool {
	if event == nil {
		return nil
	}
	if event.OutputIndex != nil {
		if key := s.outputIndexToKey[*event.OutputIndex]; key != "" {
			tool := s.toolByKey[key]
			id := responseStreamEventItemID(event)
			bound := s.toolByKey[s.itemIDToKey[id]]
			if id != "" && ((tool.ItemID != "" && tool.ItemID != id) || (bound != nil && bound != tool)) {
				s.invalidTool = true
				return nil
			}
			return tool
		}
	}
	if itemID := strings.TrimSpace(event.ItemID); itemID != "" {
		if key := s.itemIDToKey[itemID]; key != "" {
			return s.toolByKey[key]
		}
	}
	if event.Item != nil {
		if key := s.keyForEvent(event); key != "" {
			return s.toolByKey[key]
		}
	}
	return nil
}

func (s *ResponsesToChatStreamState) toolDelta(tool *responsesStreamTool) []dto.ChatCompletionsStreamResponse {
	if tool == nil || s.invalidTool || tool.Name == "" {
		return nil
	}

	argsDelta := tool.input.data.String()[tool.ArgsSentAt:]
	if tool.sentID != "" && argsDelta == "" {
		return nil
	}

	callID := tool.sentID
	if callID == "" {
		callID = responsesToolCallID(tool.CallID, tool.ItemID)
		if callID == "" {
			return nil
		}
	}
	chunks := s.ensureStart()
	responseTool := dto.ToolCallResponse{
		ID:   callID,
		Type: "function",
		Function: dto.FunctionResponse{
			Arguments: argsDelta,
		},
	}
	responseTool.SetIndex(tool.Index)
	if tool.sentID == "" {
		responseTool.Function.Name = tool.Name
		tool.sentID = callID
	}
	if argsDelta != "" {
		tool.ArgsSentAt += len(argsDelta)
		s.usageText.WriteString(argsDelta)
	}
	if responseTool.Function.Name != "" {
		s.usageText.WriteString(responseTool.Function.Name)
	}

	chunks = append(chunks, s.makeChunk(dto.ChatCompletionsStreamResponseChoiceDelta{
		ToolCalls: []dto.ToolCallResponse{responseTool},
	}, nil))
	s.sawToolCall = true
	return chunks
}

func (s *ResponsesToChatStreamState) hasInvalidTool() bool {
	// Unidentified argument fragments cannot create a callable tool.
	for _, tool := range s.toolByKey {
		if tool.sentID != "" && !tool.input.complete() {
			return true
		}
	}
	return s.invalidTool
}

func (s *ResponsesToChatStreamState) keyForEvent(event *dto.ResponsesStreamResponse) string {
	if event == nil {
		return ""
	}
	if event.OutputIndex != nil {
		return fmt.Sprintf("output:%d", *event.OutputIndex)
	}
	if event.Item != nil {
		if itemID := strings.TrimSpace(event.Item.ID); itemID != "" {
			return "item:" + itemID
		}
		if callID := strings.TrimSpace(event.Item.CallId); callID != "" {
			return "call:" + callID
		}
	}
	if itemID := strings.TrimSpace(event.ItemID); itemID != "" {
		return "item:" + itemID
	}
	return ""
}

func (s *ResponsesToChatStreamState) releaseTracking() {
	s.toolByKey = nil
	s.outputIndexToKey = nil
	s.itemIDToKey = nil
	s.callIDToKey = nil
	s.toolInputBuffer = toolInputBuffer{}
	s.messages = messageProgress{}
}
