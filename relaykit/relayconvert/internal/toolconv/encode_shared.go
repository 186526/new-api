package toolconv

import (
	json "encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	sharedgemini "github.com/QuantumNous/new-api/relaykit/relayconvert/internal/shared/gemini"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

// newWebSearchCall describes one hosted web-search definition for the host
// encoder; the caller sets the typed target request.
func newWebSearchCall(set Set, index int, definition Definition, target types.RelayFormat) convmeta.WebSearchCall {
	call := convmeta.WebSearchCall{
		Source:     set.Source,
		Target:     target,
		NativeType: definition.NativeType,
		Index:      index,
		Forced:     forcedWebSearch(set.Choice),
	}
	if definition.WebSearch != nil {
		call.Spec = *definition.WebSearch
	}
	return call
}

func forcedWebSearch(choice *Choice) bool {
	return choice != nil && choice.Mode == ChoiceNamed && choice.Kind == KindWebSearch
}

// encodeWebSearch runs the host web-search encoder for one definition.
// handled is false when no encoder is set or it returned nil; the caller then
// keeps its default encoding and default diagnostics. When handled, the
// encoder's diagnostics replace the default ones and tool (possibly nil) is
// what the caller appends.
func encodeWebSearch(call convmeta.WebSearchCall, options *convmeta.Options) (tool any, diagnostics []types.ConversionDiagnostic, handled bool, err error) {
	if options == nil || options.WebSearch == nil {
		return nil, nil, false, nil
	}
	encoding, err := options.WebSearch(call)
	if err != nil {
		return nil, nil, false, fmt.Errorf("%s: %w", call.Path(), err)
	}
	if encoding == nil {
		return nil, nil, false, nil
	}
	if encoding.Omitted {
		return nil, append(encoding.Diagnostics, call.SemanticLoss(
			"hosted_web_search_omitted",
			"the upstream has no hosted web search for this protocol; the web search tool was omitted",
		)), true, nil
	}
	return encoding.Tool, encoding.Diagnostics, true, nil
}

// appendEncodedWebSearch runs the host encoder for a Responses, Claude, or
// Gemini target. When the encoder handled the definition, its diagnostics and
// tool (if any) are appended and the caller skips its default encoding.
func appendEncodedWebSearch(tools *[]any, diagnostics *[]types.ConversionDiagnostic, call convmeta.WebSearchCall, options *convmeta.Options) (bool, error) {
	tool, encoderDiagnostics, handled, err := encodeWebSearch(call, options)
	if err != nil || !handled {
		return false, err
	}
	*diagnostics = append(*diagnostics, encoderDiagnostics...)
	if tool != nil {
		*tools = append(*tools, tool)
	}
	return true, nil
}

// toolChoiceWithoutToolsDiagnostics reports the tool_choice and
// parallel_tool_calls controls omitted because no tool reached the target;
// upstreams reject either control in a request without tools.
func toolChoiceWithoutToolsDiagnostics(set Set) []types.ConversionDiagnostic {
	if set.Choice == nil && set.ParallelAllowed == nil {
		return nil
	}
	return []types.ConversionDiagnostic{presentationLoss("tool_choice", "tool_choice_without_tools",
		"the target request has no function tools, so tool_choice and parallel_tool_calls were omitted")}
}

// jsonSchemaParameters returns function parameters as JSON Schema for a
// non-Gemini target, rewriting Gemini's OpenAPI schema subset.
//
// Both rejections are marked because the bytes they read are the client's own
// schema, so a failure here belongs to the client rather than the channel.
// Both are defensive and unreachable from a client body: only a Gemini client
// takes this path, and decodeGeminiDefinitions decodes the same declaration
// into a map through this same codec before it stores these bytes here, so a
// number the value decode below cannot read is rejected there first. The second
// re-encodes a value this host built from those bytes. The markers keep the
// classification if a decoder later hands over bytes it has not read.
func jsonSchemaParameters(index int, function *Function) (json.RawMessage, []types.ConversionDiagnostic, error) {
	if !function.OpenAPISchema || function.Parameters == nil {
		return function.Parameters, nil, nil
	}
	var schema any
	if err := kitutil.Unmarshal(function.Parameters, &schema); err != nil {
		return nil, nil, reasoning.AsClientError(fmt.Errorf("tools[%d].parameters: %w", index, err))
	}
	converted, dropped := sharedgemini.OpenAPISchemaToJSONSchema(schema)
	parameters, err := kitutil.Marshal(converted)
	if err != nil {
		return nil, nil, reasoning.AsClientError(fmt.Errorf("tools[%d].parameters: %w", index, err))
	}
	if len(dropped) == 0 {
		return parameters, nil, nil
	}
	return parameters, []types.ConversionDiagnostic{presentationLoss(
		fmt.Sprintf("tools[%d]", index),
		"gemini_schema_keyword_dropped",
		fmt.Sprintf("JSON Schema has no equivalent for Gemini schema keywords %s; they were dropped", strings.Join(dropped, ", ")),
	)}, nil
}

func narrowAllowedFunctionChoice(choice *Choice, target types.RelayFormat) (*Choice, []types.ConversionDiagnostic) {
	if choice == nil || len(choice.AllowedNames) == 0 {
		return choice, nil
	}
	normalized := *choice
	normalized.AllowedNames = nil
	if len(choice.AllowedNames) == 1 {
		normalized.Mode = ChoiceNamed
		normalized.Kind = KindFunction
		normalized.Name = choice.AllowedNames[0]
		return &normalized, nil
	}
	return &normalized, []types.ConversionDiagnostic{semanticLoss(
		"tool_choice.allowed_function_names",
		"allowed_function_subset_unrepresentable",
		fmt.Sprintf("%s cannot restrict a required tool call to Gemini's %d-name function subset", target, len(choice.AllowedNames)),
	)}
}

func unsupportedHostedHistoryDiagnostics(format types.RelayFormat, history []HostedHistoryItem) []types.ConversionDiagnostic {
	if len(history) == 0 {
		return nil
	}
	diagnostics := make([]types.ConversionDiagnostic, 0, len(history))
	for index, item := range history {
		diagnostics = append(diagnostics, semanticLoss(
			fmt.Sprintf("hosted_history[%d]", index),
			"hosted_tool_history_unsupported",
			fmt.Sprintf("%s cannot preserve hosted-tool continuation item %q", format, item.NativeType),
		))
	}
	return diagnostics
}

func semanticLoss(path string, code string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{Code: code, Path: path, Message: message, Severity: types.ConversionDiagnosticError}
}

func presentationLoss(path string, code string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{Code: code, Path: path, Message: message, Severity: types.ConversionDiagnosticWarning}
}

func locationMap(location *ApproximateLocation) map[string]any {
	value := map[string]any{
		"city":     location.City,
		"region":   location.Region,
		"country":  location.Country,
		"timezone": location.Timezone,
	}
	deleteEmptyStrings(value)
	return value
}

func deleteEmptyStrings(value map[string]any) {
	for key, item := range value {
		if text, ok := item.(string); ok && text == "" {
			delete(value, key)
		}
	}
}
