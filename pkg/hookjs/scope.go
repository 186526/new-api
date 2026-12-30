package hookjs

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ScopeLevel names who owns a script. The administrator's scripts keep every
// capability; a user's script is limited to the safe subset its editor and the
// documentation describe.
type ScopeLevel string

const (
	ScopeGlobal ScopeLevel = "global"
	ScopeUser   ScopeLevel = "user"
)

// Scope is one addressable script: the level it belongs to and the key (a
// setting key for the administrator, the row id for a user).
type Scope struct {
	Level ScopeLevel
	Key   string
	// Name is the user script's name, shown to the script as no member of its
	// input; it is kept so a log names the script the reader knows.
	Name string
}

// ParseScope reads the namespaced form the redaction setting and the token
// binding store: "user:<id>" for a user script, any other text for the
// administrator's key. An empty answer is the administrator's fallback script.
func ParseScope(raw string) Scope {
	raw = strings.TrimSpace(raw)
	if rest, ok := strings.CutPrefix(raw, string(ScopeUser)+":"); ok {
		if _, err := strconv.Atoi(rest); err == nil {
			return Scope{Level: ScopeUser, Key: rest}
		}
	}
	return Scope{Level: ScopeGlobal, Key: raw}
}

// String answers the namespaced form ParseScope reads.
func (s Scope) String() string {
	if s.Level == ScopeUser {
		return string(ScopeUser) + ":" + s.Key
	}
	return s.Key
}

// IsUser reports whether the scope names a user's script.
func (s Scope) IsUser() bool {
	return s.Level == ScopeUser
}

// UserConfig bounds one user script's runtime: a smaller instance, one pooled
// call and a short idle window, so many users cannot hold the process's memory.
const (
	UserPoolSize            = 1
	UserQuickJSMemoryPages  = 256
	UserIdleTimeout         = 15 * time.Second
	UserTimeout             = 100 * time.Millisecond
	UserCallBudget          = 200 * time.Millisecond
	UserScriptSourceLimit   = 32 << 10
	UserActiveScriptLimit   = 64
	UserConcurrentCallLimit = 8
	UserHookErrorAdminKey   = "newapi_user_hook_error"
	UserHookRejectAdminKey  = "newapi_user_hook_reject"
	UserHookRespondAdminKey = "newapi_hook_respond"
	RoutingIgnoredAdminKey  = "newapi_hook_routing_ignored"
	RoutingHintsAdminKey    = "newapi_hook_routing_hints"
	HookRejectAdminKey      = "newapi_hook_reject"
	HookObservationAdminKey = "newapi_hook_observation"
	HookUpstreamAdminKey    = "newapi_hook_upstream"
	// ContextKeyHookChain carries the ordered scopes one request runs, the
	// administrator's fields first and the token's user script last, so the
	// stream observation can run every one of them.
	ContextKeyHookChain = "gateway_hook_chain"
	// ContextKeySyntheticRespond carries the answer of a request Hook that
	// answered the client itself. The relay writer reads it on a transport
	// whose middleware cannot write to the client directly.
	ContextKeySyntheticRespond = "gateway_hook_synthetic_respond"
	HookConfigLimit            = 64 << 10
	HookKVKeyLimit             = 4096
	HookKVValueLimit           = 4 << 10
	HookKVTTLLimit             = time.Hour
	HookKVKeyLengthLimit       = 128
	HookKVDeleteAllLimit       = 128
	HookKVNamespaceSeparator   = "/"
)

// SyntheticRespond is the request Hook answer a transport writes itself: the
// protocol body and whether the client asked for a stream.
type SyntheticRespond struct {
	Protocol SyntheticProtocol
	Body     []byte
	Stream   bool
}

// ErrUserLimit reports that the user script runtime is full: too many active
// scripts or too many calls at once. The gateway treats it as a pass so a
// platform limit never blocks a request.
var ErrUserLimit = fmt.Errorf("hookjs user runtime limit reached")

// ScopeTimeout answers the call budget of a scope.
func ScopeTimeout(scope Scope) time.Duration {
	if scope.IsUser() {
		return UserCallBudget
	}
	if timeout := activeLimits().AdminTimeout; timeout > 0 {
		return time.Duration(timeout) * time.Millisecond
	}
	return DefaultTimeout
}
