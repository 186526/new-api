// Package safeguard_setting holds the administrator configuration of the
// gateway's own safeguard classifier.
//
// The classifier judges a tool call before (or beside) a request and publishes
// its verdict as the gateway key newapi_safeguard_classifier. It never writes
// Anthropic's safeguards or safeguard_results members: those describe
// Anthropic's own classification, and a non-Anthropic upstream cannot honour
// them. See docs/safeguard-classifier.md.
package safeguard_setting

import (
	"strings"
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

const (
	BackendSystemOne = "systemone"
	BackendLLM       = "llm"

	ActionAnnotate = "annotate"
	ActionBlock    = "block"
)

// Policy is the persisted configuration. Every JSON member is read and written
// through /api/option like the other option groups.
type Policy struct {
	Enabled       bool   `json:"enabled"`
	Backend       string `json:"backend"`
	FallbackToLLM bool   `json:"fallback_to_llm"`
	// SysoneModel, SysoneGroup, LLMModel and LLMGroup select the upstream that
	// judges a request, one pair per backend, so configuring the LLM judge never
	// overwrites the System One one. The System One backend requires a model
	// registered with the systemone endpoint type.
	SysoneModel string `json:"sysone_model"`
	SysoneGroup string `json:"sysone_group"`
	LLMModel    string `json:"llm_model"`
	LLMGroup    string `json:"llm_group"`
	// Model and Group are the single pair the policy used before the split.
	// They stay readable as the fallback of the backend they were configured
	// for, so an upgrade needs no migration, and are cleared on the next save.
	Model string `json:"model,omitempty"`
	Group string `json:"group,omitempty"`
	// Timeout bounds one manual call (the MCP tool and /v1/tools/safeguard).
	Timeout int `json:"timeout_seconds"`
	// AutoTimeout bounds each judgement injected into a relay request; a slow
	// judge must never delay the answer for long.
	AutoTimeout int `json:"auto_timeout_seconds"`
	// AutoRatePerMin caps automatic judgements per token per minute.
	AutoRatePerMin int `json:"auto_rate_per_min"`
	// MaxTokens bounds the judge's own answer (LLM backend only).
	MaxTokens int `json:"max_tokens"`
	// Prompt replaces the built-in policy prompt (LLM backend only). A non-empty
	// prompt with the System One backend is refused as a configuration error.
	Prompt string `json:"prompt"`
	// TranscriptChars, EntryChars and ToolResultChars bound what the judge sees.
	TranscriptChars int `json:"transcript_chars"`
	EntryChars      int `json:"entry_chars"`
	ToolResultChars int `json:"tool_result_chars"`
	// FlaggedAction decides what a flagged tool call does: annotate (default) or
	// block.
	FlaggedAction string `json:"flagged_action"`
}

var defaultPolicy = Policy{
	Enabled:         false,
	Backend:         BackendSystemOne,
	FallbackToLLM:   false,
	Timeout:         30,
	AutoTimeout:     5,
	AutoRatePerMin:  20,
	MaxTokens:       4096,
	TranscriptChars: 24000,
	EntryChars:      2000,
	ToolResultChars: 500,
	FlaggedAction:   ActionAnnotate,
}

var policy = defaultPolicy
var active atomic.Value

func init() {
	active.Store(policy)
	config.GlobalConfig.Register("safeguard_setting", &policy)
}

// Get returns the active policy. The returned value is a copy, so a caller
// cannot change the stored configuration.
func Get() Policy {
	return active.Load().(Policy)
}

// Validate reports the first configuration error that would make the
// classifier unsafe or unusable. It is called before saving and before a call.
func Validate(candidate Policy) string {
	switch candidate.Backend {
	case BackendSystemOne, BackendLLM:
	default:
		return "backend must be systemone or llm"
	}
	switch candidate.FlaggedAction {
	case ActionAnnotate, ActionBlock:
	default:
		return "flagged_action must be annotate or block"
	}
	if !candidate.Enabled {
		// A disabled policy judges nothing, so its models may be empty while an
		// administrator prepares or retires them.
		return ""
	}
	model, _ := candidate.selected()
	switch candidate.Backend {
	case BackendLLM:
		if strings.TrimSpace(model) == "" {
			return "llm_model is required for the llm backend"
		}
	default:
		if strings.TrimSpace(model) == "" {
			return "sysone_model is required for the systemone backend"
		}
	}
	if candidate.FallbackToLLM && candidate.Backend != BackendLLM && strings.TrimSpace(candidate.LLMModel) == "" {
		return "llm_model is required when fallback_to_llm is on"
	}
	// A prompt configures the LLM judge. On the System One backend it is
	// refused, unless a fallback judgement may run on the LLM backend and the
	// administrator prepares the prompt the fallback reads.
	if candidate.Backend == BackendSystemOne && !candidate.FallbackToLLM && strings.TrimSpace(candidate.Prompt) != "" {
		return "a custom prompt applies only to the llm backend"
	}
	if candidate.Timeout <= 0 || candidate.Timeout > 300 {
		return "timeout_seconds must be between 1 and 300"
	}
	if candidate.AutoTimeout <= 0 || candidate.AutoTimeout > 60 {
		return "auto_timeout_seconds must be between 1 and 60"
	}
	if candidate.AutoRatePerMin < 0 {
		return "auto_rate_per_min must not be negative"
	}
	return ""
}

// selected answers the model and group the current backend judges in. When
// neither split pair names a model the policy still reads the single
// Model/Group pair configured before the split, so a stored option group needs
// no migration. A pair that only one backend filled is never lent to the other
// backend: that would send a System One model to the LLM judge.
func (p Policy) selected() (string, string) {
	if strings.TrimSpace(p.Backend) == BackendLLM {
		return fallbackPair(p.LLMModel, p.LLMGroup, p)
	}
	return fallbackPair(p.SysoneModel, p.SysoneGroup, p)
}

// Selected answers the model and group the policy judges in, as selected.
func (p Policy) Selected() (string, string) {
	return p.selected()
}

func fallbackPair(model, group string, p Policy) (string, string) {
	model, group = strings.TrimSpace(model), strings.TrimSpace(group)
	if model != "" {
		// The split keys name a model, so the group is what the administrator
		// wrote beside it; an empty group means the token's own group, never the
		// group of the pair another backend used.
		return model, group
	}
	if strings.TrimSpace(p.SysoneModel) != "" || strings.TrimSpace(p.LLMModel) != "" {
		return "", ""
	}
	return strings.TrimSpace(p.Model), strings.TrimSpace(p.Group)
}

// UpdateAndSync runs under the option/config update lock after validation. It
// bounds the registered policy, which LoadFromDB writes in place, and publishes
// it as the active one.
func UpdateAndSync() {
	next := policy
	if next.Backend == "" {
		next.Backend = BackendSystemOne
	}
	if next.FlaggedAction == "" {
		next.FlaggedAction = ActionAnnotate
	}
	next.TranscriptChars = clamp(next.TranscriptChars, 1000, 200000, defaultPolicy.TranscriptChars)
	next.EntryChars = clamp(next.EntryChars, 100, 20000, defaultPolicy.EntryChars)
	next.ToolResultChars = min(max(next.ToolResultChars, 0), 20000)
	next.MaxTokens = clamp(next.MaxTokens, 64, 32768, defaultPolicy.MaxTokens)
	Activate(next)
}

// Activate stores next as the policy readers observe. Configuration reloads,
// tests, and other writers publish through this single atomic swap.
func Activate(next Policy) {
	active.Store(next)
}

func clamp(value, minimum, maximum, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return min(max(value, minimum), maximum)
}
