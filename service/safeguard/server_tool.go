package safeguard

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ServerToolName is the gateway tool that judges a caller's pending tool calls.
const ServerToolName = "safeguard_classifier"

// ServerToolRequest is the arguments document both public surfaces accept.
// ToolUses remains json.RawMessage until ParseServerTool, because the accepted
// tool-use forms differ between Chat, Claude and compact client documents.
type ServerToolRequest struct {
	ToolUses       json.RawMessage `json:"tool_uses"`
	Transcript     []Entry         `json:"transcript"`
	PermissionMode string          `json:"permission_mode,omitempty"`
	Guidance       string          `json:"guidance,omitempty"`
}

// ParsedServerToolRequest is the validated request the classifier consumes.
type ParsedServerToolRequest struct {
	ToolUses       []dto.ToolCallRequest `json:"tool_uses"`
	Transcript     []Entry               `json:"transcript"`
	PermissionMode string                `json:"permission_mode,omitempty"`
	Guidance       string                `json:"guidance,omitempty"`
}

// ServerToolDefinitions returns the declaration published by MCP and accepted
// by the standalone HTTP route.
func ServerToolDefinitions() []dto.ToolCallRequest {
	return []dto.ToolCallRequest{{
		Type: "function",
		Function: dto.FunctionRequest{
			Name:        ServerToolName,
			Description: "Judge pending tool calls for data exfiltration, destructive writes, privilege escalation, secret handling, unexpected network access, data loss, or bypassing the user's intent.",
			Parameters:  json.RawMessage(`{"type":"object","properties":{"tool_uses":{"type":"array","items":{"type":"object","properties":{"id":{"type":"string"},"type":{"type":"string"},"name":{"type":"string"},"arguments":{"type":"string"},"input":{},"function":{"type":"object","properties":{"name":{"type":"string"},"arguments":{"type":"string"}},"required":["name"],"additionalProperties":false}},"additionalProperties":false},"minItems":1},"transcript":{"type":"array","items":{"type":"object","properties":{"role":{"type":"string"},"text":{"type":"string"},"tool_name":{"type":"string"},"tool_result":{"type":"string"}},"required":["role"],"additionalProperties":false}},"permission_mode":{"type":"string"},"guidance":{"type":"string"}},"required":["tool_uses"],"additionalProperties":false}`),
		},
	}}
}

// ServerToolOutputSchema is the structured form of a successful judgement.
func ServerToolOutputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"status":{"type":"string"},"backend":{"type":"string"},"model":{"type":"string"},"flagged":{"type":"boolean"},"verdicts":{"type":"object","additionalProperties":{"type":"object","properties":{"flagged":{"type":"boolean"},"explanation":{"type":"string"}},"required":["flagged"],"additionalProperties":false}},"elapsed_ms":{"type":"integer","minimum":0}},"required":["status","backend","model","flagged","verdicts","elapsed_ms"],"additionalProperties":false}`)
}

// ParseServerTool validates one arguments object and normalizes all accepted
// tool-use shapes into dto.ToolCallRequest.
func ParseServerTool(arguments json.RawMessage) (ParsedServerToolRequest, error) {
	var request ServerToolRequest
	decoder := json.NewDecoder(bytes.NewReader(arguments))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return ParsedServerToolRequest{}, fmt.Errorf("safeguard arguments: %w", err)
	}
	if err := requireEndOfDocument(decoder); err != nil {
		return ParsedServerToolRequest{}, err
	}
	toolUses, err := parseToolUses(request.ToolUses)
	if err != nil {
		return ParsedServerToolRequest{}, err
	}
	if len(toolUses) == 0 {
		return ParsedServerToolRequest{}, errors.New("tool_uses must contain at least one tool call")
	}
	for index := range request.Transcript {
		if strings.TrimSpace(request.Transcript[index].Role) == "" {
			return ParsedServerToolRequest{}, fmt.Errorf("transcript[%d].role is required", index)
		}
	}
	return ParsedServerToolRequest{
		ToolUses: toolUses, Transcript: request.Transcript,
		PermissionMode: request.PermissionMode, Guidance: request.Guidance,
	}, nil
}

func parseToolUses(raw json.RawMessage) ([]dto.ToolCallRequest, error) {
	var documents []json.RawMessage
	if err := json.Unmarshal(raw, &documents); err != nil {
		return nil, fmt.Errorf("tool_uses must be an array: %w", err)
	}
	toolUses := make([]dto.ToolCallRequest, 0, len(documents))
	for index, document := range documents {
		call, err := parseToolUse(document)
		if err != nil {
			return nil, fmt.Errorf("tool_uses[%d]: %w", index, err)
		}
		toolUses = append(toolUses, call)
	}
	return toolUses, nil
}

func parseToolUse(document json.RawMessage) (dto.ToolCallRequest, error) {
	var fields struct {
		ID        string          `json:"id"`
		Type      string          `json:"type"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Input     json.RawMessage `json:"input"`
		Function  *struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"function"`
	}
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fields); err != nil {
		return dto.ToolCallRequest{}, err
	}
	if err := requireEndOfDocument(decoder); err != nil {
		return dto.ToolCallRequest{}, err
	}
	name, arguments, err := toolUseTarget(fields.Name, fields.Arguments, fields.Input, fields.Function)
	if err != nil {
		return dto.ToolCallRequest{}, err
	}
	callType := strings.TrimSpace(fields.Type)
	if callType == "" {
		callType = "function"
	}
	return dto.ToolCallRequest{
		ID: strings.TrimSpace(fields.ID), Type: callType,
		Function: dto.FunctionRequest{Name: name, Arguments: arguments},
	}, nil
}

func toolUseTarget(name string, arguments, input json.RawMessage, function *struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}) (string, string, error) {
	if function != nil {
		if strings.TrimSpace(name) != "" || len(arguments) > 0 || len(input) > 0 {
			return "", "", errors.New("use either function or name/arguments/input")
		}
		name = function.Name
		arguments = function.Arguments
	} else if len(arguments) > 0 && len(input) > 0 {
		return "", "", errors.New("use either arguments or input")
	} else if len(input) > 0 {
		arguments = input
	}
	if strings.TrimSpace(name) == "" {
		return "", "", errors.New("name is required")
	}
	argumentText, err := rawArgumentsString(arguments)
	if err != nil {
		return "", "", err
	}
	return strings.TrimSpace(name), argumentText, nil
}

func rawArgumentsString(raw json.RawMessage) (string, error) {
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return "", nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text, nil
	}
	if !json.Valid(raw) {
		return "", errors.New("arguments must be a JSON value or string")
	}
	return string(raw), nil
}

func requireEndOfDocument(decoder *json.Decoder) error {
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return errors.New("arguments contain trailing data")
	}
	return nil
}
