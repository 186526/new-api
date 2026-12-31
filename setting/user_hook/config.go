// Package user_hook holds the administrator switch for Hook scripts users
// write for their own API keys. The global Hook option group stays separate so
// a user script never replaces an administrator rule.
package user_hook

import (
	"slices"
	"sync/atomic"
	"time"

	"github.com/186526/new-api/setting/config"
)

const (
	DefaultMaxScriptsPerUser = 10
	DefaultMaxScriptBytes    = 32768
	DefaultTimeoutMs         = 100

	MinScriptBytes = 1024
	MinTimeoutMs   = 10
	MaxTimeoutMs   = 1000
)

// Setting is the persisted policy. Every member is read and written through
// /api/option like the other option groups.
type Setting struct {
	Enabled           bool     `json:"enabled"`
	MaxScriptsPerUser int      `json:"max_scripts_per_user"`
	MaxScriptBytes    int      `json:"max_script_bytes"`
	TimeoutMs         int      `json:"timeout_ms"`
	AllowModelRewrite bool     `json:"allow_model_rewrite"`
	AllowRespond      bool     `json:"allow_respond"`
	AllowRoutingHints bool     `json:"allow_routing_hints"`
	AllowSearch       bool     `json:"allow_search"`
	AllowFetch        bool     `json:"allow_fetch"`
	AllowDecide       bool     `json:"allow_decide"`
	AllowSafeguard    bool     `json:"allow_safeguard"`
	AllowedGroups     []string `json:"allowed_groups"`
}

var defaultSetting = Setting{
	Enabled:           false,
	MaxScriptsPerUser: DefaultMaxScriptsPerUser,
	MaxScriptBytes:    DefaultMaxScriptBytes,
	TimeoutMs:         DefaultTimeoutMs,
	AllowRespond:      true,
}

var setting = defaultSetting
var active atomic.Value

func init() {
	active.Store(defaultSetting)
	config.GlobalConfig.Register("user_hook", &setting)
}

// Get returns the active policy as a copy. The slice is copied too so a caller
// cannot change the stored group list.
func Get() Setting {
	current := active.Load().(Setting)
	current.AllowedGroups = slices.Clone(current.AllowedGroups)
	return current
}

// UpdateAndSync publishes the clamped value after the option group changed.
func UpdateAndSync() {
	active.Store(normalize(setting))
}

func normalize(next Setting) Setting {
	if next.MaxScriptsPerUser <= 0 {
		next.MaxScriptsPerUser = defaultSetting.MaxScriptsPerUser
	}
	next.MaxScriptBytes = clamp(next.MaxScriptBytes, MinScriptBytes, DefaultMaxScriptBytes, defaultSetting.MaxScriptBytes)
	next.TimeoutMs = clamp(next.TimeoutMs, MinTimeoutMs, MaxTimeoutMs, defaultSetting.TimeoutMs)
	next.AllowedGroups = slices.Clone(next.AllowedGroups)
	return next
}

func clamp(value, minimum, maximum, fallback int) int {
	if value <= 0 {
		return fallback
	}
	return min(max(value, minimum), maximum)
}

// AvailableFor reports whether the token's group may use user Hooks. An empty
// AllowedGroups list admits every group.
func AvailableFor(group string) bool {
	return available(Get(), group)
}

// AvailableFor answers the same question for one snapshot, so a caller that
// already read the setting does not read it twice.
func (s Setting) AvailableFor(group string) bool {
	return available(s, group)
}

func available(current Setting, group string) bool {
	if !current.Enabled {
		return false
	}
	return len(current.AllowedGroups) == 0 || slices.Contains(current.AllowedGroups, group)
}

// MaxScriptBytes returns the per-script source limit the controller enforces.
func MaxScriptBytes() int {
	current := active.Load().(Setting)
	return min(max(current.MaxScriptBytes, MinScriptBytes), DefaultMaxScriptBytes)
}

// Timeout bounds one user Hook call.
func Timeout() time.Duration {
	current := active.Load().(Setting)
	return time.Duration(min(max(current.TimeoutMs, MinTimeoutMs), MaxTimeoutMs)) * time.Millisecond
}
