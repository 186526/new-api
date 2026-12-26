package toolconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/ir"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/reasoning"
	"github.com/QuantumNous/new-api/relaykit/types"
)

func extractOpenAIResponsesRequest(request any, conversation *ir.ConversationRequest) (any, Set, error) {
	source, ok := request.(*dto.OpenAIResponsesRequest)
	if !ok {
		value, valueOK := request.(dto.OpenAIResponsesRequest)
		if !valueOK {
			return nil, Set{}, fmt.Errorf("expected OpenAI Responses request, got %T", request)
		}
		source = &value
	}

	// Every rejection below reads the client's own body: tools, tool_choice and
	// input are decoded here before any format converter runs, so the registry
	// returns this error to the host ahead of the Claude, Gemini or Chat
	// converter. Marking it a client error is what makes that 400 on all three
	// lanes; the leaf decoders keep plain errors and the marking happens at the
	// boundary that knows the value came from the request.
	set := Set{Source: types.RelayFormatOpenAIResponses}
	set.ParallelAllowed = rawBoolPointer(source.ParallelToolCalls)
	if len(source.Tools) > 0 {
		var rawTools []json.RawMessage
		if err := kitutil.Unmarshal(source.Tools, &rawTools); err != nil {
			return nil, Set{}, reasoning.AsClientError(fmt.Errorf("invalid Responses tools: %w", err))
		}
		for index, rawTool := range rawTools {
			definitions, err := decodeOpenAIResponsesDefinitions(rawTool)
			if err != nil {
				return nil, Set{}, reasoning.AsClientError(fmt.Errorf("tools[%d]: %w", index, err))
			}
			set.Definitions = append(set.Definitions, definitions...)
		}
	}
	choice, err := decodeOpenAIResponsesChoice(source.ToolChoice)
	if err != nil {
		return nil, Set{}, reasoning.AsClientError(err)
	}
	set.Choice = choice

	scan, err := decodeResponsesInput(source.Input)
	if err != nil {
		return nil, Set{}, reasoning.AsClientError(err)
	}
	set.Definitions = append(set.Definitions, scan.definitions...)
	set.Diagnostics = append(set.Diagnostics, scan.diagnostics...)
	// Flattened namespace names can collide with other tools.
	seenNames := make(map[string]struct{}, len(set.Definitions))
	seenNamespaces := make(map[string]struct{})
	definitions := set.Definitions[:0]
	for _, definition := range set.Definitions {
		if _, seen := seenNamespaces[definition.Namespace]; !seen && definition.Namespace != "" && definition.Namespace != convmeta.DefaultResponsesToolNamespace {
			seenNamespaces[definition.Namespace] = struct{}{}
			set.Diagnostics = append(set.Diagnostics, presentationLoss("tools", "tool_namespace_flattened",
				fmt.Sprintf("tools in namespace %q are sent as functions named %q", definition.Namespace, convmeta.NamespacedToolName(definition.Namespace, "<name>"))))
		}
		name := definition.Name
		_, duplicate := seenNames[name]
		if definition.Namespace != "" && name != "" && duplicate {
			set.Diagnostics = append(set.Diagnostics, semanticLoss("tools", "namespaced_tool_dropped",
				fmt.Sprintf("tool %q from namespace %q shares its flattened name with another tool and was omitted", name, definition.Namespace)))
			continue
		}
		if name != "" {
			seenNames[name] = struct{}{}
		}
		definitions = append(definitions, definition)
	}
	set.Definitions = definitions

	clone := *source
	clone.Tools = nil
	clone.ToolChoice = nil
	clone.ParallelToolCalls = nil
	if conversation != nil {
		conversation.ResponsesItems = scan.items
	} else if len(scan.history)+len(scan.diagnostics) > 0 {
		// The stand-alone tool extraction API returns a wire DTO, unlike the
		// conversion registry which carries the decoded input into its codec.
		clone.Input, err = kitutil.Marshal(scan.filtered)
		if err != nil {
			return nil, Set{}, err
		}
	}
	set.History = scan.history
	return &clone, set, nil
}

// responsesInputScan collects what one pass over the Responses input array
// removes: additional_tools declarations, which join the top-level tool list,
// and hosted-tool continuation items, which become history.
type responsesInputScan struct {
	filtered    []json.RawMessage
	items       []map[string]any
	definitions []Definition
	diagnostics []types.ConversionDiagnostic
	history     []HostedHistoryItem
}

func decodeResponsesInput(input json.RawMessage) (responsesInputScan, error) {
	if kitutil.GetJsonType(input) != "array" {
		return responsesInputScan{}, nil
	}
	var rawItems []json.RawMessage
	if err := kitutil.Unmarshal(input, &rawItems); err != nil {
		return responsesInputScan{}, fmt.Errorf("invalid Responses input: %w", err)
	}
	scan := responsesInputScan{filtered: make([]json.RawMessage, 0, len(rawItems)), items: make([]map[string]any, 0, len(rawItems))}
	err := scan.consumeItems(rawItems)
	return scan, err
}

// consumeItems reads each item once and sorts it into the input that stays, an
// additional_tools declaration, or hosted-tool history.
func (scan *responsesInputScan) consumeItems(rawItems []json.RawMessage) error {
	// index is the item's position in the input after the additional_tools
	// items are removed, which is what the history indexes count.
	index := 0
	// itemErr holds the first ordinary item no conversion could read. The
	// declarations are checked in full first, so a broken declaration reports
	// its own path rather than this item's failure, which is the error a
	// request carrying both has always returned.
	var itemErr error
	for receivedIndex, rawItem := range rawItems {
		if tools, ok := additionalTools(rawItem); ok {
			if err := scan.consumeAdditionalTools(receivedIndex, tools); err != nil {
				return err
			}
			continue
		}
		// The item map is decoded for every item that is not a declaration, so an
		// item the full decode rejected still fails here, and history is read
		// from the exact item member alone.
		var item map[string]any
		if err := kitutil.Unmarshal(rawItem, &item); err != nil {
			if itemErr == nil {
				itemErr = fmt.Errorf("input[%d]: %w", index, err)
			}
			index++
			continue
		}
		itemType := strings.TrimSpace(kitutil.Interface2String(item["type"]))
		if isResponsesHostedHistoryType(itemType) {
			history := hostedHistoryItem(item, rawItem, index)
			scan.history = append(scan.history, history)
			index++
			continue
		}
		scan.items = append(scan.items, item)
		scan.filtered = append(scan.filtered, rawItem)
		index++
	}
	return itemErr
}

// Decode as a declaration only when its discriminator can be present. The
// struct decoder preserves its case-insensitive and duplicate-key semantics,
// including escaped discriminator values. Ordinary text pays only a byte scan.
func additionalTools(raw json.RawMessage) ([]json.RawMessage, bool) {
	if !bytes.Contains(raw, []byte("additional_tools")) && !bytes.Contains(raw, []byte(`\u`)) {
		return nil, false
	}
	var declaration struct {
		Type  string            `json:"type"`
		Tools []json.RawMessage `json:"tools"`
	}
	err := kitutil.Unmarshal(raw, &declaration)
	return declaration.Tools, err == nil && strings.TrimSpace(declaration.Type) == "additional_tools"
}

// consumeAdditionalTools moves the tools an additional_tools item declares into
// the top-level tool list. index is the item's position in the input as
// received.
func (scan *responsesInputScan) consumeAdditionalTools(index int, rawTools []json.RawMessage) error {
	decoded := make([]Definition, 0, len(rawTools))
	for toolIndex, rawTool := range rawTools {
		definitions, err := decodeOpenAIResponsesDefinitions(rawTool)
		if err != nil {
			return fmt.Errorf("input[%d].tools[%d]: %w", index, toolIndex, err)
		}
		decoded = append(decoded, definitions...)
	}
	scan.definitions = append(scan.definitions, decoded...)
	scan.diagnostics = append(scan.diagnostics, presentationLoss(fmt.Sprintf("input[%d]", index), "additional_tools_flattened",
		"additional_tools items are sent as top-level tools; their position in the input is not preserved"))
	return nil
}

// hostedHistoryItem reads one hosted-tool continuation item from the map its
// caller already decoded. index is its position in the input after the
// additional_tools items were removed, which is what the positions in that
// input line up with.
func hostedHistoryItem(item map[string]any, rawItem json.RawMessage, index int) HostedHistoryItem {
	itemType := strings.TrimSpace(kitutil.Interface2String(item["type"]))
	status := strings.TrimSpace(kitutil.Interface2String(item["status"]))
	action := rawMapValue(item, "action")
	results := firstRawMapValue(item, "results", "sources", "output")
	if itemType == "mcp_call" {
		action = rawMapValue(item, "arguments")
		results = rawMapValue(item, "output")
		if itemError := rawMapValue(item, "error"); rawJSONPresent(itemError) {
			results = itemError
			status = "failed"
		}
	}
	return HostedHistoryItem{
		Kind:         hostedKindFromResponsesType(itemType),
		NativeType:   itemType,
		Role:         strings.TrimSpace(kitutil.Interface2String(item["role"])),
		MessageIndex: index,
		Sequence:     index,
		ID:           strings.TrimSpace(kitutil.Interface2String(item["id"])),
		CallID:       strings.TrimSpace(kitutil.Interface2String(item["call_id"])),
		Name:         strings.TrimSpace(kitutil.Interface2String(item["name"])),
		ServerName:   strings.TrimSpace(kitutil.Interface2String(item["server_label"])),
		Status:       status,
		Action:       action,
		Results:      results,
		Caller:       rawMapValue(item, "caller"),
		Raw:          cloneRaw(rawItem),
	}
}
