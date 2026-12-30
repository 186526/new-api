package hookjs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/186526/new-api/common"
)

const (
	scriptConfigLimit = 1 << 20
	scriptSourceLimit = 512 << 10
	scriptLoadTimeout = 30 * time.Second
)

// Script is the administrator's named JavaScript source. The setting around
// it names the scripts the Hook middleware matches by group, model or fallback
// key.
type Script struct {
	Name string          `json:"name"`
	Body json.RawMessage `json:"body"`
}

// Script modes name the call a field answers. The empty mode is a request
// Hook, the shape every earlier setting used.
const (
	ModeRequest         = "request"
	ModeResponse        = "response"
	ModeRedact          = "redact"
	ModeUpstreamRequest = "upstream_request"
	ModeUpstreamError   = "upstream_error"
)

// Bindings scope a field. The empty binding serves every request that selects
// the field; a channel binding serves only requests an administrator pinned to
// that channel.
const (
	BindingGlobalPrefix  = "global"
	BindingChannelPrefix = "channel:"
)

type scriptField struct {
	Key     string          `json:"key"`
	Path    string          `json:"path"`
	Mode    string          `json:"mode"`
	Binding string          `json:"binding"`
	Script  json.RawMessage `json:"script"`
}

// HookField is one parsed setting entry, so a caller can tell a channel-bound
// or upstream-only script from the request Hooks it selects by key and model.
type HookField struct {
	Key     string
	Path    string
	Mode    string
	Binding string
}

// fieldKind answers the canonical mode of a parsed field.
func (f HookField) fieldKind() string {
	return canonicalMode(f.Mode)
}

func canonicalMode(mode string) string {
	if IsLifecycle(mode) {
		return mode
	}
	switch strings.TrimSpace(mode) {
	case ModeResponse:
		return ModeResponse
	case ModeRedact:
		return ModeRedact
	case ModeUpstreamRequest, "upstream":
		return ModeUpstreamRequest
	case ModeUpstreamError:
		return ModeUpstreamError
	default:
		return ModeRequest
	}
}

// validBinding reports whether a binding names the global scope or one channel.
func validBinding(binding string) bool {
	binding = strings.TrimSpace(binding)
	if binding == "" || binding == BindingGlobalPrefix {
		return true
	}
	if rest, ok := strings.CutPrefix(binding, BindingChannelPrefix); ok {
		id, err := strconv.Atoi(rest)
		return err == nil && id > 0
	}
	return false
}

// channelBinding answers the channel a binding names, or zero for the global
// scope.
func channelBinding(binding string) int {
	rest, ok := strings.CutPrefix(strings.TrimSpace(binding), BindingChannelPrefix)
	if !ok {
		return 0
	}
	id, err := strconv.Atoi(rest)
	if err != nil {
		return 0
	}
	return id
}

// channelScopedField reports whether a parsed field is bound to one channel
// and is not the request Hook every caller selects.
func channelScopedField(field HookField) bool {
	return channelBinding(field.Binding) > 0 && (field.fieldKind() == ModeUpstreamRequest || field.fieldKind() == ModeUpstreamError)
}

type scriptConfig struct {
	Lifecycle map[string]Binding `json:"lifecycle"`
	Runtime   Limits             `json:"runtime"`
	Fields    []scriptField      `json:"fields"`
	Size      int                `json:"size"`
	Config    json.RawMessage    `json:"config"`
}

type scriptSet struct {
	gateway  bool
	limits   Limits
	bindings map[string]Binding
	versions map[string]string
	runtimes map[string]*Runtime
	// fields keeps the parsed entry beside its runtime, so the upstream Hooks
	// can tell a request field from a channel-bound upstream one.
	fields map[string]HookField
	// upstream maps a channel id to the runtime bound to it.
	upstream map[int]*Runtime
	// upstreamError maps a channel id to its upstream_error runtime.
	upstreamError map[int]*Runtime
}

var activeScripts atomic.Pointer[scriptSet]
var scriptRegistryMu sync.Mutex

// scriptsEpoch changes whenever the published scripts change or an
// administrator saves the setting, so a reader caching the compiled set can
// tell a new save from one it already loaded.
var scriptsEpoch atomic.Uint64

// publishedRaw records the setting text the published set was compiled from, so
// a reader re-reading the option right after a save skips the second compile.
var publishedRaw atomic.Pointer[string]

// publishedSources records the source of every published script. The runtime
// maps only hold the keys a runtime could be built for, so a reader that needs
// to know which scripts the saved setting carries reads this map too.
var publishedSources atomic.Pointer[map[string]string]

// ContextKeyHookKey carries the Hook key the request selected into the relay,
// which runs the stream observation at the end of the stream.
const ContextKeyHookKey = "gateway_hook_key"

// ContextKeyObservation carries the note a stream observation annotated the
// request with, so the consume log can publish it as newapi_hook_observation.
const ContextKeyObservation = "gateway_hook_observation"

// ContextKeyObservationTags carries the admin-only tags a stream observation
// annotate answered. It is separate from the note so the consume log can keep
// tags out of the public fields.
const ContextKeyObservationTags = "gateway_hook_observation_tags"

// Epoch answers the current scripts epoch.
func Epoch() uint64 {
	return scriptsEpoch.Load()
}

// BumpEpoch marks the stored setting as changed, so the next request reloads
// it even inside the reader's own reload interval.
func BumpEpoch() {
	scriptsEpoch.Add(1)
}

// ParseScripts reads the Hook setting and returns each key's JavaScript
// source. Empty entries are ignored. Duplicate keys and non-string scripts are
// rejected.
func ParseScripts(raw string) (map[string]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return map[string]string{}, nil
	}
	if len(trimmed) > scriptConfigLimit {
		return nil, fmt.Errorf("hookjs scripts exceed %d bytes", scriptConfigLimit)
	}
	if trimmed[0] != '{' {
		return nil, errors.New("hookjs scripts must be a JSON object")
	}
	var config scriptConfig
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, fmt.Errorf("decode hookjs scripts: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		return nil, errors.New("decode hookjs scripts: multiple JSON values")
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("decode hookjs scripts: %w", err)
	}
	if config.Size < 0 || config.Size > len(config.Fields) {
		return nil, fmt.Errorf("hookjs scripts size %d is outside 0..%d", config.Size, len(config.Fields))
	}
	if len(config.Config) > 0 && (len(config.Config) > HookConfigLimit || !json.Valid(config.Config)) {
		return nil, fmt.Errorf("hookjs config must be JSON of at most %d bytes", HookConfigLimit)
	}

	sources := make(map[string]string, len(config.Fields))
	for index, field := range config.Fields {
		// An empty key is the fallback script Select answers with when no
		// key or model matches, so it is kept as it is; a key of only
		// whitespace names nothing and is refused.
		key := strings.TrimSpace(field.Key)
		if key == "" && field.Key != "" {
			return nil, errors.New("hookjs script key must not contain only whitespace")
		}
		if _, exists := sources[key]; exists {
			return nil, fmt.Errorf("hookjs script key %q is duplicated", key)
		}
		parsedSource, err := decodeScriptSource(field.Script)
		if err != nil {
			return nil, fmt.Errorf("hookjs script field %d must be a JSON string", index)
		}
		if strings.TrimSpace(parsedSource) == "" {
			continue
		}
		if len(parsedSource) > scriptSourceLimit {
			return nil, fmt.Errorf("hookjs script %q exceeds %d bytes", key, scriptSourceLimit)
		}
		if !validBinding(field.Binding) {
			return nil, fmt.Errorf("hookjs script field %d has an invalid binding %q", index, field.Binding)
		}
		if mode := canonicalMode(field.Mode); mode == ModeUpstreamRequest || mode == ModeUpstreamError {
			if strings.TrimSpace(field.Key) != "" && channelBinding(field.Binding) > 0 {
				return nil, fmt.Errorf("hookjs upstream script field %d must use an empty key", index)
			}
		}
		sources[key] = parsedSource
	}
	if err := config.validateBindings(sources); err != nil {
		return nil, err
	}
	return sources, nil
}

// ParseFields reads the setting and answers each entry's key, mode and
// binding beside the source map ParseScripts answers.
func ParseFields(raw string) (map[string]string, []HookField, error) {
	sources, err := ParseScripts(raw)
	if err != nil {
		return nil, nil, err
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return sources, nil, nil
	}
	var config scriptConfig
	decoder := json.NewDecoder(strings.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&config); err != nil {
		return nil, nil, fmt.Errorf("decode hookjs scripts: %w", err)
	}
	fields := make([]HookField, 0, len(config.Fields))
	for _, field := range config.Fields {
		fields = append(fields, HookField{
			Key:     strings.TrimSpace(field.Key),
			Path:    strings.TrimSpace(field.Path),
			Mode:    canonicalMode(field.Mode),
			Binding: strings.TrimSpace(field.Binding),
		})
	}
	return sources, fields, nil
}

// GlobalConfig answers the administrator's read-only JSON injected as
// __hookConfig: the config member of the Hook setting, cut to the configured
// limit. A value that is not JSON is dropped rather than handed to a script as
// text.
func GlobalConfig(raw string) json.RawMessage {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var config scriptConfig
	if json.Unmarshal([]byte(trimmed), &config) != nil {
		return nil
	}
	value := bytes.TrimSpace(config.Config)
	if len(value) == 0 || len(value) > HookConfigLimit || !json.Valid(value) {
		return nil
	}
	return json.RawMessage(value)
}

// UserScriptSourceValid reports whether a user script stays inside the smaller
// source limit its runtime enforces.
func UserScriptSourceValid(source string) bool {
	return len(source) <= UserScriptSourceLimit
}

// decodeScriptSource accepts the administrator setting's JSON string. Script
// bodies are JSON values, so an object or array is rejected rather than
// exposed as JavaScript through an implicit conversion.
func decodeScriptSource(raw json.RawMessage) (string, error) {
	var source string
	if len(raw) == 0 || json.Unmarshal(raw, &source) != nil {
		return "", ErrInvalidResult
	}
	return source, nil
}

// Load compiles every source, then atomically publishes the resulting runtimes.
// Closing the previous idle instances does not interrupt an in-flight call.
func Load(sources map[string]string) error {
	scriptRegistryMu.Lock()
	defer scriptRegistryMu.Unlock()
	return publishHookScripts(sources, "")
}

// LoadSetting compiles sources read from raw and remembers the text, so the
// middleware re-reading the saved option right after a save finds the set it
// already published instead of compiling it a second time.
func LoadSetting(raw string, sources map[string]string) error {
	scriptRegistryMu.Lock()
	defer scriptRegistryMu.Unlock()
	if current := publishedRaw.Load(); current != nil && *current == raw {
		return nil
	}
	return publishHookScripts(sources, raw)
}

// LoadSettingChecked publishes sources the caller already passed to Compile.
// The save route checks a draft before it stores it, so the same scripts are not
// compiled a second time under the registry lock.
func LoadSettingChecked(raw string, sources map[string]string) error {
	scriptRegistryMu.Lock()
	defer scriptRegistryMu.Unlock()
	if current := publishedRaw.Load(); current != nil && *current == raw {
		return nil
	}
	return publishHookScriptsChecked(sources, raw)
}

// LoadedSetting answers the setting text the published set was compiled from.
func LoadedSetting() (string, bool) {
	current := publishedRaw.Load()
	if current == nil {
		return "", false
	}
	return *current, true
}

// publishHookScripts replaces the served set with compiled and records the text
// it came from. The caller holds scriptRegistryMu.
func publishHookScripts(sources map[string]string, raw string) error {
	// Compile before the swap: compileHookScripts only builds a lazy pool, so a
	// syntax error would otherwise replace the running scripts and fail every
	// request until the next valid save.
	if err := Compile(sources); err != nil {
		return err
	}
	return publishHookScriptsChecked(sources, raw)
}

// publishHookScriptsChecked swaps the served set for sources the caller has
// already compiled. It is the second half of publishHookScripts and of
// LoadSettingChecked.
func publishHookScriptsChecked(sources map[string]string, raw string) error {
	// Keep the channel bindings and modes used by the settings preview.
	compiled, err := compileHookScriptsAt(sources, raw, ScopeGlobal, false)
	if err != nil {
		return err
	}
	if len(sources) > 0 && len(compiled.runtimes) == 0 {
		// The default build cannot compile a source; publishing the empty set it
		// answers would silence every request until the next save.
		return ErrRuntimeNotBundled
	}
	previous := activeScripts.Swap(compiled)
	if previous != nil && (previous.limits.UserMemory != compiled.limits.UserMemory || previous.limits.UserTimeout != compiled.limits.UserTimeout || previous.limits.Input != compiled.limits.Input || previous.limits.Actions != compiled.limits.Actions) {
		ProcessUserRegistry().CloseAll()
	}
	if previous != nil {
		closeScriptSet(previous)
	}
	publishedRaw.Store(&raw)
	copied := make(map[string]string, len(sources))
	for key, source := range sources {
		copied[key] = source
	}
	publishedSources.Store(&copied)
	scriptsEpoch.Add(1)
	return nil
}

// RunObserve offers a stream's terminal event to the response Hook once. false
// means no script was selected or the default build has no bundled runtime. A
// timeout, an invalid answer or an exception answers false, so the stream
// itself is never affected.
func RunObserve(ctx context.Context, key string, input ObserveInput) (ObserveResult, bool) {
	if key != "" && !Loaded(key) {
		return ObserveResult{}, false
	}
	runtime := runtimeForKey(key)
	if runtime == nil {
		return ObserveResult{}, false
	}
	result, err := runtime.Observe(ctx, input)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return ObserveResult{}, false
	}
	if err != nil {
		common.SysError(fmt.Sprintf("hookjs stream observation %q failed: %s", key, err.Error()))
		return ObserveResult{}, false
	}
	if result.Action != ResponseActionAnnotate || (result.Note == "" && len(result.Tags) == 0) {
		return ObserveResult{}, false
	}
	return result, true
}

// Select returns the exact key when loaded, then the model key, then the
// empty-key fallback.
func Select(model string, key string) string {
	scripts := activeScripts.Load()
	if scripts == nil {
		return ""
	}
	key = strings.TrimSpace(key)
	if _, ok := scripts.runtimes[key]; ok && !IsLifecycle(scripts.fields[key].Mode) {
		return key
	}
	model = strings.TrimSpace(model)
	if _, ok := scripts.runtimes[model]; ok && !IsLifecycle(scripts.fields[model].Mode) {
		return model
	}
	if _, ok := scripts.runtimes[""]; ok {
		return ""
	}
	return ""
}

// Loaded reports whether a script is loaded under key. Unlike Select it does
// not fall back, so a caller can tell "no script matches" from "the fallback
// script applies".
func Loaded(key string) bool {
	scripts := activeScripts.Load()
	if scripts == nil {
		return false
	}
	_, ok := scripts.runtimes[key]
	return ok
}

// RunRequest executes the selected request Hook. false means no script was
// selected or the default build has no bundled runtime.
func RunRequest(ctx context.Context, key string, input RequestHookInput) (RequestHookResult, bool) {
	runtime := runtimeForKey(key)
	if runtime == nil {
		return RequestHookResult{}, false
	}
	cloned := cloneRequestHookInput(input)
	result, err := runtime.Request(ctx, cloned)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return RequestHookResult{}, false
	}
	if err != nil {
		common.SysError(fmt.Sprintf("hookjs request hook %q failed: %s", key, err.Error()))
		return RequestHookResult{}, false
	}
	return result, true
}

// RunResponse executes the selected response Hook. false means no script was
// selected or the default build has no bundled runtime.
func RunResponse(ctx context.Context, key string, input ResponseHookInput) (ResponseHookResult, bool) {
	runtime := runtimeForKey(key)
	if runtime == nil {
		return ResponseHookResult{}, false
	}
	cloned := cloneResponseHookInput(input)
	result, err := runtime.Response(ctx, cloned)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return ResponseHookResult{}, false
	}
	if err != nil {
		common.SysError(fmt.Sprintf("hookjs response hook %q failed: %s", key, err.Error()))
		return ResponseHookResult{}, false
	}
	return result, true
}

// RunRedact offers the request strings to the redaction Hook and answers its
// spans. false means no script was selected, the key names no loaded script,
// or the call failed: request redaction treats that as a failed check.
func RunRedact(ctx context.Context, key string, input RedactHookInput) ([]RedactMatch, bool) {
	// Redaction never falls back: the token named this script, so a missing or
	// renamed key must block the request instead of handing it to another one.
	runtime := exactRuntime(key)
	if runtime == nil {
		return nil, false
	}
	result, err := runtime.Redact(ctx, input)
	if errors.Is(err, ErrRuntimeNotBundled) {
		return nil, false
	}
	if err != nil {
		common.SysError(fmt.Sprintf("hookjs redaction hook %q failed: %s", key, err.Error()))
		return nil, false
	}
	return result, true
}

// compileScripts publishes the set the gateway serves.
// CompileSet builds an unpublished set a test run may use, so a draft neither
// replaces nor interrupts the scripts the gateway serves.
func CompileSet(sources map[string]string) (*ScriptSet, error) {
	compiled, err := compileHookScripts(sources, false)
	if err != nil {
		return nil, err
	}
	return &ScriptSet{scripts: compiled}, nil
}

// CompileUserSet builds an unpublished set at the user scope, so a draft a user
// tests runs with the user's utilities, timeouts and instance ceiling instead of
// the administrator's. Compiling one draft never needs the process's call slots.
func CompileUserSet(sources map[string]string) (*ScriptSet, error) {
	return CompileUserSetLike(sources, "")
}

// CompileSetLike compiles a draft exactly as the gateway setting compiles it,
// with its field settings and the administrator's read-only config. A test
// drives it so a scope's answer describes the runtime and not a missing setting.
func CompileSetLike(sources map[string]string, raw string) (*ScriptSet, error) {
	compiled, err := compileHookScriptsAt(sources, raw, ScopeGlobal, false)
	if err != nil {
		return nil, err
	}
	return &ScriptSet{scripts: compiled}, nil
}

// CompileUserSetLike compiles a user's draft as the gateway compiles a saved
// user script, with the field settings of raw: a draft that compiles runs the
// same way once it is saved.
func CompileUserSetLike(sources map[string]string, raw string) (*ScriptSet, error) {
	compiled, err := compileHookScriptsAt(sources, raw, ScopeUser, false)
	if err != nil {
		return nil, err
	}
	return &ScriptSet{scripts: compiled, user: true, prefix: string(ScopeUser) + ":"}, nil
}

// CompileUserSource checks a draft at the user scope, so the editor reports what
// the user's own runtime would refuse. It answers the line of a syntax error.
func CompileUserSource(source string, raw string) error {
	if strings.TrimSpace(source) == "" {
		return errors.New("hookjs source is empty")
	}
	compiled, err := compileHookScriptsAt(map[string]string{"user": source}, raw, ScopeUser, true)
	if err != nil {
		return err
	}
	closeScriptSet(compiled)
	return nil
}
