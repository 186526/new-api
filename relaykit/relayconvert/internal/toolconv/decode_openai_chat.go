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

func extractOpenAIChatRequest(request any) (any, Set, error) {
	source, ok := request.(*dto.GeneralOpenAIRequest)
	if !ok {
		value, valueOK := request.(dto.GeneralOpenAIRequest)
		if !valueOK {
			return nil, Set{}, fmt.Errorf("expected OpenAI chat completions request, got %T", request)
		}
		source = &value
	}

	// Every rejection below reads the client's own body: tools, tool_choice,
	// function_call and web_search_options are decoded here before any format
	// converter runs, so the registry returns this error to the host ahead of
	// the Claude, Gemini or Chat converter. Marking it a client error is what
	// makes that 400 on every lane; the leaf decoders keep plain errors and the
	// marking happens at the boundary that knows the value came from the request.
	set := Set{Source: types.RelayFormatOpenAI}
	set.ParallelAllowed = source.ParallelTooCalls
	if len(source.Functions) > 0 {
		var functions []dto.FunctionRequest
		if err := kitutil.Unmarshal(source.Functions, &functions); err != nil {
			return nil, Set{}, reasoning.AsClientError(fmt.Errorf("invalid legacy functions: %w", err))
		}
		for _, function := range functions {
			set.Definitions = append(set.Definitions, Definition{
				Kind:      KindFunction,
				Execution: ExecutionClient,
				Function:  &Function{Name: function.Name, Description: function.Description, Parameters: function.Parameters, Strict: function.Strict},
			})
		}
	}
	for index, tool := range source.Tools {
		if tool.Type == "function" || tool.Type == "" {
			if definition, ok := decodeOpenAIChatPseudoHostedTool(tool.Function.Name); ok {
				set.Definitions = append(set.Definitions, definition)
				continue
			}
			set.Definitions = append(set.Definitions, Definition{
				Kind:      KindFunction,
				Execution: ExecutionClient,
				Function: &Function{
					Name:        tool.Function.Name,
					Description: tool.Function.Description,
					Parameters:  tool.Function.Parameters,
					Strict:      tool.Function.Strict,
				},
			})
			continue
		}
		if len(tool.Custom) == 0 {
			return nil, Set{}, reasoning.AsClientError(fmt.Errorf("tools[%d] has unsupported type %q without a native payload", index, tool.Type))
		}
		definition, err := decodeOpenAIResponsesDefinition(tool.Custom)
		if err != nil {
			return nil, Set{}, reasoning.AsClientError(fmt.Errorf("tools[%d]: %w", index, err))
		}
		set.Definitions = append(set.Definitions, definition)
	}

	if source.WebSearchOptions != nil {
		webSearch := &WebSearch{
			SearchContextSize: source.WebSearchOptions.SearchContextSize,
		}
		location, err := decodeOpenAIChatLocation(source.WebSearchOptions.UserLocation)
		if err != nil {
			return nil, Set{}, reasoning.AsClientError(err)
		}
		webSearch.Location = location
		set.Definitions = append(set.Definitions, Definition{
			Kind:       KindWebSearch,
			Execution:  ExecutionServer,
			NativeType: "web_search_options",
			WebSearch:  webSearch,
		})
	}

	if choice, err := decodeOpenAIChatChoice(source.ToolChoice); err != nil {
		return nil, Set{}, reasoning.AsClientError(err)
	} else if choice != nil {
		set.Choice = choice
	}
	if len(source.FunctionCall) > 0 {
		legacyChoice, err := decodeLegacyOpenAIFunctionChoice(source.FunctionCall)
		if err != nil {
			return nil, Set{}, reasoning.AsClientError(err)
		}
		if set.Choice != nil && legacyChoice != nil {
			return nil, Set{}, reasoning.AsClientError(fmt.Errorf("tool_choice and legacy function_call cannot both be converted"))
		}
		set.Choice = legacyChoice
	}

	clone := *source
	clone.Tools = nil
	clone.ToolChoice = nil
	clone.WebSearchOptions = nil
	clone.Functions = nil
	clone.FunctionCall = nil
	clone.ParallelTooCalls = nil
	return &clone, set, nil
}

func decodeLegacyOpenAIFunctionChoice(raw json.RawMessage) (*Choice, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	if kitutil.GetJsonType(raw) == "string" {
		var value string
		if err := kitutil.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return choiceFromString(value), nil
	}
	var value map[string]any
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return nil, fmt.Errorf("invalid legacy function_call: %w", err)
	}
	name := strings.TrimSpace(kitutil.Interface2String(value["name"]))
	if name == "" {
		return nil, fmt.Errorf("legacy function_call requires name")
	}
	return &Choice{Mode: ChoiceNamed, Kind: KindFunction, Name: name}, nil
}

// decodeOpenAIChatPseudoHostedTool recognizes the OpenAI Chat dialect that
// declares Gemini hosted tools as function definitions named googleSearch,
// codeExecution, or urlContext. The names are the historical public contract;
// recognition lives here so every target format goes through the same hosted
// ToolDefinition pipeline.
func decodeOpenAIChatPseudoHostedTool(name string) (Definition, bool) {
	switch name {
	case "googleSearch":
		return Definition{
			Kind:       KindWebSearch,
			Execution:  ExecutionServer,
			NativeType: "googleSearch",
			Name:       "googleSearch",
			WebSearch:  &WebSearch{},
		}, true
	case "codeExecution":
		return Definition{
			Kind:       KindCodeExecution,
			Execution:  ExecutionServer,
			NativeType: "codeExecution",
			Name:       "codeExecution",
		}, true
	case "urlContext":
		return Definition{
			Kind:       KindURLContext,
			Execution:  ExecutionServer,
			NativeType: "urlContext",
			Name:       "urlContext",
		}, true
	default:
		return Definition{}, false
	}
}

func decodeOpenAIChatLocation(raw json.RawMessage) (*ApproximateLocation, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var wrapper map[string]any
	if err := kitutil.Unmarshal(raw, &wrapper); err != nil {
		return nil, fmt.Errorf("invalid web_search_options.user_location: %w", err)
	}
	location, ok := wrapper["approximate"].(map[string]any)
	if !ok {
		return nil, nil
	}
	return locationFromMap(location), nil
}

func decodeOpenAIChatChoice(value any) (*Choice, error) {
	if value == nil {
		return nil, nil
	}
	if text, ok := value.(string); ok {
		return choiceFromString(text), nil
	}
	raw, err := rawJSON(value)
	if err != nil {
		return nil, fmt.Errorf("invalid Chat tool_choice: %w", err)
	}
	var choice map[string]any
	if err := kitutil.Unmarshal(raw, &choice); err != nil {
		return nil, fmt.Errorf("invalid Chat tool_choice: %w", err)
	}
	if strings.TrimSpace(kitutil.Interface2String(choice["type"])) != "function" {
		return &Choice{Mode: ChoiceOpaque, Raw: cloneRaw(raw)}, nil
	}
	function, _ := choice["function"].(map[string]any)
	name := strings.TrimSpace(kitutil.Interface2String(function["name"]))
	if name == "" {
		return nil, fmt.Errorf("Chat function tool_choice requires function.name")
	}
	return &Choice{Mode: ChoiceNamed, Kind: KindFunction, Name: name}, nil
}
