// Package geminicache_setting holds the explicit Gemini cache policy of the
// gateway. A channel that runs it creates one cachedContents resource per
// conversation prefix and names it in later requests instead of resending the
// history. See docs/gemini-cache.md.
package geminicache_setting

import (
	"sync/atomic"

	"github.com/QuantumNous/new-api/setting/config"
)

// Setting is the persisted policy. Every member is read and written through
// /api/option like the other option groups.
type Setting struct {
	// Enabled turns the feature on for every channel that also opts in through
	// its own `gemini_explicit_cache` channel setting.
	Enabled bool `json:"enabled"`
	// TTLSeconds is the lifetime the gateway asks Gemini for, renewed while the
	// conversation keeps using the resource.
	TTLSeconds int `json:"ttl_seconds"`
	// RenewIntervalMinutes is how often the renewal loop looks at the records.
	RenewIntervalMinutes int `json:"renew_interval_minutes"`
	// MinimumTokens overrides the per-model threshold when positive. Zero keeps
	// the model table (1024 for gemini-2.5, 4096 for gemini-3).
	MinimumTokens int `json:"minimum_tokens"`
}

var defaultSetting = Setting{
	Enabled:              false,
	TTLSeconds:           3600,
	RenewIntervalMinutes: 5,
	MinimumTokens:        0,
}

var setting = defaultSetting
var active atomic.Value

func init() {
	active.Store(setting)
	config.GlobalConfig.Register("gemini_cache_setting", &setting)
}

// Get returns the active policy as a copy.
func Get() Setting {
	return active.Load().(Setting)
}

// UpdateAndSync publishes the validated value.
func UpdateAndSync() {
	next := setting
	if next.TTLSeconds <= 0 {
		next.TTLSeconds = defaultSetting.TTLSeconds
	}
	if next.RenewIntervalMinutes <= 0 {
		next.RenewIntervalMinutes = defaultSetting.RenewIntervalMinutes
	}
	active.Store(next)
}
