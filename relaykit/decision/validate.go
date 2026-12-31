package decision

import (
	"errors"
	"strings"

	"github.com/tidwall/gjson"
)

func validateInput(protocol string, input gjson.Result) error {
	if len(input.Array()) == 0 {
		return errors.New("empty decision input")
	}
	calls := map[string]string{}
	for _, item := range input.Array() {
		if !item.IsObject() || duplicateKeys(item) {
			return errors.New("invalid input item")
		}
		if protocol == Gemini {
			if err := checkGeminiItem(item); err != nil {
				return err
			}
			continue
		}
		kind := item.Get("type").Str
		id := item.Get("call_id").Str
		switch kind {
		case "", "message":
			if err := checkMessage(item); err != nil {
				return err
			}
		case "function_call", "custom_tool_call":
			if id == "" || calls[id] != "" || item.Get("name").Str == "" {
				return errors.New("invalid or duplicate decision call")
			}
			calls[id] = kind
		case "function_call_output", "custom_tool_call_output":
			output := item.Get("output")
			if id == "" || calls[id] != strings.TrimSuffix(kind, "_output") || output.Type != gjson.String && !output.IsArray() {
				return errors.New("invalid or unmatched decision tool output")
			}
			calls[id] = "answered"
		default:
			return errors.New("unknown decision input item")
		}
	}
	return nil
}

func checkGeminiItem(item gjson.Result) error {
	switch item.Get("type").Str {
	case "text":
		if item.Get("text").Type != gjson.String {
			return errors.New("missing text content")
		}
	case "image", "audio", "video", "document":
		data, uri, source := item.Get("data").Str, item.Get("uri").Str, item.Get("url").Str
		if data == "" && uri == "" && source == "" || data != "" && (uri != "" || source != "") || uri != "" && source != "" {
			return errors.New("invalid Gemini media")
		}
		if mime := item.Get("mime_type").Str; mime == "" {
			return errors.New("missing Gemini media type")
		}
	default:
		return errors.New("invalid Gemini content type")
	}
	return nil
}

func checkMessage(item gjson.Result) error {
	role := item.Get("role").Str
	switch role {
	case "developer", "user", "system", "assistant":
	default:
		return errors.New("unknown decision message role")
	}
	content := item.Get("content")
	if content.Type == gjson.String {
		return nil
	}
	if !content.IsArray() || len(content.Array()) == 0 {
		return errors.New("invalid message content")
	}
	for _, block := range content.Array() {
		switch block.Get("type").Str {
		case "input_text", "output_text":
			if block.Get("text").Type != gjson.String {
				return errors.New("missing message text")
			}
		case "input_json":
			if role != "user" || !block.Get("data").IsObject() && !block.Get("data").IsArray() {
				return errors.New("invalid message JSON")
			}
		case "input_image":
			if role != "user" || block.Get("image_url").Str == "" {
				return errors.New("invalid message image")
			}
		case "refusal":
			if role != "assistant" {
				return errors.New("invalid refusal message")
			}
		default:
			return errors.New("unknown message part")
		}
	}
	return nil
}
