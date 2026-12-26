package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
