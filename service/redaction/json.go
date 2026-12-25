package redaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"strings"
	"unicode/utf8"
)

const MaxBodyBytes = 8 << 20

// MaxScanBytes bounds the text one session scans in total; find stops with
// ErrLimit once the running sum would exceed it. It shares MaxBodyBytes' value
// so that a body small enough to read is always small enough to scan, and the
// two move together. The same value also caps HTTP response bodies and SSE
// events, which do not feed this budget.
const MaxScanBytes = MaxBodyBytes

var ErrSensitiveURL = errors.New("fetch target contains protected data")

type Format string

const (
	Chat      Format = "chat"
	Responses Format = "responses"
	Claude    Format = "claude"
	Gemini    Format = "gemini"
	Search    Format = "search"
	Fetch     Format = "fetch"
)

type scope uint8

const (
	noScope scope = iota
	userScope
	toolScope
	systemScope
	toolPayloadScope
	assistantScope
	toolDefinitionScope
	toolSchemaMapScope
)

// RewriteJSON redacts a request body without a detector.
func (s *Session) RewriteJSON(raw []byte, format Format) ([]byte, error) {
	return s.RewriteJSONContext(context.Background(), raw, format)
}

// RewriteJSONContext redacts a request body and hands the texts that change to
// the installed detector. Without a detector it walks the body once.
func (s *Session) RewriteJSONContext(ctx context.Context, raw []byte, format Format) ([]byte, error) {
	switch format {
	case Chat, Responses, Claude, Gemini, Search, Fetch:
	default:
		return nil, ErrInvalidDocument
	}
	if len(raw) > MaxBodyBytes {
		return nil, ErrLimit
	}
	if !utf8.Valid(raw) {
		return nil, ErrInvalidDocument
	}
	if err := validateJSONFields(raw); err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil || document == nil || decoder.Decode(new(any)) != io.EOF {
		return nil, ErrInvalidDocument
	}
	if format == Fetch {
		target, ok := document["url"].(string)
		if !ok {
			return nil, ErrInvalidDocument
		}
		if err := s.checkFetchURL(target); err != nil {
			return nil, err
		}
		for field, value := range document {
			if field == "url" {
				continue
			}
			if err := s.checkUnchangedToolField(field, value); err != nil {
				return nil, err
			}
		}
		return raw, nil
	}
	if s.detectors != nil {
		return s.rewriteDetected(ctx, raw, document, format)
	}
	rewritten, err := s.walkNode(document, format, noScope, "", 0)
	if err != nil {
		return nil, err
	}
	return s.finishRewritten(raw, rewritten, format)
}

// dropRewrittenSafeguards removes the top-level Anthropic safeguards member
// once the body has been rewritten. That member describes the client's own
// tool calls, which the rewritten text no longer matches, so forwarding it
// would describe a request the upstream never receives. A body left unchanged
// keeps it byte for byte. The anthropic-beta header is not touched: Claude
// Code reads the feature flag there regardless of the body.
func dropRewrittenSafeguards(document map[string]any, format Format) {
	if format != Claude {
		return
	}
	delete(document, "safeguards")
}

func (s *Session) walkNode(node any, format Format, active scope, key string, depth int) (any, error) {
	if depth > 80 {
		return nil, ErrLimit
	}
	switch value := node.(type) {
	case string:
		if s.enabled(active) {
			return s.Redact(value)
		}
		if format == Search && active == noScope {
			return value, s.checkUnchangedToolValue(value)
		}
	case json.Number:
		if format == Search {
			return value, s.checkUnchangedToolValue(value)
		}
	case []any:
		for i, item := range value {
			result, err := s.walkNode(item, format, active, key, depth+1)
			if err != nil {
				return nil, err
			}
			value[i] = result
		}
	case map[string]any:
		if format != Gemini || (key != "" && key != "requests" && key != "request") || active == toolScope {
			active = objectScope(value, active)
		}
		for field, item := range value {
			if format == Search {
				if err := s.checkUnchangedToolValue(field); err != nil {
					return nil, err
				}
			}
			folded := strings.ToLower(field)
			next := fieldScope(format, active, key, folded)
			if next == toolScope && (folded == "arguments" || folded == "output" || folded == "input") {
				if text, ok := item.(string); ok && !isDetectorMarker(text) && json.Valid([]byte(text)) && (strings.HasPrefix(strings.TrimSpace(text), "{") || strings.HasPrefix(strings.TrimSpace(text), "[")) {
					if collector := s.collector; collector != nil && collector.collecting {
						result, err := s.collectEmbedded(collector, text, format, depth+1)
						if err != nil {
							return nil, err
						}
						value[field] = result
						continue
					}
					result, err := s.rewriteEmbedded(text, format, depth+1)
					if err != nil {
						return nil, err
					}
					if collector := s.collector; collector != nil {
						result, err = collector.embeddedText(text, result)
						if err != nil {
							return nil, err
						}
					}
					value[field] = result
					continue
				}
			}
			result, err := s.walkNode(item, format, next, folded, depth+1)
			if err != nil {
				return nil, err
			}
			value[field] = result
		}
	}
	return node, nil
}

func (s *Session) rewriteEmbedded(text string, format Format, depth int) (string, error) {
	if !s.enabled(toolScope) {
		return text, nil
	}
	if len(text) > MaxScanBytes-s.scanned {
		return "", ErrLimit
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var object any
	if err := decoder.Decode(&object); err != nil {
		return "", ErrInvalidDocument
	}
	return s.encodeWalked(s.walkNode(object, format, toolScope, "arguments", depth))
}

// collectEmbedded is the collecting walk of an embedded tool payload: it is
// charged once and keeps the walk's markers, which the applying walk hands
// back here to encode its result.
func (s *Session) collectEmbedded(collector *detectorCollector, text string, format Format, depth int) (string, error) {
	if !s.enabled(toolScope) {
		if !s.chargeScan(text) {
			return "", ErrLimit
		}
		return collector.record(text), nil
	}
	if !s.chargeScan(text) {
		return "", ErrLimit
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var object any
	if err := decoder.Decode(&object); err != nil {
		return "", ErrInvalidDocument
	}
	return s.encodeWalked(s.walkNode(object, format, toolScope, "arguments", depth))
}

// encodeWalked marshals a walked embedded payload, keeping the markers a
// collecting walk left as they are.
func (s *Session) encodeWalked(walked any, err error) (string, error) {
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(walked)
	if err != nil {
		return "", ErrInvalidDocument
	}
	return string(encoded), nil
}

func (s *Session) checkUnchangedToolField(key string, value any) error {
	if err := s.checkUnchangedToolValue(key); err != nil {
		return err
	}
	return s.checkUnchangedToolValue(value)
}

func (s *Session) checkUnchangedToolValue(value any) error {
	switch value := value.(type) {
	case string:
		matched, err := s.Matches(value)
		if err != nil {
			return err
		}
		if matched {
			return ErrInvalidDocument
		}
	case json.Number:
		return s.checkUnchangedToolValue(value.String())
	case []any:
		for _, child := range value {
			if err := s.checkUnchangedToolValue(child); err != nil {
				return err
			}
		}
	case map[string]any:
		for key, child := range value {
			if err := s.checkUnchangedToolField(key, child); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Session) checkFetchURL(target string) error {
	parsed, err := url.Parse(target)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Hostname() == "" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return ErrInvalidDocument
	}
	if parsed.RawQuery != "" {
		// Query decoders interpret '+' as a space; path decoders do not.
		query := strings.ReplaceAll(parsed.RawQuery, "+", " ")
		if query != parsed.RawQuery {
			if err := s.CheckURLComponent(query); err != nil {
				return err
			}
		}
	}
	return s.CheckURLComponent(target)
}

func (s *Session) CheckURLComponent(target string) error {
	const maxEscapes = 4
	for depth := 0; ; depth++ {
		matched, err := s.Matches(target)
		if err != nil {
			return err
		}
		if matched {
			return ErrSensitiveURL
		}
		if !strings.Contains(target, "%") {
			return nil
		}
		if depth == maxEscapes {
			return ErrLimit
		}
		decoded, err := url.PathUnescape(target)
		if err != nil {
			return ErrInvalidDocument
		}
		target = decoded
	}
}

func objectScope(value map[string]any, active scope) scope {
	if active == toolScope || active == systemScope || active == toolDefinitionScope || active == toolSchemaMapScope {
		return active
	}
	var role, tag string
	for field, item := range value {
		switch strings.ToLower(field) {
		case "role":
			role, _ = item.(string)
		case "type":
			tag, _ = item.(string)
		}
	}
	if tag == "tool_use" || tag == "tool_result" || tag == "function_call" || tag == "function_call_output" {
		return toolScope
	}
	switch role {
	case "user":
		return userScope
	case "tool", "function":
		return toolScope
	case "system", "developer":
		return systemScope
	case "assistant", "model":
		return assistantScope
	}
	return active
}

// isToolDefinitionNameMapKey reports the schema keywords whose object maps
// caller-chosen names to subschemas. The names are data, not keywords, so the
// map must not be matched against the contract keys.
func isToolDefinitionNameMapKey(field string) bool {
	switch field {
	case "properties", "$defs", "definitions", "patternproperties", "dependentschemas":
		return true
	}
	return false
}

// isToolDefinitionContractKey reports the tool-definition keys that are shared
// verbatim between the caller and the tool executor. Rewriting any of them
// breaks the call, so they are neither redacted nor descended into.
func isToolDefinitionContractKey(field string) bool {
	switch field {
	case "name", "title", "$id", "$ref", "$schema",
		"type", "format", "pattern",
		"required", "enum", "const", "default", "examples",
		"deprecated", "readonly", "writeonly",
		"id", "$anchor", "$dynamicref", "$dynamicanchor", "$vocabulary",
		"dependentrequired", "dependencies", "discriminator", "allowedfunctionnames":
		// These carry identifier values, not free text: rewriting one makes the
		// schema reference an attribute, function or definition that does not
		// exist. A draft-04 "dependencies" value may also carry a subschema; it
		// is left unredacted on purpose, because keeping its names in step with
		// the rest of the schema matters more than redacting that rare case.
		return true
	}
	return false
}

func fieldScope(format Format, active scope, parent, field string) scope {
	if format == Search {
		if parent == "" {
			switch field {
			case "query", "q", "text_query", "search_query":
				return userScope
			}
		}
		if parent == "search_query" && field == "q" {
			return userScope
		}
		return noScope
	}
	if active == toolSchemaMapScope {
		return toolDefinitionScope
	}
	if active == toolDefinitionScope {
		if isToolDefinitionNameMapKey(field) {
			return toolSchemaMapScope
		}
		if isToolDefinitionContractKey(field) {
			return noScope
		}
		// Everything else descends: JSON Schema keeps growing container
		// keywords, and the identifiers that must stay verbatim are exactly the
		// contract keys above. Map keys are never rewritten, so property names
		// and $defs names survive even when they carry PII.
		return toolDefinitionScope
	}
	if active == toolPayloadScope {
		return toolPayloadScope
	}
	if active == toolScope {
		switch parent {
		case "arguments", "response", "input":
			return toolScope
		case "functioncall", "function_call", "functionresponse", "function_response":
			if format == Gemini {
				switch field {
				case "args", "response":
					return toolPayloadScope
				}
				switch field {
				case "id", "name", "willcontinue", "will_continue", "scheduling":
					return noScope
				}
			}
		}
	}
	if active == toolScope {
		switch field {
		case "id", "type", "role", "name", "call_id", "tool_use_id", "index":
			return noScope
		default:
			return toolScope
		}
	}
	switch field {
	case "system", "instructions", "systeminstruction", "system_instruction":
		return systemScope
	case "functions":
		// The legacy OpenAI functions[] array only exists at the request root.
		// A same-named key deeper in the body is ordinary payload, not a tool
		// definition, so it must not acquire the definition contract.
		if parent == "" {
			return toolDefinitionScope
		}
	case "tools", "tool_config", "toolconfig", "functiondeclarations", "function_declarations":
		return toolDefinitionScope
	case "tool_calls", "function_call", "functioncall", "functionresponse", "function_call_output", "function_response", "arguments", "tool_result":
		return toolScope
	case "input":
		if active == systemScope {
			return active
		}
		if format == Responses {
			return userScope
		}
	case "contents":
		if format == Gemini && (parent == "" || parent == "requests" || parent == "request") {
			return userScope
		}
	case "text", "content", "parts", "output_text":
		return active
	}
	return noScope
}

func (s *Session) enabled(active scope) bool {
	switch active {
	case userScope:
		return s.policy.scopes.UserMessages
	case toolScope, toolPayloadScope:
		return s.policy.scopes.ToolIO
	case systemScope:
		return s.policy.scopes.SystemPrompt
	case assistantScope:
		return s.policy.scopes.AssistantMessages
	case toolDefinitionScope:
		return s.policy.scopes.ToolDefinitions
	}
	return false
}
