package ir

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func decodeConversation(route Route, raw []byte, body *ConversationRequest) error {
	fields := map[string]any{
		"tools": &body.Tools, "instructions": &body.Instructions, "temperature": &body.Temperature,
		"max_tokens": &body.MaxTokens, "top_p": &body.TopP, "prompt": &body.Prompt,
	}
	for key, target := range fields {
		result := gjson.GetBytes(raw, wirePath(route, raw, key))
		if result.Exists() {
			if err := json.Unmarshal([]byte(result.Raw), target); err != nil {
				return fmt.Errorf("%s: %w", key, err)
			}
		}
	}
	path := wirePath(route, raw, "messages")
	input := gjson.GetBytes(raw, path)
	if input.Type == gjson.String && path == "input" {
		body.Messages = []Message{{Role: "user", Content: json.RawMessage(input.Raw)}}
		body.wireIndexes = []int{0}
		return nil
	}
	if !input.IsArray() {
		return nil
	}
	input.ForEach(func(index, item gjson.Result) bool {
		role := item.Get("role").String()
		if path == "input" && role == "" {
			return true
		}
		if path == "contents" {
			if role == "model" {
				role = "assistant"
			}
			if role == "" {
				role = "user"
			}
		}
		contentKey := contentMember(route)
		partPath := path + "." + index.String() + "." + contentKey
		message := Message{Role: role, Content: body.hookContent(partPath, item.Get(contentKey)),
			ToolCalls: json.RawMessage(item.Get("tool_calls").Raw), ToolCallID: item.Get("tool_call_id").String()}
		body.Messages = append(body.Messages, message)
		body.wireIndexes = append(body.wireIndexes, int(index.Int()))
		return true
	})
	return nil
}

func contentMember(route Route) string {
	if route.Protocol == types.RelayFormatGemini {
		return "parts"
	}
	return "content"
}

func (body *ConversationRequest) hookContent(path string, content gjson.Result) json.RawMessage {
	if !content.IsArray() {
		return json.RawMessage(content.Raw)
	}
	parts := content.Array()
	if len(parts) == 1 && textPart(parts[0]) {
		return json.RawMessage(parts[0].Get("text").Raw)
	}
	visible := make([]json.RawMessage, len(parts))
	for index, part := range parts {
		kind := part.Get("type").String()
		switch {
		case part.Get("inlineData").Exists() || part.Get("inline_data").Exists():
			kind = "inline_data"
		case part.Get("fileData").Exists() || part.Get("file_data").Exists():
			kind = "file"
		case kind == "image" || kind == "image_url" || strings.HasPrefix(kind, "input_image") || kind == "file" || kind == "document" || kind == "input_audio" || kind == "input_file":
		default:
			visible[index] = json.RawMessage(part.Raw)
			continue
		}
		ref := path + "." + strconv.Itoa(index)
		if body.mediaRefs == nil {
			body.mediaRefs = make(map[string]struct{})
		}
		body.mediaRefs[ref] = struct{}{}
		visible[index], _ = json.Marshal(MediaRef{Path: ref, Kind: kind})
	}
	encoded, _ := json.Marshal(visible)
	return encoded
}

func textPart(part gjson.Result) bool {
	switch part.Get("type").String() {
	case "", "text", "input_text", "output_text":
		return part.Get("text").Type == gjson.String && !part.Get("thought").Bool()
	}
	return false
}

// Non-message Responses items (calls, results, reasoning and compactions) keep
// their original slots. A Hook can append turns without taking ownership of
// those protocol-specific items.
func (request *Request) updateMessages(raw []byte, updated json.RawMessage) ([]byte, error) {
	var messages []Message
	if len(updated) > 0 {
		if err := json.Unmarshal(updated, &messages); err != nil {
			return nil, err
		}
	}
	path := wirePath(request.Route, raw, "messages")
	input := gjson.GetBytes(raw, path)
	if path == "input" && input.Type == gjson.String && len(messages) == 1 && messages[0].Role == "user" && gjson.ParseBytes(messages[0].Content).Type == gjson.String {
		return sjson.SetRawBytes(raw, path, messages[0].Content)
	}
	body := request.Body.(*ConversationRequest)
	var result []json.RawMessage
	next := 0
	if input.IsArray() {
		for index, item := range input.Array() {
			if next == len(body.wireIndexes) || body.wireIndexes[next] != index {
				result = append(result, json.RawMessage(item.Raw))
				continue
			}
			if next < len(messages) {
				rewritten, err := request.rewriteMessage(messages[next], item)
				if err != nil {
					return nil, err
				}
				result = append(result, rewritten)
			}
			next++
		}
	}
	for _, message := range messages[min(next, len(messages)):] {
		rewritten, err := request.rewriteMessage(message, gjson.Result{})
		if err != nil {
			return nil, err
		}
		result = append(result, rewritten)
	}
	if len(result) == 0 {
		if len(updated) == 0 {
			return sjson.DeleteBytes(raw, path)
		}
		return sjson.SetRawBytes(raw, path, []byte("[]"))
	}
	return sjson.SetBytes(raw, path, result)
}

func (request *Request) rewriteMessage(message Message, original gjson.Result) ([]byte, error) {
	fields := map[string]json.RawMessage{}
	if original.Exists() {
		if err := json.Unmarshal([]byte(original.Raw), &fields); err != nil {
			return nil, err
		}
	}
	role := message.Role
	if request.Protocol == types.RelayFormatGemini && role == "assistant" {
		role = "model"
	}
	fields["role"], _ = json.Marshal(role)
	member := contentMember(request.Route)
	if len(message.Content) > 0 {
		content, err := request.encodeContent(message.Content, original.Get(member))
		if err != nil {
			return nil, err
		}
		fields[member] = content
	} else {
		delete(fields, member)
	}
	if request.Protocol == string(types.RelayFormatOpenAI) {
		if len(message.ToolCalls) > 0 {
			fields["tool_calls"] = message.ToolCalls
		} else {
			delete(fields, "tool_calls")
		}
		if message.ToolCallID != "" {
			fields["tool_call_id"], _ = json.Marshal(message.ToolCallID)
		} else {
			delete(fields, "tool_call_id")
		}
	}
	return json.Marshal(fields)
}

func (request *Request) encodeContent(content json.RawMessage, original gjson.Result) (json.RawMessage, error) {
	value := gjson.ParseBytes(content)
	if value.Type == gjson.String {
		if parts := original.Array(); original.IsArray() && len(parts) == 1 && textPart(parts[0]) {
			return sjson.SetRawBytes([]byte(original.Raw), "0.text", content)
		}
		if request.Protocol == types.RelayFormatGemini {
			return json.Marshal([]map[string]string{{"text": value.String()}})
		}
	}
	if !value.IsArray() {
		return content, nil
	}
	var parts []json.RawMessage
	for _, part := range value.Array() {
		ref := part.Get("ref")
		if !ref.Exists() {
			parts = append(parts, json.RawMessage(part.Raw))
			continue
		}
		// Only resolve references issued by the view for this request.
		if _, ok := request.Body.(*ConversationRequest).mediaRefs[ref.String()]; !ok {
			return nil, fmt.Errorf("invalid media reference %q", ref.String())
		}
		parts = append(parts, json.RawMessage(gjson.GetBytes(request.Raw, ref.String()).Raw))
	}
	if len(parts) == 0 {
		return content, nil
	}
	return json.Marshal(parts)
}
