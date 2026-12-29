package dubias

import (
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"unicode"
)

type Request struct {
	Path     string
	Body     []byte
	Expected int
}

func (opts Options) Valid() bool {
	if len(opts.Model) == 0 || len(opts.Model) > 256 || strings.IndexFunc(opts.Model, func(char rune) bool { return unicode.IsSpace(char) || unicode.IsControl(char) }) >= 0 {
		return false
	}
	if opts.Budget != nil && (opts.Protocol != "gemini" || opts.Reasoning != "" || *opts.Budget < -1 || *opts.Budget > 24576) {
		return false
	}
	switch opts.Protocol {
	case "chat", "responses":
		return slices.Contains([]string{"", "none", "minimal", "low", "medium", "high", "xhigh"}, opts.Reasoning) && slices.Contains([]string{"", "flex", "priority"}, opts.Tier)
	case "messages":
		return slices.Contains([]string{"", "low", "medium", "high", "max"}, opts.Reasoning) && slices.Contains([]string{"", "fast", "ultrafast"}, opts.Tier)
	case "gemini":
		return slices.Contains([]string{"", "minimal", "low", "medium", "high"}, opts.Reasoning) && opts.Tier == ""
	}
	return false
}

type object = map[string]any

func (opts Options) Build(text string, expected int, image []byte) (Request, error) {
	if expected == 0 && opts.Protocol == "messages" {
		opts.Reasoning = ""
		opts.Budget = nil
	}
	var encoded string
	if len(image) > 0 {
		encoded = base64.StdEncoding.EncodeToString(image)
		text = "Read the image and follow its instructions. Output only the requested numbers."
	}
	content := messageContent(opts.Protocol, text, encoded)
	messages := []object{{"role": "user", "content": content}}
	body := object{"model": opts.Model, "stream": false}
	path := "/pg/chat/completions"
	switch opts.Protocol {
	case "chat":
		body["messages"] = messages
		if opts.Reasoning != "" {
			body["reasoning_effort"] = opts.Reasoning
		}
	case "responses":
		path = "/pg/responses"
		body["input"] = messages
		body["store"] = false
		if opts.Reasoning != "" {
			body["reasoning"] = object{"effort": opts.Reasoning}
		}
	case "messages":
		path = "/pg/messages"
		body["messages"] = messages
		body["max_tokens"] = 8192
		if expected == 0 {
			body["max_tokens"] = 16
		}
		if opts.Reasoning != "" {
			body["thinking"] = object{"type": "adaptive"}
			body["output_config"] = object{"effort": opts.Reasoning}
		}
		if opts.Tier != "" {
			body["speed"] = opts.Tier
		}
	case "gemini":
		path = "/pg/v1beta/models/" + opts.Model + ":generateContent"
		body = opts.geminiBody(text, encoded)
	}
	if opts.Tier != "" && opts.Protocol != "messages" {
		body["service_tier"] = opts.Tier
	}
	data, err := json.Marshal(body)
	return Request{Path: path, Body: data, Expected: expected}, err
}

func messageContent(protocol, text, encoded string) any {
	if encoded == "" {
		return text
	}
	url := "data:image/png;base64," + encoded
	switch protocol {
	case "messages":
		return []object{{"type": "text", "text": text}, {"type": "image", "source": object{"type": "base64", "media_type": "image/png", "data": encoded}}}
	case "responses":
		return []object{{"type": "input_text", "text": text}, {"type": "input_image", "image_url": url}}
	default:
		return []object{{"type": "text", "text": text}, {"type": "image_url", "image_url": object{"url": url}}}
	}
}

func (opts Options) geminiBody(text, encoded string) object {
	parts := []object{{"text": text}}
	if encoded != "" {
		parts = append(parts, object{"inlineData": object{"mimeType": "image/png", "data": encoded}})
	}
	body := object{"contents": []object{{"role": "user", "parts": parts}}}
	thinking := object{}
	if opts.Budget != nil {
		thinking["thinkingBudget"] = *opts.Budget
	}
	if opts.Reasoning != "" {
		thinking["thinkingLevel"] = strings.ToUpper(opts.Reasoning)
	}
	if len(thinking) > 0 {
		body["generationConfig"] = object{"thinkingConfig": thinking}
	}
	return body
}
