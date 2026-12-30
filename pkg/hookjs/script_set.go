package hookjs

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

type previewKey struct{}

func previewContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, previewKey{}, true)
}

// ScriptSet is an unpublished compiled set returned by CompileSet.
type ScriptSet struct {
	scripts *scriptSet
	user    bool
	prefix  string
}

// setKey answers the key a caller names inside this set, so a set built at the
// user scope is addressed the way its scripts are stored.
func (s *ScriptSet) setKey(key string) string {
	return s.prefix + key
}

// acquire takes a user call slot for a set compiled at the user scope, so a
// test run counts against the same ceiling as the published user scripts.
func (s *ScriptSet) acquire(ctx context.Context) bool {
	if s == nil || !s.user {
		return true
	}
	return ProcessUserRegistry().Acquire(ctx) == nil
}

func (s *ScriptSet) release() {
	if s == nil || !s.user {
		return
	}
	ProcessUserRegistry().Release()
}

// Close releases the set's idle instances.
func (s *ScriptSet) Close(ctx context.Context) {
	if s == nil || s.scripts == nil {
		return
	}
	closeScriptSet(s.scripts)
}

// Pick answers the key a request uses inside this set: the exact key, then the
// model, then the empty-key fallback, the same order Select uses. A set built
// at the user scope answers the key a caller names, without its prefix.
func (s *ScriptSet) Pick(model string, key string) string {
	if s == nil || s.scripts == nil {
		return ""
	}
	for _, candidate := range []string{strings.TrimSpace(key), strings.TrimSpace(model), ""} {
		if _, ok := s.scripts.runtimes[s.setKey(candidate)]; ok {
			return candidate
		}
	}
	return ""
}

// Request runs the request Hook of this set under key.
func (s *ScriptSet) Request(ctx context.Context, key string, input RequestHookInput) (RequestHookResult, error) {
	if s == nil || s.scripts == nil {
		return RequestHookResult{}, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[s.setKey(key)]
	if !ok {
		return RequestHookResult{}, errors.New("hookjs script is not in this set")
	}
	if !s.acquire(ctx) {
		return RequestHookResult{}, ErrUserLimit
	}
	defer s.release()
	return runtime.Request(WithTools(previewContext(ctx), PreviewTool), cloneRequestHookInput(input))
}

// Response runs the response Hook of this set under key, on a process-local
// copy so a test never reaches the published set's runtime pool.
func (s *ScriptSet) Response(ctx context.Context, key string, input ResponseHookInput) (ResponseHookResult, error) {
	if s == nil || s.scripts == nil {
		return ResponseHookResult{}, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[s.setKey(key)]
	if !ok {
		return ResponseHookResult{}, errors.New("hookjs script is not in this set")
	}
	if !s.acquire(ctx) {
		return ResponseHookResult{}, ErrUserLimit
	}
	defer s.release()
	return runtime.Response(previewContext(ctx), cloneResponseHookInput(input))
}

// Observe runs the stream observation of this set under key.
func (s *ScriptSet) Observe(ctx context.Context, key string, input ObserveInput) (ObserveResult, error) {
	if s == nil || s.scripts == nil {
		return ObserveResult{}, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[s.setKey(key)]
	if !ok {
		return ObserveResult{}, errors.New("hookjs script is not in this set")
	}
	if !s.acquire(ctx) {
		return ObserveResult{}, ErrUserLimit
	}
	defer s.release()
	return runtime.Observe(previewContext(ctx), input)
}

// Redact runs the redaction Hook of this set under key.
func (s *ScriptSet) Redact(ctx context.Context, key string, input RedactHookInput) ([]RedactMatch, error) {
	if s == nil || s.scripts == nil {
		return nil, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[s.setKey(key)]
	if !ok {
		return nil, errors.New("hookjs script is not in this set")
	}
	if !s.acquire(ctx) {
		return nil, ErrUserLimit
	}
	defer s.release()
	return runtime.Redact(previewContext(ctx), input)
}

// compileHookScripts builds one runtime per source. compileOnly checks the
// script's syntax without running a call, which answers a syntax error when the
// administrator saves the setting.
func compileHookScripts(sources map[string]string, compileOnly bool) (*scriptSet, error) {
	return compileHookScriptsAt(sources, "", ScopeGlobal, compileOnly)
}

// compileHookScriptsAt builds a set at a scope. A user set names its rows
// "user:<id>" and runs every script with the smaller user runtime.
func compileHookScriptsAt(sources map[string]string, raw string, level ScopeLevel, compileOnly bool) (*scriptSet, error) {
	fields := map[string]HookField{}
	var cfg scriptConfig
	if raw != "" {
		parsedSources, parsedFields, err := ParseFields(raw)
		if err == nil && len(parsedSources) == len(sources) {
			if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
				return nil, err
			}
			for _, field := range parsedFields {
				fields[namespacedKey(level, field.Key)] = field
			}
		}
	}
	compiled := &scriptSet{limits: cfg.Runtime, bindings: cfg.Lifecycle, versions: make(map[string]string),
		runtimes:      make(map[string]*Runtime, len(sources)),
		fields:        fields,
		upstream:      map[int]*Runtime{},
		upstreamError: map[int]*Runtime{},
	}
	for key, source := range sources {
		namespaced := namespacedKey(level, key)
		if strings.TrimSpace(key) == "" && key != "" {
			closeScriptSet(compiled)
			return nil, errors.New("hookjs script key must not contain only whitespace")
		}
		if strings.TrimSpace(source) == "" {
			continue
		}
		field, hasField := fields[namespaced]
		if !hasField {
			field = HookField{Key: key, Mode: ModeRequest}
		}
		ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
		if level == ScopeGlobal {
			ctx = context.WithValue(ctx, limitsKey{}, cfg.Runtime)
		}
		runtime, err := newScriptRuntimeForScope(ctx, source, namespaced, field, level, compileOnly)
		cancel()
		if err != nil {
			closeScriptSet(compiled)
			return nil, fmt.Errorf("compile hookjs script %q: %w", key, err)
		}
		if level == ScopeGlobal {
			if utilities, ok := runtime.factory.(interface {
				withUtilities(allowAdmin bool) runnerFactory
			}); ok {
				runtime.factory = utilities.withUtilities(!IsLifecycle(field.Mode))
			}
			if configurable, ok := runtime.factory.(interface {
				withConfig(config string) runnerFactory
			}); ok {
				runtime.factory = configurable.withConfig(string(GlobalConfig(raw)))
			}
		}
		compiled.runtimes[namespaced] = runtime
		if field.fieldKind() == ModeRequest || field.fieldKind() == ModeResponse {
			compiled.gateway = true
		}
		if IsLifecycle(field.Mode) {
			compiled.versions[namespaced] = fmt.Sprintf("%.6x", sha256.Sum256([]byte(source)))
		}
		if level == ScopeGlobal {
			switch field.fieldKind() {
			case ModeUpstreamRequest:
				compiled.upstream[channelBinding(field.Binding)] = runtime
			case ModeUpstreamError:
				compiled.upstreamError[channelBinding(field.Binding)] = runtime
			}
		}
	}
	return compiled, nil
}

// namespacedKey spells a source key at a scope: user scripts answer
// "user:<id>", administrator scripts keep the setting key they always used.
func namespacedKey(level ScopeLevel, key string) string {
	if level == ScopeUser {
		return string(ScopeUser) + ":" + strings.TrimPrefix(key, string(ScopeUser)+":")
	}
	return key
}

// FieldFor answers the parsed field a request bound to key, so the caller can
// apply the field's binding and mode.
func FieldFor(key string) (HookField, bool) {
	scripts := activeScripts.Load()
	if scripts == nil {
		return HookField{}, false
	}
	field, ok := scripts.fields[key]
	return field, ok
}

// SourceKeys answers the keys saved in the published setting, including a key
// whose runtime this build could not create.
func SourceKeys() []string {
	current := publishedSources.Load()
	if current == nil {
		return nil
	}
	keys := make([]string, 0, len(*current))
	for key := range *current {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// SettingKeys answers the setting keys in submit order, including keys whose
// source ParseScripts drops, so a caller that joins the two views keeps the
// administrator's order.
func SettingKeys(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return []string{}
	}
	var config scriptConfig
	if err := json.Unmarshal([]byte(trimmed), &config); err != nil {
		return []string{}
	}
	keys := make([]string, 0, len(config.Fields))
	for _, field := range config.Fields {
		keys = append(keys, strings.TrimSpace(field.Key))
	}
	return keys
}

// ChannelUpstreamScript answers the runtime bound to channelId for mode, or nil
// when the administrator bound none.
func ChannelUpstreamScript(channelId int, mode string) *Runtime {
	scripts := activeScripts.Load()
	if scripts == nil {
		return nil
	}
	switch canonicalMode(mode) {
	case ModeUpstreamError:
		return scripts.upstreamError[channelId]
	case ModeUpstreamRequest:
		return scripts.upstream[channelId]
	default:
		return nil
	}
}

// GlobalUpstreamScript answers the fallback runtime of mode, which serves a
// channel without a binding of its own.
func GlobalUpstreamScript(mode string) *Runtime {
	scripts := activeScripts.Load()
	if scripts == nil {
		return nil
	}
	switch canonicalMode(mode) {
	case ModeUpstreamError:
		return scripts.upstreamError[0]
	case ModeUpstreamRequest:
		return scripts.upstream[0]
	default:
		return nil
	}
}

// exactRuntime answers the runtime of key without falling back to the model
// or empty-key script.
func exactRuntime(key string) *Runtime {
	scripts := activeScripts.Load()
	if scripts == nil {
		return nil
	}
	return scripts.runtimes[key]
}

func runtimeForKey(key string) *Runtime {
	scripts := activeScripts.Load()
	if scripts == nil {
		return nil
	}
	if runtime, ok := scripts.runtimes[key]; ok && !IsLifecycle(scripts.fields[key].Mode) {
		return runtime
	}
	return scripts.runtimes[""]
}

func closeScriptSet(scripts *scriptSet) {
	ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
	defer cancel()
	for _, runtime := range scripts.runtimes {
		_ = runtime.Close(ctx)
	}
}

func cloneRequestHookInput(input RequestHookInput) RequestHookInput {
	input.Headers = cloneHeaders(input.Headers)
	input.Body = append(json.RawMessage(nil), input.Body...)
	return input
}

func cloneResponseHookInput(input ResponseHookInput) ResponseHookInput {
	input.Headers = cloneHeaders(input.Headers)
	input.Body = append(json.RawMessage(nil), input.Body...)
	return input
}

func HasGatewayScripts() bool {
	scripts := activeScripts.Load()
	return scripts != nil && scripts.gateway
}

func HasScripts() bool {
	scripts := activeScripts.Load()
	if scripts == nil {
		return false
	}
	if len(scripts.runtimes) > len(scripts.versions) {
		return true
	}
	// Saved lifecycle scripts without a binding cannot affect a cache hit.
	for _, binding := range scripts.bindings {
		if binding.Key != "" {
			return true
		}
	}
	return false
}

func HasUpstreamScripts() bool {
	scripts := activeScripts.Load()
	return scripts != nil && (len(scripts.upstream) > 0 || len(scripts.upstreamError) > 0)
}
