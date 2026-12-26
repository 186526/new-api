package controller

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/tidwall/gjson"
)

// The provider can send a call as successive argument deltas, a finished
// item, and again in the terminal response. Only the logical call counts.
type probeCalls struct {
	byIndex   map[int]*probeReturnedCall
	geminiIDs map[string]int
}

type probeReturnedCall struct {
	name      string
	arguments strings.Builder
}

func (calls *probeCalls) at(index int) *probeReturnedCall {
	if calls.byIndex == nil {
		calls.byIndex = make(map[int]*probeReturnedCall)
	}
	if calls.byIndex[index] == nil {
		calls.byIndex[index] = &probeReturnedCall{}
	}
	return calls.byIndex[index]
}

func (call *probeReturnedCall) set(name string, args gjson.Result) {
	if name != "" {
		call.name = name
	}
	if !args.Exists() || args.Type == gjson.Null {
		return
	}
	call.arguments.Reset()
	call.arguments.WriteString(args.String())
}

func (calls *probeCalls) observe(frame gjson.Result, protocol string) {
	switch protocol {
	case types.RelayFormatClaude:
		index := int(frame.Get("index").Int())
		if block := frame.Get("content_block"); block.Get("type").Str == "tool_use" {
			calls.at(index).set(block.Get("name").Str, block.Get("input"))
		}
		if fragment := frame.Get("delta.partial_json"); fragment.Str != "" {
			call := calls.at(index)
			if call.arguments.String() == "{}" {
				call.arguments.Reset()
			}
			call.arguments.WriteString(fragment.Str)
		}
		for position, block := range frame.Get("content").Array() {
			if block.Get("type").Str == "tool_use" {
				calls.at(position).set(block.Get("name").Str, block.Get("input"))
			}
		}
	case types.RelayFormatOpenAIResponses:
		calls.responses(frame)
	case types.RelayFormatGemini:
		calls.gemini(frame.Get("candidates.0.content.parts"))
	default:
		choice := frame.Get("choices.0")
		message := choice.Get("delta")
		if !message.Exists() {
			message = choice.Get("message")
		}
		if legacy := message.Get("function_call"); legacy.IsObject() {
			calls.chat(legacy, 0)
		}
		for index, tool := range message.Get("tool_calls").Array() {
			if tool.Get("index").Type == gjson.Number {
				index = int(tool.Get("index").Int())
			}
			if function := tool.Get("function"); function.IsObject() {
				calls.chat(function, index)
			}
		}
	}
}

func (calls *probeCalls) chat(function gjson.Result, index int) {
	name, fragment := function.Get("name").Str, function.Get("arguments").Str
	if name == "" && strings.TrimSpace(fragment) == "" && calls.byIndex[index] == nil {
		return
	}
	call := calls.at(index)
	if name != "" {
		call.name = name
	}
	call.arguments.WriteString(fragment)
}

func (calls *probeCalls) responses(frame gjson.Result) {
	index := int(frame.Get("output_index").Int())
	switch frame.Get("type").Str {
	case "response.function_call_arguments.delta":
		if delta := frame.Get("delta").Str; delta != "" {
			calls.at(index).arguments.WriteString(delta)
		}
	case "response.function_call_arguments.done":
		calls.at(index).set(frame.Get("name").Str, frame.Get("arguments"))
	case "response.output_item.added", "response.output_item.done":
		if item := frame.Get("item"); item.Get("type").Str == "function_call" {
			calls.at(index).set(item.Get("name").Str, item.Get("arguments"))
		}
	}
	output := frame.Get("response.output")
	if !output.Exists() {
		output = frame.Get("output")
	}
	for position, item := range output.Array() {
		if item.Get("type").Str == "function_call" {
			calls.at(position).set(item.Get("name").Str, item.Get("arguments"))
		}
	}
}

func (calls *probeCalls) gemini(parts gjson.Result) {
	for _, part := range parts.Array() {
		function := part.Get("functionCall")
		if !function.IsObject() {
			continue
		}
		index := len(calls.byIndex)
		if id := function.Get("id").Str; id != "" {
			if calls.geminiIDs == nil {
				calls.geminiIDs = make(map[string]int)
			}
			if old, ok := calls.geminiIDs[id]; ok {
				index = old
			}
			calls.geminiIDs[id] = index
		}
		calls.at(index).set(function.Get("name").Str, function.Get("args"))
	}
}

// Hash only type structure and synthetic function identity, never argument
// values, provider IDs or response text.
func (calls *probeCalls) finish(result *replay.Result) {
	result.ToolCount = len(calls.byIndex)
	if result.ToolCount == 0 {
		result.ToolSchema = ""
		return
	}
	indices := make([]int, 0, len(calls.byIndex))
	for index := range calls.byIndex {
		indices = append(indices, index)
	}
	slices.Sort(indices)
	shapes := make([]any, 0, len(indices))
	for _, index := range indices {
		call := calls.byIndex[index]
		var args any
		var shape any = "invalid"
		if json.Unmarshal([]byte(call.arguments.String()), &args) == nil {
			shape = probeArgumentShape(args, 0)
		}
		shapes = append(shapes, []any{call.name, shape})
	}
	encoded, _ := json.Marshal(shapes)
	result.ToolSchema = common.GenerateHMAC("probe-calls:" + string(encoded))
	result.Diagnostics = append(result.Diagnostics, "response_tool_calls")
}

func probeArgumentShape(value any, depth int) any {
	if depth >= 32 {
		return "nested"
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			typed[key] = probeArgumentShape(child, depth+1)
		}
		return typed
	case []any:
		for index, child := range typed {
			typed[index] = probeArgumentShape(child, depth+1)
		}
		return typed
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	default:
		return "null"
	}
}
