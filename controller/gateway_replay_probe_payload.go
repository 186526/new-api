package controller

import (
	"encoding/json"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Probe.Session is scoped to one run, session and channel. Warm-up and
// measured turns must render an identical prefix, including synthetic IDs.
func probePayload(converted []byte, session string, result *replay.Result, channelTypes ...int) ([]byte, string) {
	safe, err := replay.Sanitize(converted)
	if err != nil {
		return nil, ""
	}
	root := gjson.ParseBytes(safe)
	key := "shadow-" + common.GenerateHMAC("probe:" + session)[:32]
	history := probeTranscript{protocol: result.Protocol}
	declarations := history.declarations(root)
	payload := gin.H{"model": result.Model, "stream": true}
	path := "/v1/chat/completions"
	switch result.Protocol {
	case types.RelayFormatClaude:
		path = "/v1/messages"
		payload["max_tokens"] = shadowOutputLimit
		history.claude(payload, root, key)
	case types.RelayFormatGemini:
		path = "/v1beta/models/" + url.PathEscape(result.Model) + ":streamGenerateContent?alt=sse"
		payload = history.gemini(root, key)
	case types.RelayFormatOpenAIResponses:
		path = "/v1/responses"
		payload = history.responses(root, key)
		payload["model"] = result.Model
	case string(types.RelayFormatOpenAI):
		channelType := constant.ChannelTypeOpenAI
		if len(channelTypes) > 0 {
			channelType = channelTypes[0]
		}
		payload = history.chatPayload(root, key, result.Model, channelType)
	default:
		return nil, ""
	}
	if len(declarations) > 0 {
		payload["tools"] = declarations
	}
	body, err := json.Marshal(payload)
	if err != nil || len(body) > 32<<10 || gjson.GetBytes(body, "messages.#").Int()+gjson.GetBytes(body, "contents.#").Int()+gjson.GetBytes(body, "input.#").Int() == 0 {
		return nil, ""
	}
	return body, path
}

func (history *probeTranscript) chatPayload(root gjson.Result, key, model string, channelType int) gin.H {
	mistral := channelType == constant.ChannelTypeMistral
	payload := gin.H{"model": model, "stream": true, "n": 1, "messages": history.chat(root, key, mistral)}
	if mistral || channelType == constant.ChannelTypeOpenAI {
		payload["prompt_cache_key"] = key
	}
	if !mistral {
		payload["store"] = false
		payload["stream_options"] = gin.H{"include_usage": true}
	}
	limit := "max_tokens"
	if channelType == constant.ChannelTypeOpenAI && dto.GetOpenAIChatCapabilities(model, "").UseMaxCompletionTokens {
		limit = "max_completion_tokens"
	}
	payload[limit] = shadowOutputLimit
	return payload
}

func probeText(value gjson.Result) string {
	if value.Type == gjson.String {
		return strings.Repeat("x", min(128, len(value.Str)))
	}
	var text []string
	for _, part := range value.Array() {
		switch part.Get("type").Str {
		case "text", "input_text", "output_text", "":
			if raw := part.Get("text"); raw.Type == gjson.String && raw.Str != "" {
				text = append(text, probeText(raw))
			}
		}
	}
	return strings.Join(text, "\n")
}

// A pair is emitted only if the following tool result refers to a declared
// local function. Keep parallel calls in their original order.
func (history *probeTranscript) chat(root gjson.Result, key string, mistral bool) []gin.H {
	messages := root.Get("messages").Array()
	var turns []gin.H
	pending := map[string]probeCall{}
	for index, message := range messages {
		role := message.Get("role").Str
		if mistral && role == "developer" {
			role = "system"
		}
		text := probeText(message.Get("content"))
		if role == "tool" {
			ref := message.Get("tool_call_id").Str
			if call, ok := pending[ref]; ok {
				turns = append(turns, gin.H{"role": "tool", "tool_call_id": call.id, "content": text})
				delete(pending, ref)
			}
			continue
		}
		clear(pending)
		if role != "user" && role != "system" && role != "developer" && role != "assistant" {
			continue
		}
		if len(turns) == 0 {
			text = key + "\n" + text
		}
		turn := gin.H{"role": role, "content": text}
		if role == "assistant" {
			calls := history.chatCalls(message, messages[index+1:], pending)
			if len(calls) > 0 {
				turn["tool_calls"] = calls
				if mistral && text == "" {
					turn["content"] = nil
				}
			}
		}
		if text != "" || turn["tool_calls"] != nil {
			turns = append(turns, turn)
		}
	}
	return turns
}

func (history *probeTranscript) chatCalls(message gjson.Result, following []gjson.Result, pending map[string]probeCall) []gin.H {
	outputs := map[string]bool{}
	for _, item := range following {
		if item.Get("role").Str != "tool" {
			break
		}
		outputs[item.Get("tool_call_id").Str] = true
	}
	var calls []gin.H
	for _, item := range message.Get("tool_calls").Array() {
		id, name := item.Get("id").Str, item.Get("function.name").Str
		if item.Get("type").Str != "function" || id == "" || !outputs[id] || history.functions[name] == "" {
			continue
		}
		call := history.call(name)
		pending[id] = call
		delete(outputs, id)
		calls = append(calls, gin.H{"id": call.id, "type": "function", "function": gin.H{"name": call.name, "arguments": "{}"}})
	}
	return calls
}

func (history *probeTranscript) responses(root gjson.Result, key string) gin.H {
	payload := gin.H{"stream": true, "max_output_tokens": shadowOutputLimit, "store": false, "prompt_cache_key": key, "instructions": key + "\n" + probeText(root.Get("instructions"))}
	input := root.Get("input")
	var items []gin.H
	if input.Type == gjson.String {
		items = append(items, gin.H{"role": "user", "content": probeText(input)})
	}
	replies := map[string]int{}
	entries := input.Array()
	for index, item := range entries {
		if item.Get("type").Str == "function_call_output" {
			replies[item.Get("call_id").Str] = index
		}
	}
	pending := map[string]probeCall{}
	for index, item := range entries {
		id := item.Get("call_id").Str
		switch item.Get("type").Str {
		case "function_call":
			name := item.Get("name").Str
			if id == "" || replies[id] <= index || history.functions[name] == "" {
				continue
			}
			call := history.call(name)
			pending[id] = call
			delete(replies, id)
			items = append(items, gin.H{"type": "function_call", "name": call.name, "call_id": call.id, "arguments": "{}"})
		case "function_call_output":
			if call, ok := pending[id]; ok {
				items = append(items, gin.H{"type": "function_call_output", "call_id": call.id, "output": probeText(item.Get("output"))})
				delete(pending, id)
			}
		case "message", "":
			role := item.Get("role").Str
			if role == "user" || role == "system" || role == "developer" || role == "assistant" {
				if text := probeText(item.Get("content")); text != "" {
					items = append(items, gin.H{"role": role, "content": text})
				}
			}
		}
	}
	payload["input"] = items
	return payload
}

func (history *probeTranscript) claude(payload gin.H, root gjson.Result, key string) {
	system := []gin.H{{"type": "text", "text": key}}
	for _, part := range root.Get("system").Array() {
		if text := probeText(part); text != "" {
			block := gin.H{"type": "text", "text": text}
			if part.Get("cache_control.type").Str == "ephemeral" {
				history.mark(block)
			}
			system = append(system, block)
		}
	}
	payload["system"] = system
	turns := history.blockTurns(root.Get("messages").Array(), "content")
	for _, turn := range turns {
		if turn["role"] == "user" {
			blocks := turn["content"].([]gin.H)
			history.mark(blocks[len(blocks)-1])
		}
	}
	payload["messages"] = turns
}

func (history *probeTranscript) gemini(root gjson.Result, key string) gin.H {
	instruction := root.Get("systemInstruction.parts")
	if !instruction.Exists() {
		instruction = root.Get("system_instruction.parts")
	}
	return gin.H{
		"systemInstruction": gin.H{"parts": []gin.H{{"text": key + "\n" + probeText(instruction)}}},
		"contents":          history.blockTurns(root.Get("contents").Array(), "parts"),
		"generationConfig":  gin.H{"maxOutputTokens": shadowOutputLimit, "candidateCount": 1, "responseModalities": []string{"TEXT"}, "thinkingConfig": gin.H{"thinkingBudget": 0}},
	}
}

func (history *probeTranscript) blockTurns(messages []gjson.Result, field string) []gin.H {
	var turns []gin.H
	pending := map[string][]probeCall{}
	for index, message := range messages {
		role := message.Get("role").Str
		if role == "" && field == "parts" {
			role = "user"
		}
		if role != "user" && !(role == "assistant" && field == "content") && !(role == "model" && field == "parts") {
			continue
		}
		replies := map[string]int{}
		if role != "user" {
			clear(pending)
			if index+1 < len(messages) && messages[index+1].Get("role").Str == "user" {
				for _, part := range messages[index+1].Get(field).Array() {
					replies[probeResultRef(part)]++
				}
			}
		}
		var blocks []gin.H
		for _, part := range message.Get(field).Array() {
			block := history.block(part, role, replies, pending)
			if block == nil {
				continue
			}
			if part.Get("cache_control.type").Str == "ephemeral" {
				history.mark(block)
			}
			blocks = append(blocks, block)
		}
		if role == "user" {
			clear(pending)
		}
		if len(blocks) > 0 {
			turns = append(turns, gin.H{"role": role, field: blocks})
		}
	}
	return turns
}

func probeResultRef(part gjson.Result) string {
	if part.Get("type").Str == "tool_result" {
		return part.Get("tool_use_id").Str
	}
	return firstProbeValue(part, "functionResponse.id", "functionResponse.name")
}

func (history *probeTranscript) block(part gjson.Result, role string, replies map[string]int, pending map[string][]probeCall) gin.H {
	gemini := history.protocol == types.RelayFormatGemini
	if role != "user" && (gemini && part.Get("functionCall").IsObject() || !gemini && part.Get("type").Str == "tool_use") {
		name, ref := part.Get("name").Str, part.Get("id").Str
		if gemini {
			name, ref = part.Get("functionCall.name").Str, firstProbeValue(part, "functionCall.id", "functionCall.name")
		}
		if ref == "" || replies[ref] == 0 || history.functions[name] == "" {
			return nil
		}
		replies[ref]--
		call := history.call(name)
		pending[ref] = append(pending[ref], call)
		if gemini {
			return gin.H{"functionCall": gin.H{"name": call.name, "id": call.id, "args": gin.H{}}}
		}
		return gin.H{"type": "tool_use", "id": call.id, "name": call.name, "input": gin.H{}}
	}
	if ref := probeResultRef(part); role == "user" && ref != "" && len(pending[ref]) > 0 {
		call := pending[ref][0]
		pending[ref] = pending[ref][1:]
		if gemini {
			return gin.H{"functionResponse": gin.H{"name": call.name, "id": call.id, "response": gin.H{"output": "x"}}}
		}
		return gin.H{"type": "tool_result", "tool_use_id": call.id, "content": probeText(part.Get("content"))}
	}
	text := probeText(part)
	if text == "" {
		return nil
	}
	if gemini {
		return gin.H{"text": text}
	}
	return gin.H{"type": "text", "text": text}
}
