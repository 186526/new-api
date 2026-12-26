package controller

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service/replay"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Some converters synthesize an empty object schema for a missing one. Filter
// before conversion as well as at the wire boundary so this cannot promote
// a hosted tool or a declaration that never had a schema.
func probeInput(snap replay.Snapshot, target string) (replay.Snapshot, error) {
	body, err := replay.Sanitize(snap.Input)
	if err != nil {
		return snap, err
	}
	snap.Input = body
	protocol := string(types.RelayFormatOpenAI)
	switch path := common.NormalizeRelayPath(snap.Path); {
	case path == "/v1/messages":
		protocol = types.RelayFormatClaude
	case path == "/v1/responses" || path == "/responses":
		protocol = types.RelayFormatOpenAIResponses
	case strings.Contains(path, "/models/"):
		protocol = types.RelayFormatGemini
	}
	if protocol == target || !gjson.GetBytes(body, "tools").Exists() {
		return snap, nil
	}
	var request map[string]json.RawMessage
	if err := json.Unmarshal(body, &request); err != nil {
		return snap, err
	}
	tools := probeFunctions(gjson.GetBytes(body, "tools"), protocol)
	delete(request, "tools")
	delete(request, "tool_choice")
	delete(request, "toolConfig")
	if len(tools) > 0 {
		request["tools"], err = json.Marshal(tools)
		if err != nil {
			return snap, err
		}
	}
	snap.Input, err = json.Marshal(request)
	return snap, err
}

// Only client functions can be declared. Rebuild each object and leave out
// every provider action, resource reference and extension.
func probeFunctions(tools gjson.Result, protocol string) []gin.H {
	var functions []gin.H
	for _, tool := range tools.Array() {
		switch protocol {
		case types.RelayFormatClaude:
			if tool.Get("type").Exists() && tool.Get("type").Str != "custom" {
				continue
			}
			if definition := probeFunction(tool, "input_schema"); definition != nil {
				if tool.Get("cache_control.type").Str == "ephemeral" {
					definition["cache_control"] = gin.H{"type": "ephemeral"}
				}
				functions = append(functions, definition)
			}
		case types.RelayFormatGemini:
			declarations := tool.Get("functionDeclarations")
			if !declarations.IsArray() {
				declarations = tool.Get("function_declarations")
			}
			for _, declaration := range declarations.Array() {
				field := "parameters"
				if declaration.Get("parametersJsonSchema").Exists() {
					field = "parametersJsonSchema"
				}
				if definition := probeFunction(declaration, field); definition != nil {
					functions = append(functions, definition)
				}
			}
		case types.RelayFormatOpenAIResponses:
			if definition := probeFunction(tool, "parameters"); tool.Get("type").Str == "function" && definition != nil {
				definition["type"] = "function"
				functions = append(functions, definition)
			}
		default:
			if definition := probeFunction(tool.Get("function"), "parameters"); tool.Get("type").Str == "function" && definition != nil {
				functions = append(functions, gin.H{"type": "function", "function": definition})
			}
		}
	}
	if protocol == types.RelayFormatGemini && len(functions) > 0 {
		return []gin.H{{"functionDeclarations": functions}}
	}
	return functions
}

func probeFunction(function gjson.Result, field string) gin.H {
	schema := function.Get(field)
	name := function.Get("name").Str
	if name == "" || !strings.EqualFold(schema.Get("type").Str, "object") {
		return nil
	}
	// Sanitize has already aliased names and property references and removed
	// free-form strings, URLs, schema references and defaults.
	return gin.H{"name": name, field: json.RawMessage(schema.Raw)}
}

type probeTranscript struct {
	protocol   string
	functions  map[string]string
	markers    int
	callNumber int
}

func (history *probeTranscript) declarations(root gjson.Result) []gin.H {
	functions := probeFunctions(root.Get("tools"), history.protocol)
	history.functions = make(map[string]string)
	if len(functions) == 0 {
		return nil
	}
	definitions := functions
	if history.protocol == types.RelayFormatGemini {
		definitions = functions[0]["functionDeclarations"].([]gin.H)
	}
	for index, definition := range definitions {
		if history.protocol == string(types.RelayFormatOpenAI) {
			definition = definition["function"].(gin.H)
		}
		name := definition["name"].(string)
		alias := fmt.Sprintf("probe_fn_%d", index+1)
		history.functions[name] = alias
		definition["name"] = alias
		if _, ok := definition["cache_control"]; ok {
			delete(definition, "cache_control")
			history.mark(definition)
		}
	}
	return functions
}

func (history *probeTranscript) mark(block gin.H) {
	if history.protocol != types.RelayFormatClaude || history.markers >= 4 {
		return
	}
	if _, exists := block["cache_control"]; !exists {
		block["cache_control"] = gin.H{"type": "ephemeral"}
		history.markers++
	}
}

type probeCall struct {
	id   string
	name string
}

func (history *probeTranscript) call(name string) probeCall {
	history.callNumber++
	return probeCall{id: fmt.Sprintf("p%08d", history.callNumber), name: history.functions[name]}
}
