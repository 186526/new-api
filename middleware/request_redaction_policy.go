package middleware

import (
	"sync"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/redaction"
	"github.com/QuantumNous/new-api/setting/redaction_setting"
)

type redactionPolicyKey struct {
	tokenID    int
	version    [32]byte
	guardrails redaction_setting.Policy
}

type compiledTokenRedaction struct {
	policy           *redaction.Policy
	restoreRequested bool
	hookScriptKey    string
}

var compiledRedactionPolicies = struct {
	sync.Mutex
	entries map[redactionPolicyKey]compiledTokenRedaction
}{entries: make(map[redactionPolicyKey]compiledTokenRedaction)}

// compileTokenRedaction answers the compiled policy, whether the token asked
// for response restoration, and the Hook script key of its detector.
func compileTokenRedaction(token model.Token, guardrails redaction_setting.Policy) (*redaction.Policy, bool, string, error) {
	key := redactionPolicyKey{token.Id, token.RedactionPolicyVersion(), guardrails}
	cache := &compiledRedactionPolicies
	cache.Lock()
	cached, found := cache.entries[key]
	cache.Unlock()
	if found {
		return cached.policy, cached.restoreRequested, cached.hookScriptKey, nil
	}
	encoded, err := token.RedactionConfigBytes()
	if err != nil {
		return nil, false, "", err
	}
	config, err := redaction.DecodeConfig(encoded)
	if err != nil {
		return nil, false, "", err
	}
	policy, err := redaction.Compile(config, guardrails.MaxCustomRulesPerKey, guardrails.AllowResponseRestore)
	if err != nil {
		return nil, false, "", err
	}
	cache.Lock()
	if len(cache.entries) >= 128 {
		for previous := range cache.entries {
			delete(cache.entries, previous)
			break
		}
	}
	cache.entries[key] = compiledTokenRedaction{policy: policy, restoreRequested: config.RestorePII, hookScriptKey: policy.HookScriptKey()}
	cache.Unlock()
	return policy, config.RestorePII, policy.HookScriptKey(), nil
}
