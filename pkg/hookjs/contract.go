package hookjs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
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
	// Read-only request facts: the token that paid for the request and the
	// size of the text it carried.
	TokenGroup   string `json:"token_group,omitempty"`
	TokenID      int    `json:"token_id,omitempty"`
	HasTools     bool   `json:"has_tools"`
	ContextChars int    `json:"context_chars"`
	// Read-only request shape: the protocol the route relays, whether the body
	// carried images or audio, the tool names it declared and the token's name.
	Protocol  string   `json:"protocol,omitempty"`
	HasImages bool     `json:"has_images"`
	HasAudio  bool     `json:"has_audio"`
	ToolNames []string `json:"tool_names,omitempty"`
	TokenName string   `json:"token_name,omitempty"`
}

// RequestHookInput is the request-side contract. Headers use canonical
// multi-value maps. Body is nil for requests whose body is not available.
type RequestHookInput struct {
	Headers map[string][]string `json:"headers"`
	Body    json.RawMessage     `json:"body"`
	Info    HookInfo            `json:"info"`
	// ScopeLevel says whether the answering script belongs to the administrator
	// (global) or to a user, so the host applies the matching capability.
	ScopeLevel ScopeLevel `json:"scope,omitempty"`
	// Config is the administrator's read-only JSON exposed as __hookConfig.
	Config json.RawMessage `json:"config,omitempty"`
	// Policy carries the classifier state a policy override may read: whether
	// the global classifier is enabled and whether the request declared tools.
	Policy *HookPolicyState `json:"policy,omitempty"`
}

// HookPolicyState is the gateway policy a script may read before overriding it.
type HookPolicyState struct {
	SafeguardEnabled bool `json:"safeguard_enabled"`
	HasTools         bool `json:"has_tools"`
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
	// Routing hints narrow the channel a request may reach without naming a
	// channel: a preferred model or group and tag/exclusion filters.
	PreferModel     string   `json:"prefer_model,omitempty"`
	PreferGroup     string   `json:"prefer_group,omitempty"`
	ChannelTags     []string `json:"channel_tags,omitempty"`
	ExcludeChannels []int    `json:"exclude_channels,omitempty"`
	// Policy overrides gateway behaviour for this attempt only.
	Policy *PolicyOverride `json:"policy,omitempty"`
}

// PolicyOverride is a request-scoped change to the gateway's own policies.
// Safeguard forces or skips the tool-call classifier; MaxRetries and TimeoutMs
// tighten the retry count and the upstream timeout.
type PolicyOverride struct {
	Safeguard  string `json:"safeguard,omitempty"`
	MaxRetries *int   `json:"max_retries,omitempty"`
	TimeoutMs  *int   `json:"timeout_ms,omitempty"`
}

// RequestAction is the request-side script decision.
type RequestAction string

const (
	RequestActionPass    RequestAction = "pass"
	RequestActionRewrite RequestAction = "rewrite"
	RequestActionReject  RequestAction = "reject"
	// RequestActionRespond answers the client from the gateway with a complete
	// protocol body and never selects a channel.
	RequestActionRespond RequestAction = "respond"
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
	// ScopeLevel lets the host apply the matching capability to a user script.
	ScopeLevel ScopeLevel `json:"scope,omitempty"`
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
	Terminal   ObserveTerminal
	Info       HookInfo
	ScopeLevel ScopeLevel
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
	Action ResponseAction    `json:"action,omitempty"`
	Note   string            `json:"note,omitempty"`
	Tags   map[string]string `json:"tags,omitempty"`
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
	// Items carries the request strings a kind=="redact" call may locate spans
	// in. The script answers only spans; the host replaces the text.
	Items []RedactItem `json:"items,omitempty"`
	// Scope says whether the administrator or a user owns the answering script.
	ScopeLevel ScopeLevel `json:"scope,omitempty"`
	// Config and Policy carry the administrator's read-only JSON and the
	// gateway policy a request Hook may consult.
	Config json.RawMessage  `json:"config,omitempty"`
	Policy *HookPolicyState `json:"policy,omitempty"`
	// TargetMap and HeaderNames describe the outbound request an
	// upstream_request call may change; Upstream describes a failed attempt an
	// upstream_error call may classify.
	TargetMap   map[string]string   `json:"target,omitempty"`
	HeaderNames []string            `json:"header_names,omitempty"`
	Upstream    *upstreamErrorFacts `json:"upstream,omitempty"`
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
	Tags    map[string]string   `json:"tags,omitempty"`
	// Routing hints and policy overrides of a request answer.
	PreferModel     string          `json:"prefer_model,omitempty"`
	PreferGroup     string          `json:"prefer_group,omitempty"`
	ChannelTags     []string        `json:"channel_tags,omitempty"`
	ExcludeChannels []int           `json:"exclude_channels,omitempty"`
	Policy          *PolicyOverride `json:"policy,omitempty"`
	// Matches is the answer to a kind=="redact" call: spans in UTF-16 code
	// units over the item the ID names. MatchesFrom names the kind the spans
	// belong to, so a merge can tell a user script's spans from a global one.
	Matches     []RedactMatch `json:"matches,omitempty"`
	MatchesFrom string        `json:"matches_from,omitempty"`
	// TargetMap is the address an upstream_request answer asks for.
	TargetMap map[string]string `json:"target,omitempty"`
}

// RedactItem is one request string a redaction script may locate spans in.
// Offsets in the answer are UTF-16 code units, which is what JavaScript counts.
type RedactItem struct {
	ID    int    `json:"id"`
	Scope string `json:"scope"`
	Path  string `json:"path"`
	Text  string `json:"text"`
}

// RedactMatch is one span a redaction script reports. Start is inclusive and
// End exclusive.
type RedactMatch struct {
	ID         int    `json:"id"`
	Start      int    `json:"start"`
	End        int    `json:"end"`
	Label      string `json:"label"`
	Restorable bool   `json:"restorable,omitempty"`
}

// RedactHookInput is what one redaction call carries.
type RedactHookInput struct {
	Items []RedactItem
	Info  HookInfo
}

// UpstreamErrorInput is what the administrator's kind=="upstream_error" call
// carries: the attempt's target path, model and channel, the upstream status
// and a bounded excerpt of the answer the relay refused.
type UpstreamErrorInput struct {
	Info       HookInfo `json:"info"`
	ChannelId  int      `json:"channel_id,omitempty"`
	Upstream   string   `json:"upstream,omitempty"`
	StatusCode int      `json:"status_code"`
	Body       string   `json:"body,omitempty"`
}

// UpstreamErrorAction is the relay's decision after the error Hook answered.
type UpstreamErrorAction string

const (
	UpstreamErrorRetry UpstreamErrorAction = "retry"
	UpstreamErrorPass  UpstreamErrorAction = "pass"
	UpstreamErrorFail  UpstreamErrorAction = "fail"
)

// UpstreamErrorResult is the upstream_error answer: retry the attempt on
// another channel, pass the error unchanged, or fail with a rewritten message.
type UpstreamErrorResult struct {
	Action  UpstreamErrorAction `json:"action"`
	Message string              `json:"message,omitempty"`
}

// UpstreamRequestInput is what a kind=="upstream_request" call may change on the
// request about to be sent: the target path and method, the names of the
// headers that will be sent (never their values, and never the credentials) and
// the body. The host applies only the body and appended X-* headers.
type UpstreamRequestInput struct {
	Info        HookInfo          `json:"info"`
	TargetMap   map[string]string `json:"target,omitempty"`
	HeaderNames []string          `json:"header_names,omitempty"`
	Body        json.RawMessage   `json:"body,omitempty"`
}

// UpstreamRequestResult is the upstream_request answer. Body, the X-* members
// of Headers and the path and query of Target are applied; the scheme, the host
// and every credential header stay as the Go layer wrote them.
type UpstreamRequestResult struct {
	Action    RequestAction       `json:"action,omitempty"`
	Body      json.RawMessage     `json:"body,omitempty"`
	Headers   map[string][]string `json:"headers,omitempty"`
	TargetMap map[string]string   `json:"target,omitempty"`
}

func requestScriptCall(input RequestHookInput) ScriptCall {
	config := input.Config
	if !json.Valid(config) {
		config = nil
	}
	return ScriptCall{
		Kind:       "request",
		Side:       "request",
		Headers:    input.Headers,
		Body:       input.Body,
		Info:       input.Info,
		Stream:     input.Info.Stream,
		ScopeLevel: input.ScopeLevel,
		Config:     config,
		Policy:     input.Policy,
	}
}

func responseScriptCall(input ResponseHookInput) ScriptCall {
	info := input.Info
	info.Stream = input.Stream
	return ScriptCall{
		Kind:       "response",
		Side:       "response",
		Headers:    input.Headers,
		Body:       input.Body,
		Info:       info,
		Status:     input.StatusCode,
		Stream:     input.Stream,
		Terminal:   input.Terminal,
		ScopeLevel: input.ScopeLevel,
	}
}

func observeScriptCall(input ObserveInput) ScriptCall {
	info := input.Info
	info.Stream = true
	terminal := input.Terminal
	return ScriptCall{
		Kind:       "observe",
		Side:       "response",
		Headers:    map[string][]string{},
		Body:       json.RawMessage(`null`),
		Info:       info,
		Status:     terminal.Status,
		Stream:     true,
		Terminal:   terminal.Format,
		Observe:    &terminal,
		ScopeLevel: input.ScopeLevel,
	}
}

func redactScriptCall(input RedactHookInput) ScriptCall {
	return ScriptCall{
		Kind:       "redact",
		Side:       "request",
		Body:       json.RawMessage(`null`),
		Info:       input.Info,
		Items:      input.Items,
		ScopeLevel: ScopeUser,
	}
}

func upstreamRequestScriptCall(input UpstreamRequestInput) ScriptCall {
	info := input.Info
	return ScriptCall{
		Kind:        "upstream_request",
		Side:        "request",
		Headers:     map[string][]string{},
		Body:        input.Body,
		Info:        info,
		ScopeLevel:  ScopeGlobal,
		TargetMap:   input.TargetMap,
		HeaderNames: input.HeaderNames,
	}
}

func upstreamErrorScriptCall(input UpstreamErrorInput) ScriptCall {
	info := input.Info
	return ScriptCall{
		Kind:       "upstream_error",
		Side:       "response",
		Headers:    map[string][]string{},
		Body:       json.RawMessage(`null`),
		Info:       info,
		Status:     input.StatusCode,
		ScopeLevel: ScopeGlobal,
		Upstream: &upstreamErrorFacts{
			ChannelId: input.ChannelId,
			Target:    input.Upstream,
			Status:    input.StatusCode,
			Body:      input.Body,
		},
	}
}

// upstreamErrorFacts is the upstream_error member of the call.
type upstreamErrorFacts struct {
	ChannelId int    `json:"channel_id,omitempty"`
	Target    string `json:"target,omitempty"`
	Status    int    `json:"status_code"`
	Body      string `json:"body,omitempty"`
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
		Action:          RequestAction(result.Action),
		Body:            result.Body,
		Model:           result.Model,
		Headers:         result.Headers,
		Status:          result.Status,
		Message:         result.Message,
		PreferModel:     strings.TrimSpace(result.PreferModel),
		PreferGroup:     strings.TrimSpace(result.PreferGroup),
		ChannelTags:     normalizeRoutingTags(result.ChannelTags),
		ExcludeChannels: normalizeExcludeChannels(result.ExcludeChannels),
		Policy:          normalizePolicyOverride(result.Policy),
	}, nil
}

func decodeResponseResult(encoded []byte) (ResponseHookResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return ResponseHookResult{}, err
	}
	switch result.Action {
	case "reject":
		if result.Status < 400 || result.Status > 499 {
			return ResponseHookResult{}, fmt.Errorf("%w: a response rejection answers 4xx, got %d", ErrInvalidResult, result.Status)
		}
	case "respond", "annotate":
		return ResponseHookResult{}, fmt.Errorf("%w: a response hook cannot answer %q", ErrInvalidResult, result.Action)
	default:
		if result.Action == "rewrite" && len(result.Body) == 0 && result.Model == "" && len(result.Headers) == 0 {
			return ResponseHookResult{}, fmt.Errorf("%w: response rewrite has no changes", ErrInvalidResult)
		}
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

// decodeRedactResult reads a redaction answer. The script may only report
// spans: a rewrite, rejection, header or status is refused, so nothing a script
// returns can change the text, the request body or the request headers.
func decodeRedactResult(encoded []byte) ([]RedactMatch, error) {
	trimmed := bytes.TrimSpace(repairWTF8Surrogates(encoded))
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty output", ErrInvalidResult)
	}
	if !json.Valid(trimmed) {
		return nil, fmt.Errorf("%w: output is not JSON", ErrInvalidResult)
	}
	var result ScriptResult
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return nil, fmt.Errorf("%w: multiple JSON values", ErrInvalidResult)
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	if result.Action != "" || carriesBody(result.Body) || result.Model != "" || len(result.Headers) > 0 || result.Status != 0 || result.Message != "" || result.Note != "" || len(result.Tags) > 0 || result.PreferModel != "" || result.PreferGroup != "" || len(result.ChannelTags) > 0 || len(result.ExcludeChannels) > 0 || result.Policy != nil {
		return nil, fmt.Errorf("%w: a redaction script may only answer matches", ErrInvalidResult)
	}
	return result.Matches, nil
}

// decodeUpstreamRequestResult reads an upstream_request answer. Only the body
// and appended X-* headers are ever applied, so any other member is refused
// rather than half honoured.
func decodeUpstreamRequestResult(encoded []byte) (UpstreamRequestResult, error) {
	result, err := decodeScriptResult(encoded)
	if err != nil {
		return UpstreamRequestResult{}, err
	}
	switch result.Action {
	case "pass":
		return UpstreamRequestResult{Action: RequestActionPass}, nil
	case "rewrite":
	default:
		return UpstreamRequestResult{}, fmt.Errorf("%w: an upstream request hook may only pass or rewrite, got %q", ErrInvalidResult, result.Action)
	}
	if result.Model != "" || result.Status != 0 || result.Message != "" || result.Note != "" || len(result.Tags) > 0 || result.PreferModel != "" || result.PreferGroup != "" || len(result.ChannelTags) > 0 || len(result.ExcludeChannels) > 0 || result.Policy != nil {
		return UpstreamRequestResult{}, fmt.Errorf("%w: an upstream request hook may change only body, X-* headers and target", ErrInvalidResult)
	}
	target, err := upstreamTarget(result.TargetMap)
	if err != nil {
		return UpstreamRequestResult{}, err
	}
	if !carriesBody(result.Body) && len(result.Headers) == 0 && len(target) == 0 {
		return UpstreamRequestResult{}, fmt.Errorf("%w: upstream request rewrite has no changes", ErrInvalidResult)
	}
	headers := make(map[string][]string, len(result.Headers))
	for name, values := range result.Headers {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "x-") || isCredentialHeader(name) {
			return UpstreamRequestResult{}, fmt.Errorf("%w: upstream request header %q is not an X-* header", ErrInvalidResult, name)
		}
		headers[name] = values
	}
	body := result.Body
	if carriesBody(body) && len(body) > SyntheticBodyLimit {
		return UpstreamRequestResult{}, fmt.Errorf("%w: upstream request body exceeds 1 MiB", ErrInvalidResult)
	}
	return UpstreamRequestResult{Action: RequestActionRewrite, Body: body, Headers: headers, TargetMap: target}, nil
}

// upstreamTarget keeps the address members a script may change. The scheme,
// host and method are the Go layer's, because the request already carries the
// channel's credentials and must reach the host that issued them.
func upstreamTarget(target map[string]string) (map[string]string, error) {
	if len(target) == 0 {
		return nil, nil
	}
	kept := make(map[string]string, len(target))
	for key, value := range target {
		switch key {
		case "path", "query":
			kept[key] = value
		default:
			return nil, fmt.Errorf("%w: an upstream request target may change only path and query, got %q", ErrInvalidResult, key)
		}
	}
	return kept, nil
}

// credentialHeaderPrefixes names the headers the Go layer keeps and a script
// never changes: sending them from a script would let a channel binding
// impersonate the gateway's own credentials.
var credentialHeaderPrefixes = []string{"authorization", "x-api-key", "api-key", "proxy-authorization", "x-forwarded-", "x-real-ip", "host", "cookie"}

func isCredentialHeader(name string) bool {
	lowered := strings.ToLower(strings.TrimSpace(name))
	for _, prefix := range credentialHeaderPrefixes {
		if strings.HasPrefix(lowered, prefix) {
			return true
		}
	}
	return false
}

// IsCredentialHeader reports whether the Go layer owns a header, so the
// upstream_request input omits its value.
func IsCredentialHeader(name string) bool {
	return isCredentialHeader(name)
}

// decodeUpstreamErrorResult reads an upstream_error answer.
func decodeUpstreamErrorResult(encoded []byte) (UpstreamErrorResult, error) {
	var result struct {
		Action  string `json:"action,omitempty"`
		Message string `json:"message,omitempty"`
	}
	trimmed := bytes.TrimSpace(repairWTF8Surrogates(encoded))
	if len(trimmed) == 0 {
		return UpstreamErrorResult{}, fmt.Errorf("%w: empty output", ErrInvalidResult)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&result); err != nil {
		return UpstreamErrorResult{}, fmt.Errorf("%w: %v", ErrInvalidResult, err)
	}
	switch result.Action {
	case "", "pass":
		return UpstreamErrorResult{Action: UpstreamErrorPass}, nil
	case "retry":
		return UpstreamErrorResult{Action: UpstreamErrorRetry}, nil
	case "fail":
		message := strings.TrimSpace(result.Message)
		if message == "" || len([]rune(message)) > 512 {
			return UpstreamErrorResult{}, fmt.Errorf("%w: an upstream error fail needs a message of at most 512 characters", ErrInvalidResult)
		}
		return UpstreamErrorResult{Action: UpstreamErrorFail, Message: message}, nil
	default:
		return UpstreamErrorResult{}, fmt.Errorf("%w: unknown upstream error action %q", ErrInvalidResult, result.Action)
	}
}

func carriesBody(body json.RawMessage) bool {
	trimmed := bytes.TrimSpace(body)
	return len(trimmed) > 0 && string(trimmed) != "null"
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
	case "pass", "rewrite", "reject", "respond", "annotate":
	default:
		return ScriptResult{}, fmt.Errorf("%w: unknown action %q", ErrInvalidResult, result.Action)
	}
	if result.Action == "respond" && !carriesBody(result.Body) {
		return ScriptResult{}, fmt.Errorf("%w: respond carries no body", ErrInvalidResult)
	}
	if result.Action == "respond" && result.Status != 0 && result.Status != 200 {
		return ScriptResult{}, fmt.Errorf("%w: respond answers only 200, got %d", ErrInvalidResult, result.Status)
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
		return ObserveResult{
			Action: ResponseActionAnnotate,
			Note:   strings.TrimSpace(result.Note),
			Tags:   decodeObserveTags(result.Tags),
		}, nil
	default:
		return ObserveResult{}, fmt.Errorf("%w: an observation may only pass or annotate, got %q", ErrInvalidResult, result.Action)
	}
}

// observe tag bounds. decodeObserveTags clamps instead of failing because an
// observation runs after the answer was delivered: a malformed tag may only
// be dropped, never turned into an error that loses the whole annotation.
const (
	observeTagLimit      = 16
	observeTagKeyLimit   = 64
	observeTagValueLimit = 256
)

var observeTagKeyPattern = regexp.MustCompile(`^[a-z0-9_.-]+$`)

func decodeObserveTags(values map[string]string) map[string]string {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	tags := make(map[string]string, min(len(keys), observeTagLimit))
	for _, raw := range keys {
		if len(tags) == observeTagLimit {
			break
		}
		key := strings.TrimSpace(raw)
		if !validObserveTagKey(key) {
			continue
		}
		value := []rune(strings.TrimSpace(values[raw]))
		if len(value) == 0 {
			continue
		}
		tags[key] = clampTagValue(value, observeTagValueLimit)
	}
	if len(tags) == 0 {
		return nil
	}
	return tags
}

// clampTagValue keeps at most limit UTF-8 bytes of value without splitting a
// rune.
func clampTagValue(value []rune, limit int) string {
	size := 0
	for index, char := range value {
		size += utf8.RuneLen(char)
		if size > limit {
			return string(value[:index])
		}
	}
	return string(value)
}

func validObserveTagKey(key string) bool {
	if len(key) == 0 || len(key) > observeTagKeyLimit {
		return false
	}
	return observeTagKeyPattern.MatchString(key)
}

// BodyFacts reads the read-only facts of a request body: HasTools reports a
// declared top-level tools or functions array, ContextChars counts the
// characters of every string under messages, input and system. A body that is
// not a JSON object has neither.
func BodyFacts(body []byte) (bool, int) {
	return BodyFactsFor(body).filters()
}

// BodyFactsFor reads the read-only request facts a Hook may consult: the tool
// names a body declares, whether it carries images or audio and how many text
// characters it holds.
func BodyFactsFor(body []byte) RequestFacts {
	var facts RequestFacts
	var document map[string]json.RawMessage
	if json.Unmarshal(body, &document) != nil {
		return facts
	}
	for _, member := range []string{"tools", "functions"} {
		if raw, found := document[member]; found && isJSONArray(raw) {
			facts.HasTools = true
			facts.ToolNames = append(facts.ToolNames, declaredToolNames(raw)...)
			break
		}
	}
	for _, member := range []string{"messages", "input", "system", "contents", "prompt", "parts", "content"} {
		if raw, found := document[member]; found {
			facts.ContextChars += stringRunes(raw)
			images, audio := mediaParts(raw)
			facts.HasImages = facts.HasImages || images
			facts.HasAudio = facts.HasAudio || audio
		}
	}
	facts.ToolNames = NormalizeToolNames(facts.ToolNames)
	return facts
}

// RequestFacts is the shape BodyFactsFor answers. HasTools and ContextChars keep
// their historical meaning; the other members are the newer read-only facts.
type RequestFacts struct {
	HasTools     bool
	ContextChars int
	HasImages    bool
	HasAudio     bool
	ToolNames    []string
}

func (facts RequestFacts) filters() (bool, int) {
	return facts.HasTools, facts.ContextChars
}

// declaredToolNames reads a tool array's declared names. OpenAI-style members
// nest the name under function, Claude and Responses carry it at the top.
func declaredToolNames(raw json.RawMessage) []string {
	var entries []struct {
		Name     string `json:"name"`
		Function struct {
			Name string `json:"name"`
		} `json:"function"`
	}
	if json.Unmarshal(raw, &entries) != nil {
		return nil
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if name == "" {
			name = strings.TrimSpace(entry.Function.Name)
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

func mediaParts(raw json.RawMessage) (bool, bool) {
	hasImages := bytes.Contains(raw, []byte(`"image_url"`)) ||
		bytes.Contains(raw, []byte(`"input_image"`)) ||
		bytes.Contains(raw, []byte(`"image_source"`))
	hasAudio := bytes.Contains(raw, []byte(`"input_audio"`)) ||
		bytes.Contains(raw, []byte(`"audio_url"`)) ||
		bytes.Contains(raw, []byte(`"inline_audio"`))
	if bytes.Contains(raw, []byte(`"inline_data"`)) || bytes.Contains(raw, []byte(`"inlineData"`)) {
		if bytes.Contains(raw, []byte(`"audio/`)) {
			hasAudio = true
		} else {
			hasImages = true
		}
	}
	return hasImages, hasAudio
}

func isJSONArray(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == '['
}

func stringRunes(raw json.RawMessage) int {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var walk func() int
	walk = func() int {
		token, err := decoder.Token()
		if err != nil {
			return 0
		}
		switch value := token.(type) {
		case string:
			return len([]rune(value))
		case json.Delim:
			if value != '[' && value != '{' {
				return 0
			}
			total := 0
			object := value == '{'
			for decoder.More() {
				if object {
					if _, err := decoder.Token(); err != nil {
						return total
					}
				}
				total += walk()
			}
			if _, err := decoder.Token(); err != nil {
				return total
			}
			return total
		}
		return 0
	}
	return walk()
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

// Routing hint bounds. A tag or a channel hint beyond them would turn the hint
// into an unbounded filter, so both lists are cut to a fixed length.
const (
	routingTagLimit         = 16
	routingTagLength        = 64
	routingExcludeLimit     = 32
	policyMaxRetriesLimit   = 3
	policyMinTimeoutMs      = 5000
	policyMaxTimeoutMs      = 300000
	hookToolNameLimit       = 32
	hookToolNameLengthLimit = 128
)

func normalizeRoutingTags(tags []string) []string {
	if len(tags) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(tags))
	kept := make([]string, 0, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || len(tag) > routingTagLength {
			continue
		}
		if _, ok := seen[tag]; ok {
			continue
		}
		seen[tag] = struct{}{}
		kept = append(kept, tag)
		if len(kept) == routingTagLimit {
			break
		}
	}
	return kept
}

func normalizeExcludeChannels(channels []int) []int {
	if len(channels) == 0 {
		return nil
	}
	kept := make([]int, 0, len(channels))
	for _, channel := range channels {
		if channel <= 0 {
			continue
		}
		kept = append(kept, channel)
		if len(kept) == routingExcludeLimit {
			break
		}
	}
	return kept
}

// normalizePolicyOverride drops a policy the gateway would never apply, so a
// malformed value cannot silently change gateway behaviour.
func normalizePolicyOverride(policy *PolicyOverride) *PolicyOverride {
	if policy == nil {
		return nil
	}
	normalized := PolicyOverride{}
	switch policy.Safeguard {
	case "force", "skip":
		normalized.Safeguard = policy.Safeguard
	}
	if policy.MaxRetries != nil && *policy.MaxRetries >= 0 && *policy.MaxRetries <= policyMaxRetriesLimit {
		retries := *policy.MaxRetries
		normalized.MaxRetries = &retries
	}
	if policy.TimeoutMs != nil && *policy.TimeoutMs >= policyMinTimeoutMs && *policy.TimeoutMs <= policyMaxTimeoutMs {
		timeout := *policy.TimeoutMs
		normalized.TimeoutMs = &timeout
	}
	if normalized.Safeguard == "" && normalized.MaxRetries == nil && normalized.TimeoutMs == nil {
		return nil
	}
	return &normalized
}

// NormalizeToolNames keeps the declared tool names a script may read, cut to
// the length and count limits so a long tool list cannot grow the input
// unboundedly.
func NormalizeToolNames(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	kept := make([]string, 0, min(len(names), hookToolNameLimit))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		if len(name) > hookToolNameLengthLimit {
			name = name[:hookToolNameLengthLimit]
		}
		kept = append(kept, name)
		if len(kept) == hookToolNameLimit {
			break
		}
	}
	return kept
}
