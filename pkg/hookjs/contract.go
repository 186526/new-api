package hookjs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
)

const (
	// DefaultTimeout bounds JavaScript evaluation for one Hook call.
	DefaultTimeout = 200 * time.Millisecond
	// DefaultPoolSize is the maximum number of reusable QuickJS instantiations.
	DefaultPoolSize = 4
	// DefaultIdleTimeout reclaims an instantiation that has not been used for this long.
	DefaultIdleTimeout = 60 * time.Second
	// DefaultMemoryLimitPages limits each QuickJS instance to 64 MiB.
	DefaultMemoryLimitPages uint32 = 1024
)

var (
	// ErrRuntimeNotBundled reports that this binary was built without the QuickJS payload.
	ErrRuntimeNotBundled = errors.New("hookjs runtime not bundled")
	// ErrInvalidResult reports a script result that does not match the Hook contract.
	ErrInvalidResult = errors.New("hookjs script returned an invalid result")
)

// Hook is the interface implemented by the QuickJS-backed gateway Hook runtime.
type Hook interface {
	Request(ctx context.Context, input RequestHookInput) (RequestHookResult, error)
	Response(ctx context.Context, input ResponseHookInput) (ResponseHookResult, error)
}

// HookInfo identifies the request and the route that selected the Hook.
// JSON field names in RequestHookInput and ResponseHookInput are the script
// contract. Hook source reads __hookInput.kind, .headers, .body and .info and
// returns {action,body,model,headers,status,message}.
type HookInfo struct {
	RequestID string `json:"request_id,omitempty"`
	Model     string `json:"model,omitempty"`
	Group     string `json:"group,omitempty"`
	Path      string `json:"path,omitempty"`
	Method    string `json:"method,omitempty"`
	Stream    bool   `json:"stream"`
	HookName  string `json:"hook,omitempty"`
}

// RequestHookInput is the request-side contract. Headers use canonical
// multi-value maps. Body is nil for requests whose body is not available.
type RequestHookInput struct {
	Headers map[string][]string `json:"headers"`
	Body    json.RawMessage     `json:"body"`
	Info    HookInfo            `json:"info"`
}

// RequestHookResult describes an allowed request rewrite. An empty Action is
// accepted as ActionPass. The reject action uses Status and Message, or the
// server's default rejection status when Status is zero.
type RequestHookResult struct {
	Action  RequestAction       `json:"action,omitempty"`
	Body    json.RawMessage     `json:"body,omitempty"`
	Model   string              `json:"model,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Status  int                 `json:"status,omitempty"`
	Message string              `json:"message,omitempty"`
}

// RequestAction is the request-side script decision.
type RequestAction string

const (
	RequestActionPass    RequestAction = "pass"
	RequestActionRewrite RequestAction = "rewrite"
	RequestActionReject  RequestAction = "reject"
)

// ResponseHookInput is sent once after a complete non-streaming response or
// after the terminal frame of a stream. Incremental deltas never reach a Hook.
type ResponseHookInput struct {
	Headers    map[string][]string `json:"headers"`
	Body       json.RawMessage     `json:"body"`
	Info       HookInfo            `json:"info"`
	StatusCode int                 `json:"status_code"`
	Stream     bool                `json:"stream"`
	Terminal   string              `json:"terminal,omitempty"`
}

// ResponseHookResult describes a response rewrite. Reject is available for
// policy errors, though ordinary response Hooks normally pass or rewrite.
type ResponseHookResult struct {
	Action  ResponseAction      `json:"action,omitempty"`
	Body    json.RawMessage     `json:"body,omitempty"`
	Model   string              `json:"model,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Status  int                 `json:"status,omitempty"`
	Message string              `json:"message,omitempty"`
	Note    string              `json:"note,omitempty"`
}

// ResponseAction is the response-side script decision.
type ResponseAction string

const (
	ResponseActionPass    ResponseAction = "pass"
	ResponseActionRewrite ResponseAction = "rewrite"
	ResponseActionReject  ResponseAction = "reject"
	// ResponseActionAnnotate is the stream observation's only outcome besides
	// pass: it carries a note for the consume log and rewrites nothing.
	ResponseActionAnnotate ResponseAction = "annotate"
)

// ObserveInput is what a stream's terminal event is handed to the response
// Hook as, once the relay has parsed it. The observation is read-only: its
// answer can only pass or annotate, never rewrite the bytes already sent.
type ObserveInput struct {
	Terminal ObserveTerminal
	Info     HookInfo
}

// ObserveTerminal summarizes the end of a stream.
type ObserveTerminal struct {
	Format       string `json:"format,omitempty"`
	Status       int    `json:"status,omitempty"`
	FinishReason string `json:"finish_reason,omitempty"`
	Usage        any    `json:"usage,omitempty"`
	Truncated    bool   `json:"truncated"`
	Error        string `json:"error,omitempty"`
}

// ObserveResult is the answer to an observation: pass, or annotate with a note.
type ObserveResult struct {
	Action ResponseAction `json:"action,omitempty"`
	Note   string         `json:"note,omitempty"`
}

// ScriptCall is the complete JSON object exposed as globalThis.__hookInput.
// The kind field selects request or response. The side field repeats the
// phase so one script can implement both sides with a single function.
type ScriptCall struct {
	Kind     string              `json:"kind"`
	Side     string              `json:"side"`
	Headers  map[string][]string `json:"headers"`
	Body     json.RawMessage     `json:"body"`
	Info     HookInfo            `json:"info"`
	Status   int                 `json:"status_code,omitempty"`
	Stream   bool                `json:"stream"`
	Terminal string              `json:"terminal,omitempty"`
	// Observe carries the parsed end of a stream for a kind=="observe" call.
	Observe *ObserveTerminal `json:"observe,omitempty"`
}

// ScriptResult is the single output object read from globalThis.__hookResult.
// Action accepts pass, rewrite, or reject, plus annotate for a stream
// observation. Body must be JSON. Headers replace the corresponding map when
// present. Status and message describe a rejection; note accompanies annotate.
type ScriptResult struct {
	Action  string              `json:"action,omitempty"`
	Body    json.RawMessage     `json:"body,omitempty"`
	Model   string              `json:"model,omitempty"`
	Headers map[string][]string `json:"headers,omitempty"`
	Status  int                 `json:"status,omitempty"`
	Message string              `json:"message,omitempty"`
	Note    string              `json:"note,omitempty"`
}

func requestScriptCall(input RequestHookInput) ScriptCall {
	return ScriptCall{
		Kind:    "request",
		Side:    "request",
		Headers: input.Headers,
		Body:    input.Body,
		Info:    input.Info,
		Stream:  input.Info.Stream,
	}
}

func responseScriptCall(input ResponseHookInput) ScriptCall {
	info := input.Info
	info.Stream = input.Stream
	return ScriptCall{
		Kind:     "response",
		Side:     "response",
		Headers:  input.Headers,
		Body:     input.Body,
		Info:     info,
		Status:   input.StatusCode,
		Stream:   input.Stream,
		Terminal: input.Terminal,
	}
}

func observeScriptCall(input ObserveInput) ScriptCall {
	info := input.Info
	info.Stream = true
	terminal := input.Terminal
	return ScriptCall{
		Kind:     "observe",
		Side:     "response",
		Headers:  map[string][]string{},
		Body:     json.RawMessage(`null`),
		Info:     info,
		Status:   terminal.Status,
		Stream:   true,
		Terminal: terminal.Format,
		Observe:  &terminal,
	}
}

func encodeScriptCall(call ScriptCall) ([]byte, error) {
	if err := validateJSONValue(call.Body); err != nil {
		return nil, fmt.Errorf("hook body: %w", err)
	}
	encoded, err := json.Marshal(call)
	if err != nil {
		return nil, fmt.Errorf("encode hook input: %w", err)
	}
	return encoded, nil
}

func decodeRequestResult(encoded []byte) (RequestHookResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return RequestHookResult{}, err
	}
	if result.Action == "rewrite" && len(result.Body) == 0 && result.Model == "" && len(result.Headers) == 0 {
		return RequestHookResult{}, fmt.Errorf("%w: request rewrite has no changes", ErrInvalidResult)
	}
	return RequestHookResult{
		Action:  RequestAction(result.Action),
		Body:    result.Body,
		Model:   result.Model,
		Headers: result.Headers,
		Status:  result.Status,
		Message: result.Message,
	}, nil
}

func decodeResponseResult(encoded []byte) (ResponseHookResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return ResponseHookResult{}, err
	}
	if result.Action == "rewrite" && len(result.Body) == 0 && result.Model == "" && len(result.Headers) == 0 {
		return ResponseHookResult{}, fmt.Errorf("%w: response rewrite has no changes", ErrInvalidResult)
	}
	return ResponseHookResult{
		Action:  ResponseAction(result.Action),
		Body:    result.Body,
		Model:   result.Model,
		Headers: result.Headers,
		Status:  result.Status,
		Message: result.Message,
	}, nil
}

func decodeScriptResult(encoded []byte) (ScriptResult, error) {
	// The output is JSON regardless of how its text is encoded, and the decoder
	// reads member values as characters. A build without TextDecoder emits the
	// halves of a surrogate pair as WTF-8, so decoding before the parser keeps
	// an emoji and a plain Arabic letter apart.
	trimmed := bytes.TrimSpace(repairWTF8Surrogates(encoded))
	if len(trimmed) == 0 {
		return ScriptResult{}, fmt.Errorf("%w: empty output", ErrInvalidResult)
	}
	if !json.Valid(trimmed) {
		return ScriptResult{}, fmt.Errorf("%w: output is not JSON", ErrInvalidResult)
	}
	var result ScriptResult
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return ScriptResult{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return ScriptResult{}, fmt.Errorf("%w: multiple JSON values", ErrInvalidResult)
	} else if !errors.Is(err, io.EOF) {
		return ScriptResult{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	if result.Action == "" {
		result.Action = "pass"
	}
	switch result.Action {
	case "pass", "rewrite", "reject", "annotate":
	default:
		return ScriptResult{}, fmt.Errorf("%w: unknown action %q", ErrInvalidResult, result.Action)
	}
	if result.Action == "reject" && (result.Status < 0 || result.Status > 599) {
		return ScriptResult{}, fmt.Errorf("%w: invalid rejection status %d", ErrInvalidResult, result.Status)
	}
	if err := validateJSONValue(result.Body); err != nil {
		return ScriptResult{}, fmt.Errorf("%w: result body: %v", ErrInvalidResult, err)
	}
	return result, nil
}

// decodeObserveResult reads an observation's answer. Only pass and annotate are
// accepted: the bytes have already reached the client, so a rewrite or a
// rejection cannot be honoured and is refused rather than silently ignored.
func decodeObserveResult(encoded []byte) (ObserveResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return ObserveResult{}, err
	}
	switch result.Action {
	case "pass":
		return ObserveResult{Action: ResponseActionPass}, nil
	case "annotate":
		carriesBody := len(result.Body) > 0 && string(bytes.TrimSpace(result.Body)) != "null"
		if carriesBody || result.Model != "" || len(result.Headers) > 0 || result.Status != 0 {
			return ObserveResult{}, fmt.Errorf("%w: annotate carries no rewrite", ErrInvalidResult)
		}
		return ObserveResult{Action: ResponseActionAnnotate, Note: strings.TrimSpace(result.Note)}, nil
	default:
		return ObserveResult{}, fmt.Errorf("%w: an observation may only pass or annotate, got %q", ErrInvalidResult, result.Action)
	}
}

func validateJSONValue(value json.RawMessage) error {
	if len(bytes.TrimSpace(value)) == 0 {
		return nil
	}
	if !json.Valid(value) {
		return errors.New("must be valid JSON")
	}
	return nil
}

func cloneHeaders(headers map[string][]string) map[string][]string {
	if headers == nil {
		return nil
	}
	cloned := make(map[string][]string, len(headers))
	for name, values := range headers {
		cloned[name] = append([]string(nil), values...)
	}
	return cloned
}
