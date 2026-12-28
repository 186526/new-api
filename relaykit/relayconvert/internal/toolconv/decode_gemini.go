package toolconv

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/186526/new-api/relaykit/dto"
	kitutil "github.com/186526/new-api/relaykit/relayconvert/kitutil"
	"github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/relaykit/types"
)

func extractGeminiRequest(request any) (any, Set, error) {
	source, ok := request.(*dto.GeminiChatRequest)
	if !ok {
		value, valueOK := request.(dto.GeminiChatRequest)
		if !valueOK {
			return nil, Set{}, fmt.Errorf("expected Gemini generateContent request, got %T", request)
		}
		source = &value
	}

	// As in extractOpenAIChatRequest and extractClaudeRequest, the tool
	// rejections below read the client's own body. The registry returns this
	// error ahead of the target converter, so marking it here is what makes a
	// Gemini client's malformed tools answer 400 on every lane instead of a 500
	// that blames the channel; the leaf decoders keep plain errors.
	set := Set{Source: types.RelayFormatGemini}
	if source.ToolConfig != nil {
		set.NativeToolConfig, _ = rawJSON(source.ToolConfig)
	}
	if rawToolList, err := geminiToolList(source.Tools); err != nil {
		return nil, Set{}, reasoning.AsClientError(err)
	} else if len(rawToolList) > 0 {
		for index, rawTool := range rawToolList {
			definitions, err := decodeGeminiDefinitions(rawTool)
			if err != nil {
				return nil, Set{}, reasoning.AsClientError(fmt.Errorf("tools[%d]: %w", index, err))
			}
			for definitionIndex := range definitions {
				definitions[definitionIndex].Group = index
			}
			set.Definitions = append(set.Definitions, definitions...)
		}
	}
	set.Choice = decodeGeminiChoice(source.ToolConfig)

	clone := *source
	clone.Tools = nil
	clone.ToolConfig = nil
	return &clone, set, nil
}

// geminiToolList reads the tools member as a list of tool objects. Gemini
// accepts a single tool object wherever it accepts a list, and
// dto.GeminiChatRequest.GetTools reads that shape for the direct path, so the
// converter has to read it too rather than rejecting the request.
func geminiToolList(tools json.RawMessage) ([]json.RawMessage, error) {
	if len(tools) == 0 {
		return nil, nil
	}
	switch kitutil.GetJsonType(tools) {
	case "null":
		// Encoding a nil tools member writes null, which means the request
		// carries no tools rather than that it is malformed.
		return nil, nil
	case "object":
		return []json.RawMessage{cloneRaw(tools)}, nil
	case "array":
		var rawTools []json.RawMessage
		if err := kitutil.Unmarshal(tools, &rawTools); err != nil {
			return nil, fmt.Errorf("invalid Gemini tools: %w", err)
		}
		return rawTools, nil
	default:
		return nil, fmt.Errorf("invalid Gemini tools: expected an object or an array, got %s", kitutil.GetJsonType(tools))
	}
}

func decodeGeminiDefinitions(raw json.RawMessage) ([]Definition, error) {
	var tool map[string]any
	if err := kitutil.Unmarshal(raw, &tool); err != nil {
		return nil, err
	}
	definitions := make([]Definition, 0)
	if _, ok := tool["functionDeclarations"].([]any); ok {
		var declarations struct {
			FunctionDeclarations []json.RawMessage `json:"functionDeclarations"`
		}
		if err := kitutil.Unmarshal(raw, &declarations); err != nil {
			return nil, err
		}
		for _, declaration := range declarations.FunctionDeclarations {
			var function map[string]any
			if err := kitutil.Unmarshal(declaration, &function); err != nil || function == nil {
				continue
			}
			parametersKey := "parameters"
			parametersJSONSchema, hasParametersJSONSchema := function["parametersJsonSchema"]
			if function["parameters"] != nil && hasParametersJSONSchema && parametersJSONSchema != nil {
				return nil, fmt.Errorf("function %q declares both parameters and parametersJsonSchema", strings.TrimSpace(kitutil.Interface2String(function["name"])))
			}
			if function["parameters"] == nil && hasParametersJSONSchema {
				parametersKey = "parametersJsonSchema"
			}
			functionRaw, err := rawJSON(map[string]any{"functionDeclarations": []json.RawMessage{declaration}})
			if err != nil {
				return nil, err
			}
			definitions = append(definitions, Definition{
				Kind:      KindFunction,
				Execution: ExecutionClient,
				Name:      strings.TrimSpace(kitutil.Interface2String(function["name"])),
				Raw:       functionRaw,
				Function: &Function{
					Name:          strings.TrimSpace(kitutil.Interface2String(function["name"])),
					Description:   kitutil.Interface2String(function["description"]),
					Parameters:    kitutil.ObjectMember(declaration, parametersKey),
					OpenAPISchema: function["parameters"] != nil,
				},
			})
		}
	}
	for key := range tool {
		var kind Kind
		var nativeType string
		switch key {
		case "functionDeclarations":
			continue
		case "googleSearch":
			kind, nativeType = KindWebSearch, "googleSearch"
		case "googleSearchRetrieval":
			kind, nativeType = KindWebSearch, "googleSearchRetrieval"
		case "enterpriseWebSearch":
			kind, nativeType = KindWebSearch, "enterpriseWebSearch"
		case "googleMaps":
			kind, nativeType = KindNative, "googleMaps"
		case "codeExecution":
			kind, nativeType = KindCodeExecution, "codeExecution"
		case "urlContext":
			kind, nativeType = KindURLContext, "urlContext"
		case "fileSearch":
			kind, nativeType = KindFileSearch, "fileSearch"
		case "computerUse":
			kind, nativeType = KindComputerUse, "computerUse"
		case "retrieval":
			kind, nativeType = KindFileSearch, "retrieval"
		default:
			kind, nativeType = KindNative, key
		}
		keyRaw, err := rawJSON(map[string]any{key: tool[key]})
		if err != nil {
			return nil, err
		}
		definition := Definition{
			Kind:       kind,
			Execution:  ExecutionServer,
			NativeType: nativeType,
			Name:       strings.TrimSpace(kitutil.Interface2String(tool["name"])),
			Raw:        keyRaw,
		}
		if kind == KindWebSearch {
			definition.WebSearch = &WebSearch{}
		}
		definitions = append(definitions, definition)
	}
	return definitions, nil
}

func decodeGeminiChoice(config *dto.ToolConfig) *Choice {
	if config == nil || config.FunctionCallingConfig == nil {
		return nil
	}
	functionConfig := config.FunctionCallingConfig
	switch strings.ToUpper(strings.TrimSpace(string(functionConfig.Mode))) {
	case "NONE":
		return &Choice{Mode: ChoiceNone}
	case "ANY":
		if len(functionConfig.AllowedFunctionNames) == 1 {
			return &Choice{Mode: ChoiceNamed, Kind: KindFunction, Name: functionConfig.AllowedFunctionNames[0]}
		}
		return &Choice{
			Mode:         ChoiceRequired,
			Kind:         KindFunction,
			AllowedNames: append([]string(nil), functionConfig.AllowedFunctionNames...),
		}
	case "", "AUTO":
		return &Choice{Mode: ChoiceAuto}
	default:
		raw, _ := rawJSON(functionConfig)
		return &Choice{Mode: ChoiceOpaque, Raw: raw}
	}
}
