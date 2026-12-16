package jsplugin

import (
	"encoding/json"
	"strconv"
	"strings"
)

// FileReference returns the opaque ref of the index-th uploaded file in a
// multipart field. The first file keeps the historical `request_file:<field>`
// spelling; later files in the same repeated field (`image[]`, `image[]`)
// append `#<index>` so a plugin can address each of them.
func FileReference(field string, index int) string {
	if index <= 0 {
		return "request_file:" + field
	}
	return "request_file:" + field + "#" + strconv.Itoa(index)
}

// ParseFileReference resolves a ref produced by FileReference back to the
// multipart field and the zero-based file index within that field.
func ParseFileReference(ref string) (field string, index int, ok bool) {
	rest, found := strings.CutPrefix(ref, "request_file:")
	if !found || rest == "" {
		return "", 0, false
	}
	field, suffix, hasIndex := strings.Cut(rest, "#")
	if field == "" {
		return "", 0, false
	}
	if !hasIndex {
		return field, 0, true
	}
	parsed, err := strconv.Atoi(suffix)
	if err != nil || parsed < 0 || strconv.Itoa(parsed) != suffix {
		return "", 0, false
	}
	return field, parsed, true
}

// RouteRequestContext is the canonical request view exposed to declarative
// routing hooks. RequestBody contains decoded JSON or multipart text fields;
// raw binary and multipart file bytes remain host-owned.
type RouteRequestContext struct {
	Path        string              `json:"path"`
	Method      string              `json:"method"`
	Params      map[string]string   `json:"params"`
	Query       map[string][]string `json:"query"`
	Body        any                 `json:"body"`
	Files       []map[string]any    `json:"-"`
	RequestBody any                 `json:"-"`
	// BodyText is the JSON body as the client sent it, which JSValueFor
	// gives to plugins that preserve JSON order; Body stays the Go value the
	// host reads. Body storage never changes these bytes, which the engine
	// parses in place.
	BodyText json.RawMessage `json:"-"`
}

// JSValue shares the request with hooks without copying it: the engine never
// writes JavaScript changes back into Go values, so the request must only stay
// unchanged while a hook runs. Missing params and query still reach hooks as
// empty objects rather than null.
func (r RouteRequestContext) JSValue() map[string]any {
	params, query := r.Params, r.Query
	if params == nil {
		params = map[string]string{}
	}
	if query == nil {
		query = map[string][]string{}
	}
	return map[string]any{
		"path":   r.Path,
		"method": r.Method,
		"params": params,
		"query":  query,
		"body":   r.Body,
	}
}

// JSValueFor is JSValue for the decode hooks of the plugin meta describes. A
// plugin that preserves JSON order receives a JSON body as its text, which the
// engine parses in place, members in the client's order: a decoder reads the
// body, so it is parsed for every call.
func (r RouteRequestContext) JSValueFor(meta Meta) map[string]any {
	value := r.JSValue()
	if len(r.BodyText) > 0 && meta.PreservesJSONOrder() {
		value["body"] = map[string]any{"kind": string(BodyJSON), "value": RawJSON(r.BodyText)}
	}
	return value
}

type ProtocolRequestContext struct {
	RouteRequestContext
	Protocol  string `json:"protocol"`
	Operation string `json:"operation"`
	Model     string `json:"model"`
	// UpstreamModel is the declared machine identity when Model is a
	// channel-mapping alias; empty otherwise. Decode hooks that key rate
	// tables or request shaping by model must use it over Model.
	UpstreamModel string `json:"upstreamModel,omitempty"`
	Stream        bool   `json:"stream"`
}

func (p ProtocolRequestContext) JSValue() map[string]any {
	return p.withProtocol(p.RouteRequestContext.JSValue())
}

// JSValueFor is RouteRequestContext.JSValueFor with the protocol fields.
func (p ProtocolRequestContext) JSValueFor(meta Meta) map[string]any {
	return p.withProtocol(p.RouteRequestContext.JSValueFor(meta))
}

func (p ProtocolRequestContext) withProtocol(value map[string]any) map[string]any {
	value["protocol"] = p.Protocol
	value["operation"] = p.Operation
	value["model"] = p.Model
	if p.UpstreamModel != "" {
		value["upstreamModel"] = p.UpstreamModel
	}
	value["stream"] = p.Stream
	return value
}
