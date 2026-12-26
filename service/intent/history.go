// Package intent decides which model class a virtual route needs and which
// completed tools can be removed without breaking the conversation.
package intent

import (
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

type tool struct {
	digest, callPath, resultPath string
	preview                      string
}
type history struct {
	field, task string
	tools       []tool
}
type part struct {
	turn   int
	path   string
	value  gjson.Result
	signed bool
}
type pair struct{ calls, results []part }

func inspect(raw []byte) history {
	document := gjson.ParseBytes(raw)
	history := history{task: document.Get("input").String()}
	pairs := map[string]*pair{}
	for _, field := range []string{"messages", "input", "contents"} {
		turns := document.Get(field)
		if !turns.IsArray() {
			continue
		}
		history.field = field
		history.task = ""
		items := turns.Array()
		signed := false
		for index, item := range items {
			if field == "input" {
				// Responses reasoning and calls are sibling items of the same turn.
				if item.Get("role").String() == "user" {
					signed = false
				}
				signed = signed || item.Get("type").String() == "reasoning" || hasSignature(item)
			}
			history.readTurn(part{turn: index, path: fmt.Sprintf("%s.%d", field, index), value: item, signed: signed}, pairs)
		}
		history.tools = eligible(pairs, len(items))
		break
	}
	return history
}

func (h *history) readTurn(turn part, pairs map[string]*pair) {
	item := turn.value
	turn.signed = turn.signed || hasSignature(item)
	if item.Get("role").String() == "user" && item.Get("content").Type == gjson.String {
		h.task = item.Get("content").String()
	}
	collectPart(turn, pairs)
	var texts []string
	for _, field := range []string{"content", "parts", "tool_calls"} {
		for index, block := range item.Get(field).Array() {
			if !block.IsObject() {
				continue
			}
			if item.Get("role").String() == "user" && block.Get("text").Type == gjson.String {
				texts = append(texts, block.Get("text").String())
			}
			path := fmt.Sprintf("%s.%s.%d", turn.path, field, index)
			collectPart(part{turn.turn, path, block, turn.signed}, pairs)
		}
	}
	if len(texts) > 0 {
		h.task = strings.Join(texts, "\n")
	}
}

func hasSignature(item gjson.Result) bool {
	if signedPart(item) {
		return true
	}
	for _, field := range []string{"content", "parts", "tool_calls"} {
		for _, block := range item.Get(field).Array() {
			if block.IsObject() && signedPart(block) {
				return true
			}
		}
	}
	return false
}

func signedPart(item gjson.Result) bool {
	switch item.Get("type").String() {
	case "thinking", "redacted_thinking", "reasoning":
		return true
	}
	for _, key := range []string{"signature", "thoughtSignature", "thought_signature", "extra_content.google.thought_signature", "encrypted_content", "reasoning_details", "reasoning_content"} {
		if item.Get(key).Exists() {
			return true
		}
	}
	return false
}

func collectPart(p part, pairs map[string]*pair) {
	value := p.value
	result := false
	var id string
	switch value.Get("type").String() {
	case "tool_use", "function":
		id = value.Get("id").String()
	case "tool_result":
		id = value.Get("tool_use_id").String()
		result = true
	case "function_call", "function_call_output":
		id = value.Get("call_id").String()
		result = value.Get("type").String() == "function_call_output"
	default:
		switch {
		case value.Get("role").String() == "tool":
			id = value.Get("tool_call_id").String()
			result = true
		case value.Get("functionCall").Exists():
			id = value.Get("functionCall.id").String()
		case value.Get("functionResponse").Exists():
			id = value.Get("functionResponse.id").String()
			result = true
		}
	}
	if id == "" {
		return
	}
	if pairs[id] == nil {
		pairs[id] = &pair{}
	}
	entry := pairs[id]
	if result {
		entry.results = append(entry.results, p)
	} else {
		entry.calls = append(entry.calls, p)
	}
}

func eligible(pairs map[string]*pair, length int) []tool {
	var tools []tool
	for _, entry := range pairs {
		if len(entry.calls) != 1 || len(entry.results) != 1 {
			continue
		}
		call, result := entry.calls[0], entry.results[0]
		if call.signed || result.signed || call.turn >= result.turn || result.turn >= length-2 {
			continue
		}
		content := call.value.Raw + "\n" + result.value.Raw
		tools = append(tools, tool{digest: common.GenerateHMAC("tool:" + content), callPath: call.path, resultPath: result.path, preview: clip(content, 1600)})
	}
	slices.SortFunc(tools, func(left, right tool) int { return strings.Compare(left.callPath, right.callPath) })
	return tools[:min(7, len(tools))]
}

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}

func (h history) prune(raw []byte, remove []string) []byte {
	paths := map[string]bool{}
	for _, tool := range h.tools {
		if slices.Contains(remove, tool.digest) {
			paths[tool.callPath] = true
			paths[tool.resultPath] = true
		}
	}
	if len(paths) == 0 {
		return raw
	}
	edited := raw
	turns := gjson.GetBytes(raw, h.field).Array()
	for index := len(turns) - 1; index >= 0; index-- {
		path := fmt.Sprintf("%s.%d", h.field, index)
		updated, err := trimTurn(edited, path, turns[index], paths)
		if err != nil {
			return raw
		}
		edited = updated
	}
	if len(gjson.GetBytes(edited, h.field).Array()) == 0 {
		return raw
	}
	return edited
}

func trimTurn(raw []byte, path string, turn gjson.Result, remove map[string]bool) ([]byte, error) {
	if remove[path] {
		return sjson.DeleteBytes(raw, path)
	}
	edited := raw
	for _, field := range []string{"parts", "content", "tool_calls"} {
		items := turn.Get(field)
		if !items.IsArray() {
			continue
		}
		count := len(items.Array())
		for index := count - 1; index >= 0; index-- {
			name := fmt.Sprintf("%s.%s.%d", path, field, index)
			if !remove[name] {
				continue
			}
			next, err := sjson.DeleteBytes(edited, name)
			if err != nil {
				return nil, err
			}
			edited = next
		}
		if count == 0 || len(gjson.GetBytes(edited, path+"."+field).Array()) != 0 {
			continue
		}
		content := turn.Get("content")
		if field == "tool_calls" && content.String() != "" && (!content.IsArray() || len(content.Array()) > 0) {
			return sjson.DeleteBytes(edited, path+".tool_calls")
		}
		return sjson.DeleteBytes(edited, path)
	}
	return edited, nil
}
