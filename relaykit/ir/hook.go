package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/186526/new-api/relaykit/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func newBody(family Family) (RequestBody, error) {
	switch family {
	case Conversation:
		return &ConversationRequest{}, nil
	case Image:
		return &ImageRequest{}, nil
	case Audio:
		return &AudioRequest{}, nil
	case Embedding:
		return &EmbeddingRequest{}, nil
	case Rerank:
		return &RerankRequest{}, nil
	case Moderation:
		return &ModerationRequest{}, nil
	case Realtime:
		return &RealtimeRequest{}, nil
	case Task:
		return &TaskRequest{}, nil
	case Decision:
		return &DecisionRequest{}, nil
	case Tool:
		return &ToolRequest{}, nil
	default:
		return nil, fmt.Errorf("unknown request family %q", family)
	}
}

func DecodeRequest(route Route, raw []byte) (*Request, error) {
	body, err := newBody(route.Family)
	if err != nil {
		return nil, err
	}
	request := &Request{Route: route, Raw: raw, Body: body}
	if len(raw) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return request, nil
	}
	if !json.Valid(raw) || bytes.TrimSpace(raw)[0] != '{' {
		return nil, fmt.Errorf("expected a JSON object for %s", route.Protocol)
	}
	if err := json.Unmarshal(raw, request); err != nil {
		return nil, err
	}
	// Route metadata belongs to the host, even if the payload contains fields
	// named "operation" or "protocol".
	request.Route = route
	if conversation, ok := body.(*ConversationRequest); ok {
		if err := decodeConversation(route, raw, conversation); err != nil {
			return nil, err
		}
	} else if route.Family == Decision {
		masked, _, err := DecisionHookBody(raw)
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(masked, body); err != nil {
			return nil, err
		}
	} else if err := json.Unmarshal(raw, body); err != nil {
		return nil, err
	}
	switch input := body.(type) {
	case *ToolRequest:
		if route.Protocol == types.RelayFormatMoonshotService {
			input.Query = json.RawMessage(gjson.GetBytes(raw, "text_query").Raw)
		}
	case *EmbeddingRequest:
		if route.Protocol == types.RelayFormatGemini {
			input.Input = json.RawMessage(gjson.GetBytes(raw, wirePath(route, raw, "input")).Raw)
		}
	}
	return request, nil
}

// Encode applies changed typed fields on the original wire document. Without
// a decoded body the caller is requesting an exact pass-through.
func (request *Request) Encode() (json.RawMessage, error) {
	if request.Body == nil {
		return request.Raw, nil
	}
	view, err := request.HookView()
	if err != nil {
		return nil, err
	}
	return ApplyHookView(request.Route, request.Raw, view)
}

func HookView(route Route, raw []byte) (json.RawMessage, error) {
	request, err := DecodeRequest(route, raw)
	if err != nil {
		return nil, err
	}
	return request.HookView()
}

func (request *Request) HookView() (json.RawMessage, error) {
	header, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(request.Body)
	if err != nil {
		return nil, err
	}
	if len(body) == 2 {
		return header, nil
	}
	header[len(header)-1] = ','
	return append(header, body[1:]...), nil
}

func ApplyHookView(route Route, raw []byte, view json.RawMessage) ([]byte, error) {
	request, err := DecodeRequest(route, raw)
	if err != nil {
		return nil, err
	}
	original, err := request.HookView()
	if err != nil || bytes.Equal(original, view) {
		return raw, err
	}
	var before, after map[string]json.RawMessage
	if err = json.Unmarshal(original, &before); err != nil {
		return nil, err
	}
	if err = json.Unmarshal(view, &after); err != nil {
		return nil, err
	}
	for _, field := range []string{"family", "protocol", "operation"} {
		if !equalValue(before[field], after[field]) {
			return nil, fmt.Errorf("Hook cannot change %s", field)
		}
		delete(before, field)
		delete(after, field)
	}
	for key := range before {
		if _, ok := after[key]; !ok {
			after[key] = nil
		}
	}
	result := raw
	var media *DecisionMedia
	if route.Family == Decision {
		result, media, err = DecisionHookBody(raw)
		if err != nil {
			return nil, err
		}
	}
	for key, value := range after {
		if equalValue(value, before[key]) {
			continue
		}
		if !request.editable(key) {
			return nil, fmt.Errorf("unsupported Hook field %q for %s", key, route.Family)
		}
		if key == "model" && (route.Protocol == types.RelayFormatGemini || (route.Family == Tool && len(before[key]) == 0)) {
			continue
		}
		if key == "messages" {
			result, err = request.updateMessages(result, value)
		} else {
			path := wirePath(route, raw, key)
			if len(value) == 0 {
				result, err = sjson.DeleteBytes(result, path)
			} else {
				result, err = sjson.SetRawBytes(result, path, value)
			}
		}
		if err != nil {
			return nil, err
		}
	}
	if media != nil {
		return media.Restore(result)
	}
	return result, nil
}

func equalValue(first, second json.RawMessage) bool {
	if bytes.Equal(first, second) {
		return true
	}
	if len(first) == 0 || len(second) == 0 {
		return false
	}
	var left, right any
	return json.Unmarshal(first, &left) == nil && json.Unmarshal(second, &right) == nil && reflect.DeepEqual(left, right)
}

func (request *Request) editable(name string) bool {
	if name == "model" || name == "stream" {
		return true
	}
	fields := reflect.TypeOf(request.Body).Elem()
	for index := range fields.NumField() {
		field := fields.Field(index)
		tag, _, _ := strings.Cut(field.Tag.Get("json"), ",")
		if field.IsExported() && tag != "" && tag != "-" && tag == name {
			return true
		}
	}
	return false
}

func wirePath(route Route, raw []byte, key string) string {
	switch route.Protocol {
	case types.RelayFormatOpenAIResponses, types.RelayFormatOpenAIResponsesCompaction:
		switch key {
		case "messages":
			return "input"
		case "max_tokens":
			return "max_output_tokens"
		}
	case types.RelayFormatClaude:
		if key == "instructions" {
			return "system"
		}
	case types.RelayFormatGemini:
		if key == "messages" {
			return "contents"
		}
		if key == "instructions" {
			if gjson.GetBytes(raw, "system_instruction").Exists() {
				return "system_instruction.parts"
			}
			return "systemInstruction.parts"
		}
		if route.Family == Embedding && key == "input" {
			if gjson.GetBytes(raw, "requests").Exists() {
				return "requests"
			}
			return "content"
		}
		if key == "max_tokens" || key == "temperature" || key == "top_p" {
			if gjson.GetBytes(raw, "generation_config").Exists() {
				if key == "max_tokens" {
					key = "max_output_tokens"
				}
				return "generation_config." + key
			}
			if key == "max_tokens" {
				key = "maxOutputTokens"
			}
			if key == "top_p" {
				key = "topP"
			}
			return "generationConfig." + key
		}
	case string(types.RelayFormatOpenAI):
		if key == "max_tokens" && gjson.GetBytes(raw, "max_completion_tokens").Exists() {
			return "max_completion_tokens"
		}
	case types.RelayFormatMoonshotService:
		if key == "query" {
			return "text_query"
		}
	}
	return key
}
