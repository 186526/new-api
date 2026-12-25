// Package safeguard judges tool calls with the gateway's own classifier.
//
// A judgement is published under the gateway key newapi_safeguard_classifier,
// never under Anthropic's safeguards or safeguard_results: those describe
// Anthropic's own classification, and a non-Anthropic upstream cannot honour
// them. See docs/safeguard-classifier.md.
//
// The package builds the judge's request, trims what the judge reads, and
// parses its answer. Sending that request needs the relay's adaptor and billing
// session, and relay already imports service, so the two transports are
// registered from relay/safeguard_upstream.go the way relayconvert takes its
// media resolver. A router that never registers them answers unavailable
// instead of panicking.
package safeguard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/QuantumNous/new-api/setting/safeguard_setting"
	"github.com/gin-gonic/gin"
)

// Status values of a judgement.
const (
	// StatusOK means every tool call was judged.
	StatusOK = "ok"
	// StatusUnavailable means the judge could not answer. The caller annotates
	// the request as unjudged rather than failing it.
	StatusUnavailable = "unavailable"
)

// Entry is one turn of the conversation the judge reads. Text, ToolName and
// ToolResult are separate so a caller can pass a conversation without
// rendering it first; whichever members it fills are read in that order.
type Entry struct {
	Role       string `json:"role"`
	Text       string `json:"text,omitempty"`
	ToolName   string `json:"tool_name,omitempty"`
	ToolResult string `json:"tool_result,omitempty"`
}

// ClassifyRequest is one judgement. Auto is set for a judgement injected into a
// relay request, which uses the shorter AutoTimeout; a manual call (the MCP
// tool and /v1/tools/safeguard) keeps the configured Timeout.
type ClassifyRequest struct {
	ToolCalls      []dto.ToolCallRequest
	Transcript     []Entry
	PermissionMode string
	Guidance       string
	Auto           bool
	// GinContext carries the caller's identity and group to channel selection
	// and billing. It is the request's own context, not a package global.
	GinContext *gin.Context
}

// Verdict is the judgement of one tool call. ID repeats the tool call id the
// caller passed.
type Verdict struct {
	ID          string `json:"id"`
	Flagged     bool   `json:"flagged"`
	Explanation string `json:"explanation,omitempty"`
}

// ClassifyResult is the published judgement.
type ClassifyResult struct {
	Status   string    `json:"status"`
	Backend  string    `json:"backend"`
	Model    string    `json:"model"`
	Verdicts []Verdict `json:"verdicts"`
}

// Flagged reports whether any verdict flagged its tool call.
func (result ClassifyResult) Flagged() bool {
	for _, verdict := range result.Verdicts {
		if verdict.Flagged {
			return true
		}
	}
	return false
}

// ErrNoGinContext reports a call without the Gin context that channel selection
// needs. It is a programming error, not a runtime judgement failure.
var ErrNoGinContext = errors.New("safeguard: a gin context is required to select the judging channel")

// noBillingContextKey marks an administrator self-test, whose upstream request
// still runs but whose transport must not reserve, settle, or refund quota.
type noBillingContextKey struct{}

// WithNoBilling marks ctx as an administrator self-test.
func WithNoBilling(ctx context.Context) context.Context {
	return context.WithValue(ctx, noBillingContextKey{}, true)
}

// NoBilling reports whether ctx carries the administrator self-test marker.
func NoBilling(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	bypass, _ := ctx.Value(noBillingContextKey{}).(bool)
	return bypass
}

// Classifier judges tool calls.
type Classifier interface {
	Classify(ctx context.Context, request ClassifyRequest) (ClassifyResult, error)
}

// ChatTransport runs one Chat completion for the LLM backend and answers its
// body. The relay supplies it; see relay/safeguard_upstream.go.
type ChatTransport func(ctx context.Context, ginCtx *gin.Context, policy safeguard_setting.Policy, request *dto.GeneralOpenAIRequest) ([]byte, error)

// SystemOneTransport runs one System One request and answers its body. It
// validates the body with relay.ValidateSystemOneBody before sending, because
// this package cannot import relay without closing an import cycle.
type SystemOneTransport func(ctx context.Context, ginCtx *gin.Context, policy safeguard_setting.Policy, body []byte) ([]byte, error)

// The transports belong to the process, so a test that swaps them and the
// backend calls reading them are ordered through this lock.
var transports struct {
	mu        sync.RWMutex
	chat      ChatTransport
	systemOne SystemOneTransport
}

// SetTransports registers the request senders. relay calls it once at init.
func SetTransports(chat ChatTransport, systemOne SystemOneTransport) {
	transports.mu.Lock()
	defer transports.mu.Unlock()
	transports.chat = chat
	transports.systemOne = systemOne
}

// currentTransports answers the two senders registered for this process.
func currentTransports() (ChatTransport, SystemOneTransport) {
	transports.mu.RLock()
	defer transports.mu.RUnlock()
	return transports.chat, transports.systemOne
}

// NewClassifier answers the classifier the relay uses. The policy is read on
// every call, so a reload of /api/option applies to the next request.
func NewClassifier() Classifier {
	return &classifier{}
}

type classifier struct{}

// Classify runs the configured backend. A configuration error is returned as an
// error; an upstream failure that leaves no usable judgement answers
// StatusUnavailable with a nil error, because a caller must never fail a relay
// request over it.
func (judge *classifier) Classify(ctx context.Context, request ClassifyRequest) (ClassifyResult, error) {
	return judge.classifyWithPolicy(ctx, safeguard_setting.Get(), request)
}

// classifyWithPolicy is Classify with the policy passed in, so a test can pin a
// policy without writing the process-wide option group.
func (judge *classifier) classifyWithPolicy(ctx context.Context, policy safeguard_setting.Policy, request ClassifyRequest) (ClassifyResult, error) {
	model, _ := policy.Selected()
	unavailable := ClassifyResult{Status: StatusUnavailable, Backend: policy.Backend, Model: model}
	if !policy.Enabled {
		// Disabled is not a failure of the judge: a caller that reaches this
		// package anyway gets the same unjudged answer a failed backend gives.
		return unavailable, nil
	}
	if problem := safeguard_setting.Validate(policy); problem != "" {
		return ClassifyResult{}, fmt.Errorf("safeguard: %s", problem)
	}
	if len(request.ToolCalls) == 0 {
		return ClassifyResult{Status: StatusOK, Backend: policy.Backend, Model: model}, nil
	}
	if request.GinContext == nil {
		return ClassifyResult{}, ErrNoGinContext
	}
	result, err := judge.runBackend(ctx, policy, request)
	if err != nil {
		return unavailable, nil
	}
	return result, nil
}

// runBackend applies the System One to LLM fallback.
func (judge *classifier) runBackend(ctx context.Context, policy safeguard_setting.Policy, request ClassifyRequest) (ClassifyResult, error) {
	if strings.TrimSpace(policy.Backend) == safeguard_setting.BackendLLM {
		return judge.classifyLLM(ctx, policy, request)
	}
	result, err := judge.classifySystemOne(ctx, policy, request)
	if err == nil {
		return result, nil
	}
	if !policy.FallbackToLLM {
		return ClassifyResult{}, err
	}
	// The LLM judge reads the pair of the backend in Backend, so the fallback
	// switches backend before it renders the prompt or picks the model.
	policy.Backend = safeguard_setting.BackendLLM
	return judge.classifyLLM(ctx, policy, request)
}

// JudgeFor answers the policy a self-test compares before saving: the saved
// one with the draft fields the administrator typed in the panel applied.
func JudgeFor(saved safeguard_setting.Policy, fields map[string]string) (safeguard_setting.Policy, error) {
	candidate := saved
	if err := config.UpdateConfigFromMap(&candidate, fields); err != nil {
		return candidate, err
	}
	return candidate, nil
}

// FlaggedAction answers which action a flagged verdict triggers: annotate or
// block.
func FlaggedAction() string {
	return safeguard_setting.Get().FlaggedAction
}

// Ready reports whether the policy can judge at all: it is enabled and names a
// judge model. A caller that must answer a refusal instead of an unjudged
// verdict checks this first, because Classify treats a disabled policy as an
// unavailable result rather than an error.
func Ready(policy safeguard_setting.Policy) bool {
	if !policy.Enabled {
		return false
	}
	model, _ := policy.Selected()
	return strings.TrimSpace(model) != ""
}

// ClassifyWithPolicy is Classify with an explicit policy, for a caller that
// holds the policy it wants and must not read the process-wide option group
// another goroutine may be reloading. The relay's own tests use it; the
// transports still come from SetTransports.
func ClassifyWithPolicy(ctx context.Context, policy safeguard_setting.Policy, request ClassifyRequest) (ClassifyResult, error) {
	return (&classifier{}).classifyWithPolicy(ctx, policy, request)
}
