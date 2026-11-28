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
	var request Request
	if err := json.Unmarshal(body, &request); err != nil || !validID(request.ID) {
		return Request{}, &Error{InvalidRequest, "Invalid Request"}
	}
	if request.Version != jsonRPCVersion || request.Method == "" {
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
