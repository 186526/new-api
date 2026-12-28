package oaichat

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
)

// HostedToolStreamStart describes a provider-hosted tool call that is already
// being executed upstream. It is intentionally separate from function calls:
// hosted calls have their own Responses lifecycle and result fields.
type HostedToolStreamStart struct {
	Type        string
	ID          string
	Name        string
	Action      []byte
	Caller      []byte
	ServerLabel string
}

// HostedToolStreamResult completes a previously started hosted tool call.
type HostedToolStreamResult struct {
	Type      string
	ID        string
	Result    []byte
	ErrorCode string
	IsError   bool
}

type chatToResponsesHostedTool struct {
	OutputIndex int
	Output      dto.ResponsesOutput
	Done        bool
}

func (s *ChatToResponsesStreamState) StartHostedTool(start HostedToolStreamStart) ([]ChatToResponsesStreamEvent, error) {
	if s == nil {
		return nil, fmt.Errorf("Chat-to-Responses stream state is required")
	}
	start.ID = strings.TrimSpace(start.ID)
	if start.ID == "" {
		return nil, fmt.Errorf("hosted-tool stream call is missing an id")
	}
	if _, exists := s.hostedByID[start.ID]; exists {
		return nil, fmt.Errorf("duplicate hosted-tool stream call id %q", start.ID)
	}
	if hostedEventPrefix(start.Type) == "" {
		return nil, fmt.Errorf("unsupported Responses hosted-tool output type %q", start.Type)
	}
	caller := strings.TrimSpace(string(start.Caller))
	if caller != "" && caller != "null" {
		return nil, fmt.Errorf("Responses %s cannot preserve Claude hosted-tool caller provenance", start.Type)
	}

	tool := &chatToResponsesHostedTool{
		Output: dto.ResponsesOutput{
			Type:   start.Type,
			ID:     start.ID,
			Status: "in_progress",
		},
	}
	switch start.Type {
	case "web_search_call":
		action, err := dto.NormalizeResponsesWebSearchAction(start.Action)
		if err != nil {
			return nil, err
		}
		tool.Output.Action = action
	case "code_interpreter_call":
		return nil, fmt.Errorf("cannot map provider code execution to Responses code_interpreter_call without a container_id")
	case "mcp_call":
		if strings.TrimSpace(start.Name) == "" || strings.TrimSpace(start.ServerLabel) == "" {
			return nil, fmt.Errorf("Responses MCP call requires name and server_label")
		}
		arguments, err := hostedJSONString(start.Action)
		if err != nil {
			return nil, fmt.Errorf("encode Responses MCP arguments: %w", err)
		}
		tool.Output.Name = start.Name
		tool.Output.ServerLabel = start.ServerLabel
		tool.Output.Arguments = arguments
	}
	outputIndex := s.nextHostedIndex(start.ID)
	tool.OutputIndex = outputIndex
	s.hostedByID[start.ID] = tool

	events := s.ensureCreated()
	addedItem := cloneHostedOutput(&tool.Output)
	if start.Type == "mcp_call" {
		addedItem.Arguments = json.RawMessage(`""`)
	}
	events = append(events,
		s.event(responsesEventOutputItemAdded, dto.ResponsesStreamResponse{
			OutputIndex: intPtr(outputIndex),
			ItemID:      start.ID,
			Item:        addedItem,
		}),
		s.event(hostedEventPrefix(start.Type)+".in_progress", dto.ResponsesStreamResponse{
			OutputIndex: intPtr(outputIndex),
			ItemID:      start.ID,
		}),
	)
	if start.Type == "web_search_call" {
		events = append(events, s.event(hostedEventPrefix(start.Type)+".searching", dto.ResponsesStreamResponse{
			OutputIndex: intPtr(outputIndex),
			ItemID:      start.ID,
		}))
	}
	if start.Type == "mcp_call" {
		arguments := dto.ResponsesArgumentsString(tool.Output.Arguments)
		events = append(events,
			s.event("response.mcp_call_arguments.delta", dto.ResponsesStreamResponse{
				OutputIndex: intPtr(outputIndex),
				ItemID:      start.ID,
				Delta:       arguments,
			}),
			s.event("response.mcp_call_arguments.done", dto.ResponsesStreamResponse{
				OutputIndex: intPtr(outputIndex),
				ItemID:      start.ID,
				Arguments:   kitutil.GetPointer(arguments),
			}),
		)
	}
	return events, nil
}

func (s *ChatToResponsesStreamState) CompleteHostedTool(result HostedToolStreamResult) ([]ChatToResponsesStreamEvent, error) {
	if s == nil {
		return nil, fmt.Errorf("Chat-to-Responses stream state is required")
	}
	result.ID = strings.TrimSpace(result.ID)
	tool := s.hostedByID[result.ID]
	if tool == nil {
		return nil, fmt.Errorf("hosted-tool result references unknown call %q", result.ID)
	}
	if tool.Done {
		return nil, fmt.Errorf("duplicate hosted-tool result for call %q", result.ID)
	}
	if result.Type != "" && result.Type != tool.Output.Type {
		return nil, fmt.Errorf("hosted-tool result type %q does not match call type %q", result.Type, tool.Output.Type)
	}

	failed := result.IsError || strings.TrimSpace(result.ErrorCode) != ""
	tool.Output.Status = "completed"
	switch tool.Output.Type {
	case "web_search_call":
		// Responses exposes only the action and lifecycle status on a
		// web_search_call. Claude's opaque result payload cannot be emitted
		// as a top-level `results` field.
	case "code_interpreter_call":
		return nil, fmt.Errorf("Responses code_interpreter_call is not supported without a container_id")
	case "mcp_call":
		output, err := hostedResultString(result.Result)
		if err != nil {
			return nil, fmt.Errorf("encode Responses MCP output: %w", err)
		}
		tool.Output.Output = output
	}
	if failed {
		tool.Output.Status = "failed"
		errorValue := result.ErrorCode
		if errorValue == "" {
			errorValue = "hosted tool execution failed"
		}
		if tool.Output.Type == "mcp_call" {
			encoded, err := kitutil.Marshal(errorValue)
			if err != nil {
				return nil, fmt.Errorf("marshal hosted-tool error: %w", err)
			}
			tool.Output.ItemError = encoded
			tool.Output.Output = nil
		}
	}
	tool.Done = true

	events := make([]ChatToResponsesStreamEvent, 0, 2)
	if eventType := hostedTerminalEvent(tool.Output.Type, failed); eventType != "" {
		events = append(events, s.event(eventType, dto.ResponsesStreamResponse{
			OutputIndex: intPtr(tool.OutputIndex),
			ItemID:      result.ID,
		}))
	}
	events = append(events, s.event(responsesEventOutputItemDone, dto.ResponsesStreamResponse{
		OutputIndex: intPtr(tool.OutputIndex),
		ItemID:      result.ID,
		Item:        cloneHostedOutput(&tool.Output),
	}))
	return events, nil
}

func hostedEventPrefix(outputType string) string {
	switch outputType {
	case "web_search_call":
		return "response.web_search_call"
	case "mcp_call":
		return "response.mcp_call"
	default:
		return ""
	}
}

func hostedTerminalEvent(outputType string, failed bool) string {
	prefix := hostedEventPrefix(outputType)
	if prefix == "" {
		return ""
	}
	if !failed {
		return prefix + ".completed"
	}
	// OpenAI currently defines a dedicated failed lifecycle event for MCP.
	// Web search and code interpreter surface failure on output_item.done.
	if outputType == "mcp_call" {
		return prefix + ".failed"
	}
	return ""
}

func hostedJSONString(value []byte) (json.RawMessage, error) {
	if len(value) == 0 {
		return json.RawMessage(`""`), nil
	}
	if !kitutil.Valid(value) {
		return nil, fmt.Errorf("invalid JSON payload")
	}
	encoded, err := kitutil.Marshal(string(value))
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func hostedResultString(value []byte) (json.RawMessage, error) {
	if len(value) == 0 {
		return json.RawMessage(`""`), nil
	}
	if !kitutil.Valid(value) {
		return nil, fmt.Errorf("invalid JSON payload")
	}
	if kitutil.GetJsonType(value) == "string" {
		return append(json.RawMessage(nil), value...), nil
	}
	return hostedJSONString(value)
}

func cloneHostedOutput(output *dto.ResponsesOutput) *dto.ResponsesOutput {
	if output == nil {
		return nil
	}
	clone := *output
	clone.Action = append([]byte(nil), output.Action...)
	clone.Arguments = append([]byte(nil), output.Arguments...)
	clone.Code = append([]byte(nil), output.Code...)
	clone.Results = append([]byte(nil), output.Results...)
	clone.Outputs = append([]byte(nil), output.Outputs...)
	clone.Output = append([]byte(nil), output.Output...)
	clone.ItemError = append([]byte(nil), output.ItemError...)
	clone.Caller = append([]byte(nil), output.Caller...)
	return &clone
}
