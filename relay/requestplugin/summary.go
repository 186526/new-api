package requestplugin

import (
	"strings"
	"unicode/utf8"

	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/tidwall/gjson"
)

// Summary reads only protocol content fields. Tool arguments, schemas and
// inline media do not contribute to the text length.
func Summary(body []byte) *pluginkit.TransformSummary {
	request := gjson.ParseBytes(body)
	summary := &pluginkit.TransformSummary{
		ToolCount:       relaycommon.ToolDeclarationCount(request.Get("tools")),
		ReasoningEffort: requestedEffort(request),
	}
	messages, field := request.Get("messages"), "content"
	if !messages.Exists() {
		if contents := request.Get("contents"); contents.Exists() {
			messages, field = contents, "parts"
		} else {
			messages = request.Get("input")
		}
	}
	if messages.Type == gjson.String {
		summary.MessageCount = 1
		summary.LastUserTextLength = utf8.RuneCountInString(messages.Str)
		summary.TotalTextLength = summary.LastUserTextLength
	} else if messages.IsArray() {
		messages.ForEach(func(_, message gjson.Result) bool {
			summary.MessageCount++
			content := message.Get(field)
			if strings.HasSuffix(message.Get("type").Str, "_call_output") {
				content = message.Get("output")
			}
			length := contentLength(summary, content, 0)
			summary.TotalTextLength += length
			if message.Get("role").Str == "user" || message.Get("role").Str == "" && message.Get("type").Str == "message" {
				summary.LastUserTextLength = length
			}
			return true
		})
	}
	for _, path := range []string{"system", "instructions", "systemInstruction.parts", "system_instruction.parts"} {
		summary.TotalTextLength += contentLength(summary, request.Get(path), 0)
	}
	return summary
}

func requestedEffort(request gjson.Result) string {
	for _, path := range []string{"reasoning_effort", "reasoning.effort", "output_config.effort", "thinking.type", "generationConfig.thinkingConfig.thinkingLevel", "generationConfig.thinkingConfig.thinkingBudget", "generation_config.thinking_config.thinking_level", "generation_config.thinking_config.thinking_budget"} {
		if raw := request.Get(path).String(); raw != "" {
			return strings.ToLower(raw)
		}
	}
	return ""
}

func contentLength(summary *pluginkit.TransformSummary, content gjson.Result, depth int) int {
	if content.Type == gjson.String {
		return utf8.RuneCountInString(content.Str)
	}
	if !content.IsArray() || depth > 8 {
		return 0
	}
	length := 0
	content.ForEach(func(_, part gjson.Result) bool {
		switch part.Get("type").Str {
		case "image", "image_url", "input_image":
			summary.HasImages = true
		case "tool_result":
			length += contentLength(summary, part.Get("content"), depth+1)
		}
		length += utf8.RuneCountInString(part.Get("text").Str)
		for _, path := range []string{"inlineData.mimeType", "inline_data.mime_type", "fileData.mimeType", "file_data.mime_type"} {
			if strings.HasPrefix(strings.ToLower(part.Get(path).Str), "image/") {
				summary.HasImages = true
			}
		}
		for _, path := range []string{"functionResponse.parts", "function_response.parts"} {
			length += contentLength(summary, part.Get(path), depth+1)
		}
		return true
	})
	return length
}
