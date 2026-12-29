package dubias

import (
	"github.com/tidwall/gjson"
	"strings"
)

func Answer(protocol string, raw []byte) string {
	if !gjson.ValidBytes(raw) {
		return ""
	}
	response := gjson.ParseBytes(raw)
	var answer strings.Builder
	switch protocol {
	case "chat":
		if response.Get("choices.0.finish_reason").Str != "stop" {
			return ""
		}
		answer.WriteString(response.Get("choices.0.message.content").Str)
	case "responses":
		if response.Get("status").Str != "completed" {
			return ""
		}
		for _, item := range response.Get("output").Array() {
			if item.Get("type").Str != "message" || item.Get("role").Str != "assistant" || item.Get("status").Str == "incomplete" {
				continue
			}
			for _, part := range item.Get("content").Array() {
				if part.Get("type").Str == "output_text" {
					answer.WriteString(part.Get("text").Str)
				}
			}
		}
	case "messages":
		if response.Get("stop_reason").Str != "end_turn" && response.Get("stop_reason").Str != "stop_sequence" {
			return ""
		}
		for _, part := range response.Get("content").Array() {
			if part.Get("type").Str == "text" {
				answer.WriteString(part.Get("text").Str)
			}
		}
	case "gemini":
		if response.Get("candidates.0.finishReason").Str != "STOP" {
			return ""
		}
		for _, part := range response.Get("candidates.0.content.parts").Array() {
			if !part.Get("thought").Bool() {
				answer.WriteString(part.Get("text").Str)
			}
		}
	}
	if answer.Len() > 16<<10 {
		return ""
	}
	return strings.TrimSpace(answer.String())
}
