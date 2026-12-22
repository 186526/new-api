package relayconvert

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/relayconvert/convmeta"
	kitutil "github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/tidwall/sjson"
)

const deferredToolSearchType = "tool_search"

// Catalog supplies complete Responses function definitions by name. Lookup
// returns the requested definitions it found in request order. Callers use one
// name per lookup so a missing definition cannot shift the result onto another
// name. A host may adapt its own storage to this interface without exposing it
// to relaykit.
type Catalog interface {
	Lookup(names []string) []json.RawMessage
}

// InMemoryCatalog is a name-indexed catalog built from Responses tool
// definitions. It resolves ordinary function tools and flattens members of a
// namespace tool under convmeta.NamespacedToolName, matching the name a
// Responses client uses after namespace flattening.
type InMemoryCatalog struct {
	definitions map[string]json.RawMessage
}

// NewInMemoryCatalog builds a catalog from Responses tool definitions. When two
// definitions have the same resolved name, the first declaration wins.
func NewInMemoryCatalog(tools []json.RawMessage) *InMemoryCatalog {
	catalog := &InMemoryCatalog{definitions: make(map[string]json.RawMessage, len(tools))}
	for _, raw := range tools {
		var tool map[string]json.RawMessage
		if err := kitutil.Unmarshal(raw, &tool); err != nil {
			continue
		}
		if responseToolType(tool) == "namespace" {
			catalog.addNamespace(tool)
			continue
		}
		catalog.addDefinition(raw, responseToolName(tool), responseToolName(tool))
	}
	return catalog
}

// Lookup returns the matching definitions in requested-name order.
func (catalog *InMemoryCatalog) Lookup(names []string) []json.RawMessage {
	if catalog == nil {
		return nil
	}
	definitions := make([]json.RawMessage, 0, len(names))
	for _, name := range names {
		definition, ok := catalog.definitions[strings.TrimSpace(name)]
		if ok {
			definitions = append(definitions, cloneRawMessage(definition))
		}
	}
	return definitions
}

func (catalog *InMemoryCatalog) addNamespace(tool map[string]json.RawMessage) {
	namespace := responseToolName(tool)
	if namespace == "" {
		return
	}
	var members []json.RawMessage
	if err := kitutil.Unmarshal(tool["tools"], &members); err != nil {
		return
	}
	for _, member := range members {
		var memberFields map[string]json.RawMessage
		if err := kitutil.Unmarshal(member, &memberFields); err != nil {
			continue
		}
		name := responseToolName(memberFields)
		if name == "" {
			continue
		}
		flattened, err := sjson.SetBytes(member, "name", convmeta.NamespacedToolName(namespace, name))
		if err != nil {
			continue
		}
		catalog.addDefinition(flattened, convmeta.NamespacedToolName(namespace, name), name)
	}
}

func (catalog *InMemoryCatalog) addDefinition(raw json.RawMessage, primaryName string, alias string) {
	if primaryName == "" || !isFunctionTool(raw) {
		return
	}
	if _, exists := catalog.definitions[primaryName]; !exists {
		catalog.definitions[primaryName] = cloneRawMessage(raw)
	}
	if alias != "" && alias != primaryName {
		if _, exists := catalog.definitions[alias]; !exists {
			catalog.definitions[alias] = cloneRawMessage(raw)
		}
	}
}

// ResolveDeferredTools expands Responses tool_search declarations and function
// tools whose defer_loading flag is true into complete function definitions
// from catalog. The returned bytes are the tools list to send to Chat
// Completions or Claude Messages.
//
// This function is only for the Responses-to-Chat Completions and
// Responses-to-Claude Messages paths. A native Responses upstream receives the
// original body unchanged, so callers on that path must not call this function.
//
// A tool_search declaration without a usable allowed_tools array remains in the
// list and is reported as unsupported_tool_type. Catalog names that cannot be
// found are omitted with deferred_tool_not_found diagnostics. Every other tool
// member is copied into the result without re-encoding, preserving its bytes.
//
// The declaration itself stays where the client wrote it: dropping it would make
// every later tool shift one place, and its place is part of the prefix a cache
// keys on. A declaration whose names were resolved is answered by the
// definitions that now follow it, and a declaration that names only definitions
// the request already sends is answered by them too.
func ResolveDeferredTools(request *dto.OpenAIResponsesRequest, catalog Catalog) (json.RawMessage, []types.ConversionDiagnostic) {
	if request == nil || len(request.Tools) == 0 || kitutil.GetJsonType(request.Tools) == "null" {
		return requestTools(request), nil
	}
	var tools []json.RawMessage
	if err := kitutil.Unmarshal(request.Tools, &tools); err != nil {
		return request.Tools, []types.ConversionDiagnostic{deferredToolDiagnostic(
			"tools", "unsupported_tool_type", "the tools member is not an array; deferred tools could not be resolved",
		)}
	}

	resolved := make([]json.RawMessage, 0, len(tools))
	var diagnostics []types.ConversionDiagnostic
	changed := false
	for index, raw := range tools {
		path := fmt.Sprintf("tools[%d]", index)
		fields, err := deferredToolFields(raw)
		if err != nil {
			resolved = append(resolved, raw)
			diagnostics = append(diagnostics, deferredToolDiagnostic(
				path, "unsupported_tool_type", "tool declaration must be a JSON object; it was left unchanged",
			))
			continue
		}
		switch responseToolType(fields) {
		case deferredToolSearchType:
			loaded, entryDiagnostics, ok := resolveToolSearchDeclaration(fields, catalog, path)
			if !ok {
				resolved = append(resolved, raw)
				diagnostics = append(diagnostics, entryDiagnostics...)
				continue
			}
			resolved = append(resolved, loaded...)
			diagnostics = append(diagnostics, entryDiagnostics...)
			changed = true
		case "function":
			deferred, valid := deferredFunction(fields)
			if !valid {
				resolved = append(resolved, raw)
				diagnostics = append(diagnostics, deferredToolDiagnostic(
					path+".defer_loading", "unsupported_tool_type", "defer_loading must be a boolean; the tool was left unchanged",
				))
				continue
			}
			if !deferred {
				resolved = append(resolved, raw)
				continue
			}
			name := responseToolName(fields)
			namespace := responseToolNamespace(fields)
			definition, found := lookupDeferredDefinition(catalog, namespace, name)
			if found {
				resolved = append(resolved, definition)
			} else {
				diagnostics = append(diagnostics, deferredToolDiagnostic(
					path, "deferred_tool_not_found", fmt.Sprintf("deferred function %q was not found in the tool catalog and was omitted", name),
				))
			}
			changed = true
		default:
			resolved = append(resolved, raw)
		}
	}
	if !changed {
		return request.Tools, diagnostics
	}
	return encodeRawToolList(resolved), diagnostics
}

func requestTools(request *dto.OpenAIResponsesRequest) json.RawMessage {
	if request == nil {
		return nil
	}
	return request.Tools
}

func resolveToolSearchDeclaration(fields map[string]json.RawMessage, catalog Catalog, path string) ([]json.RawMessage, []types.ConversionDiagnostic, bool) {
	names, namespace, err := toolSearchNames(fields)
	if err != nil {
		return nil, []types.ConversionDiagnostic{deferredToolDiagnostic(path, "unsupported_tool_type", err.Error())}, false
	}
	resolved := make([]json.RawMessage, 0, len(names))
	var diagnostics []types.ConversionDiagnostic
	for index, name := range names {
		definition, found := lookupDeferredDefinition(catalog, namespace, name)
		if found {
			resolved = append(resolved, definition)
			continue
		}
		diagnostics = append(diagnostics, deferredToolDiagnostic(
			fmt.Sprintf("%s.allowed_tools[%d]", path, index),
			"deferred_tool_not_found",
			fmt.Sprintf("tool %q was not found in the tool catalog and was omitted", name),
		))
	}
	return resolved, diagnostics, true
}

func toolSearchNames(fields map[string]json.RawMessage) ([]string, string, error) {
	namespace, err := optionalToolNamespace(fields)
	if err != nil {
		return nil, "", err
	}
	raw, exists := fields["allowed_tools"]
	if !exists || kitutil.GetJsonType(raw) == "null" {
		return nil, "", fmt.Errorf("tool_search requires a nonempty allowed_tools array")
	}
	if kitutil.GetJsonType(raw) != "array" {
		return nil, "", fmt.Errorf("tool_search.allowed_tools must be an array")
	}
	var entries []json.RawMessage
	if err := kitutil.Unmarshal(raw, &entries); err != nil {
		return nil, "", fmt.Errorf("tool_search.allowed_tools is invalid: %w", err)
	}
	if len(entries) == 0 {
		return nil, "", fmt.Errorf("tool_search requires a nonempty allowed_tools array")
	}
	names := make([]string, 0, len(entries))
	for index, entry := range entries {
		name, err := allowedToolName(entry)
		if err != nil {
			return nil, "", fmt.Errorf("tool_search.allowed_tools[%d]: %w", index, err)
		}
		names = append(names, name)
	}
	return names, namespace, nil
}

func allowedToolName(raw json.RawMessage) (string, error) {
	if kitutil.GetJsonType(raw) == "string" {
		var name string
		if err := kitutil.Unmarshal(raw, &name); err != nil {
			return "", err
		}
		name = strings.TrimSpace(name)
		if name == "" {
			return "", fmt.Errorf("tool name is empty")
		}
		return name, nil
	}
	var fields map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &fields); err != nil {
		return "", fmt.Errorf("entry must be a tool name or object")
	}
	name := responseToolName(fields)
	if name == "" {
		return "", fmt.Errorf("tool object has no name")
	}
	return name, nil
}

func deferredToolFields(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if kitutil.GetJsonType(raw) != "object" {
		return nil, fmt.Errorf("not an object")
	}
	var fields map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &fields); err != nil {
		return nil, err
	}
	return fields, nil
}

func optionalToolNamespace(fields map[string]json.RawMessage) (string, error) {
	raw, exists := fields["namespace"]
	if !exists || kitutil.GetJsonType(raw) == "null" {
		return "", nil
	}
	if kitutil.GetJsonType(raw) != "string" {
		return "", fmt.Errorf("tool_search.namespace must be a string")
	}
	return responseToolNamespace(fields), nil
}

func deferredFunction(fields map[string]json.RawMessage) (bool, bool) {
	raw, exists := fields["defer_loading"]
	if !exists || kitutil.GetJsonType(raw) == "null" {
		return false, true
	}
	if kitutil.GetJsonType(raw) != "boolean" {
		return false, false
	}
	var deferred bool
	if err := kitutil.Unmarshal(raw, &deferred); err != nil {
		return false, false
	}
	return deferred, true
}

func lookupDeferredDefinition(catalog Catalog, namespace string, name string) (json.RawMessage, bool) {
	name = strings.TrimSpace(name)
	if catalog == nil || name == "" {
		return nil, false
	}
	candidates := []string{name}
	if namespace != "" && namespace != convmeta.DefaultResponsesToolNamespace {
		candidates = []string{convmeta.NamespacedToolName(namespace, name), name}
	}
	for _, candidate := range candidates {
		matches := catalog.Lookup([]string{candidate})
		for _, match := range matches {
			if !isFunctionTool(match) {
				continue
			}
			normalized := match
			if encoded, err := sjson.DeleteBytes(normalized, "defer_loading"); err == nil {
				normalized = encoded
			}
			return cloneRawMessage(normalized), true
		}
	}
	return nil, false
}

func responseToolType(fields map[string]json.RawMessage) string {
	return rawString(fields["type"])
}

func responseToolName(fields map[string]json.RawMessage) string {
	return rawString(fields["name"])
}

func responseToolNamespace(fields map[string]json.RawMessage) string {
	return rawString(fields["namespace"])
}

func rawString(raw json.RawMessage) string {
	if kitutil.GetJsonType(raw) != "string" {
		return ""
	}
	var value string
	if err := kitutil.Unmarshal(raw, &value); err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}

func isFunctionTool(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if err := kitutil.Unmarshal(raw, &fields); err != nil {
		return false
	}
	return responseToolType(fields) == "function" && responseToolName(fields) != ""
}

func deferredToolDiagnostic(path string, code string, message string) types.ConversionDiagnostic {
	return types.ConversionDiagnostic{
		Code:     code,
		Path:     path,
		Message:  message,
		Severity: types.ConversionDiagnosticWarning,
		From:     types.RelayFormatOpenAIResponses,
	}
}

func cloneRawMessage(raw json.RawMessage) json.RawMessage {
	return append(json.RawMessage(nil), raw...)
}

func encodeRawToolList(tools []json.RawMessage) json.RawMessage {
	var encoded bytes.Buffer
	encoded.Grow(2)
	encoded.WriteByte('[')
	for index, raw := range tools {
		if index > 0 {
			encoded.WriteByte(',')
		}
		encoded.Write(raw)
	}
	encoded.WriteByte(']')
	return encoded.Bytes()
}
