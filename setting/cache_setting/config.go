// Package cache_setting holds the prompt-cache policy of the gateway.
//
// The relay writes cache_control breakpoints before a request reaches an
// Anthropic-dialect upstream. A client that sends no breakpoint of its own
// pays the full prompt as uncached input on every turn; this package decides
// whether the gateway adds breakpoints for it, where, and above what size.
// See docs/prompt-caching.md.
package cache_setting

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

// Setting is the persisted prompt-cache policy. Every JSON member is read and
// written through /api/option like the other option groups.
type Setting struct {
	// AutoInject adds breakpoints to a Claude request that carries none, so a
	// client that never marks its prompt still reads a cached prefix.
	AutoInject bool `json:"auto_inject"`
	// InjectTools, InjectSystem and InjectTurn choose which positions the
	// injection may mark: the last tool definition, the last system block, and
	// the second-to-last assistant turn. The newest turn is never marked,
	// because the client rewrites the tail on every request.
	InjectTools  bool `json:"inject_tools"`
	InjectSystem bool `json:"inject_system"`
	InjectTurn   bool `json:"inject_turn"`
	// MinimumTokens is the smallest estimated prefix the injection marks. A
	// shorter prefix would pay a cache write that no later turn reads.
	MinimumTokens int `json:"minimum_tokens"`
	// MaxBreakpoints caps every Claude request after injection and trimming;
	// Anthropic answers 400 to a fifth breakpoint.
	MaxBreakpoints int `json:"max_breakpoints"`
}

var defaultSetting = Setting{
	AutoInject:     true,
	InjectTools:    true,
	InjectSystem:   true,
	InjectTurn:     true,
	MinimumTokens:  1024,
	MaxBreakpoints: 4,
}

var setting = defaultSetting
var active atomic.Value

func init() {
	active.Store(setting)
	config.GlobalConfig.Register("cache_setting", &setting)
}

// Get returns the active policy as a copy.
func Get() Setting {
	return active.Load().(Setting)
}

// UpdateAndSync runs under the option/config update lock after validation.
func UpdateAndSync() {
	next := setting
	if next.MinimumTokens <= 0 {
		next.MinimumTokens = defaultSetting.MinimumTokens
	}
	if next.MaxBreakpoints < 1 || next.MaxBreakpoints > 4 {
		next.MaxBreakpoints = defaultSetting.MaxBreakpoints
	}
	Activate(next)
}

// Activate stores next as the policy readers observe.
func Activate(next Setting) {
	active.Store(next)
}
