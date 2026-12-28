package oaichat

import (
	"fmt"
	"sort"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
)

func (s *ChatToResponsesStreamState) appendToolCallDelta(toolCall dto.ToolCallResponse) ([]ChatToResponsesStreamEvent, error) {
	chatIndex := 0
	if toolCall.Index != nil {
		chatIndex = *toolCall.Index
	}
	incomingID := strings.TrimSpace(toolCall.ID)
	tool := s.toolsByIndex[chatIndex]
	events := make([]ChatToResponsesStreamEvent, 0, 2)
	if tool == nil {
		tool = &chatToResponsesStreamTool{
			ChatIndex: chatIndex,
			CallID:    incomingID,
			Name:      strings.TrimSpace(toolCall.Function.Name),
		}
		tool.ItemID = incomingID
		if tool.ItemID == "" {
			tool.ItemID = fmt.Sprintf("%s_call_%d", s.ID, chatIndex)
		}
		s.toolsByIndex[chatIndex] = tool
	}
	if tool.Done {
		return nil, fmt.Errorf("tool-call stream index %d received data after completion", chatIndex)
	}
	if incomingID != "" {
		if tool.CallID != "" && tool.CallID != incomingID {
			return nil, fmt.Errorf("tool-call stream index %d changed id from %q to %q", chatIndex, tool.CallID, incomingID)
		}
		tool.CallID = incomingID
		if !tool.Announced {
			tool.ItemID = incomingID
		}
	}
	incomingName := strings.TrimSpace(toolCall.Function.Name)
	if incomingName != "" {
		if tool.Name != "" && tool.Name != incomingName {
			return nil, fmt.Errorf("tool-call stream index %d changed name from %q to %q", chatIndex, tool.Name, incomingName)
		}
		tool.Name = incomingName
	}
	delta := toolCall.Function.Arguments
	tool.Arguments.WriteString(delta)
	// A nameless call is invalid Responses output, so hold it back until a
	// valid name arrives. Announcement also determines whether it is custom.
	if !tool.Announced && tool.Name != "" {
		events = append(events, s.announceTool(tool))
		delta = tool.Arguments.String()
	}
	if tool.Announced {
		// Announced calls reach the client; custom tool input at completion.
		s.usageText.WriteString(delta)
	}
	// Custom tool input is unwrapped from the complete arguments at the end.
	if tool.Announced && !tool.Custom && delta != "" {
		events = append(events, s.event(responsesEventFunctionArgsDelta, dto.ResponsesStreamResponse{
			Type:        responsesEventFunctionArgsDelta,
			OutputIndex: intPtr(tool.OutputIndex),
			ItemID:      tool.ItemID,
			Delta:       delta,
		}))
	}
	return events, nil
}

// announceTool also allocates the output index, so a held tool never ends up
// behind items that were added to the stream before it.
func (s *ChatToResponsesStreamState) announceTool(tool *chatToResponsesStreamTool) ChatToResponsesStreamEvent {
	tool.Announced = true
	tool.OutputIndex = s.nextIndex(chatToResponsesOutputRef{Kind: "tool", ToolIndex: tool.ChatIndex})
	tool.Custom = s.Tools.IsCustomTool(tool.Name)
	namespace, name := s.Tools.ResponsesToolName(tool.Name)
	item := &dto.ResponsesOutput{
		Type:      responsesOutputTypeFunctionCall,
		ID:        tool.ItemID,
		Status:    "in_progress",
		CallId:    tool.callID(),
		Name:      name,
		Namespace: namespace,
		Arguments: []byte(`""`),
	}
	if tool.Custom {
		item.Type = responsesOutputTypeCustomToolCall
		item.Arguments = nil
		item.Input = []byte(`""`)
	}
	return s.event(responsesEventOutputItemAdded, dto.ResponsesStreamResponse{
		Type:        responsesEventOutputItemAdded,
		OutputIndex: intPtr(tool.OutputIndex),
		ItemID:      tool.ItemID,
		Item:        item,
	})
}

func (s *ChatToResponsesStreamState) sortedTools() []*chatToResponsesStreamTool {
	indexes := make([]int, 0, len(s.toolsByIndex))
	for index := range s.toolsByIndex {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)
	tools := make([]*chatToResponsesStreamTool, 0, len(indexes))
	for _, index := range indexes {
		tools = append(tools, s.toolsByIndex[index])
	}
	return tools
}

func (s *ChatToResponsesStreamState) toolOutput(tool *chatToResponsesStreamTool, status string) *dto.ResponsesOutput {
	namespace, name := s.Tools.ResponsesToolName(tool.Name)
	if tool.Custom {
		return &dto.ResponsesOutput{
			Type:      responsesOutputTypeCustomToolCall,
			ID:        tool.ItemID,
			Status:    status,
			CallId:    tool.callID(),
			Name:      name,
			Namespace: namespace,
			Input:     chatArgumentsRawMessage(customToolInputFromArguments(tool.Arguments.String())),
		}
	}
	return &dto.ResponsesOutput{
		Type:      responsesOutputTypeFunctionCall,
		ID:        tool.ItemID,
		Status:    status,
		CallId:    tool.callID(),
		Name:      name,
		Namespace: namespace,
		Arguments: chatArgumentsRawMessage(tool.Arguments.String()),
	}
}

func (t *chatToResponsesStreamTool) callID() string {
	if t == nil {
		return ""
	}
	if t.CallID == "" {
		return t.ItemID
	}
	return t.CallID
}
