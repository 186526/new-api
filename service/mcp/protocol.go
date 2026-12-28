package mcp

import (
	"bytes"
	"encoding/json"
	"unicode/utf8"
)

const (
	ParseError     = -32700
	InvalidRequest = -32600
	MethodNotFound = -32601
	InvalidParams  = -32602
	InternalError  = -32603
)

const jsonRPCVersion = "2.0"

// Request preserves the client's ID number or string without converting it.
type Request struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type Response struct {
	Version string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *Error          `json:"error,omitempty"`
}

func ParseRequest(body []byte) (Request, *Error) {
	if !utf8.Valid(body) || !json.Valid(body) {
		return Request{}, &Error{ParseError, "Parse error"}
	}
	// Struct decoding matches keys case-insensitively. JSON-RPC reserves
	// lowercase field names and separates requests from responses.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil || !validID(fields["id"]) {
		return Request{}, &Error{InvalidRequest, "Invalid Request"}
	}
	request := Request{ID: fields["id"], Params: fields["params"]}
	if fields["result"] != nil || fields["error"] != nil ||
		json.Unmarshal(fields["jsonrpc"], &request.Version) != nil || request.Version != jsonRPCVersion ||
		json.Unmarshal(fields["method"], &request.Method) != nil || request.Method == "" {
		return request, &Error{InvalidRequest, "Invalid Request"}
	}
	return request, nil
}

func validID(id json.RawMessage) bool {
	if len(id) == 0 || id[0] == '"' {
		return true
	}
	first := id[0]
	return (first == '-' || first >= '0' && first <= '9') && !bytes.ContainsAny(id, ".eE")
}

func (request Request) Success(result any) Response {
	return Response{Version: jsonRPCVersion, ID: request.ID, Result: result}
}

func (request Request) Failure(rpcError *Error) Response {
	return Response{Version: jsonRPCVersion, ID: request.ID, Error: rpcError}
}

// ProtocolVersionContextKey is where the controller puts the version a call is
// answered under, so the executor can decide whether the result carries
// structured content.
const ProtocolVersionContextKey = "mcp_protocol_version"

const (
	ProtocolVersionHeader  = "MCP-Protocol-Version"
	LatestProtocolVersion  = "2025-11-25"
	DefaultProtocolVersion = "2025-03-26"
)

func SupportsProtocolVersion(version string) bool {
	switch version {
	case LatestProtocolVersion, "2025-06-18", DefaultProtocolVersion:
		return true
	default:
		return false
	}
}

func ProtocolVersion(requested string) string {
	if SupportsProtocolVersion(requested) {
		return requested
	}
	return LatestProtocolVersion
}

// NegotiatedVersion is the version one request is answered under. A request that
// names a version it asked for is answered under that version; one that names
// none, or one this server does not speak, falls back to DefaultProtocolVersion.
//
// The fallback is the older version on purpose: a client that did not state a
// version has not said it reads what a later one adds, and answering with the
// older shape is what every client that predates the addition can read.
func NegotiatedVersion(header string) string {
	if SupportsProtocolVersion(header) {
		return header
	}
	return DefaultProtocolVersion
}

// SupportsStructuredResults reports whether the version has outputSchema on a
// tool and structuredContent in a result, which 2025-06-18 added.
func SupportsStructuredResults(version string) bool {
	return version == "2025-06-18" || version == LatestProtocolVersion
}
