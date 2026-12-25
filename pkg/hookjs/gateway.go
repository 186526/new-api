package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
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

type scriptField struct {
	Key    string          `json:"key"`
	Path   string          `json:"path"`
	Mode   string          `json:"mode"`
	Script json.RawMessage `json:"script"`
}

type scriptConfig struct {
	Fields []scriptField `json:"fields"`
	Size   int           `json:"size"`
}

type scriptSet struct {
	runtimes map[string]*Runtime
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
		sources[key] = parsedSource
	}
	return sources, nil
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
	compiled, err := compileHookScripts(sources, false)
	if err != nil {
		return err
	}
	previous := activeScripts.Swap(compiled)
	if previous != nil {
		closeScriptSet(previous)
	}
	publishedRaw.Store(&raw)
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
	if _, ok := scripts.runtimes[key]; ok {
		return key
	}
	model = strings.TrimSpace(model)
	if _, ok := scripts.runtimes[model]; ok {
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

// ScriptSet is an unpublished compiled set returned by CompileSet.
type ScriptSet struct {
	scripts *scriptSet
}

// Close releases the set's idle instances.
func (s *ScriptSet) Close(ctx context.Context) {
	if s == nil || s.scripts == nil {
		return
	}
	closeScriptSet(s.scripts)
}

// Pick answers the key a request uses inside this set: the exact key, then the
// model, then the empty-key fallback, the same order Select uses.
func (s *ScriptSet) Pick(model string, key string) string {
	if s == nil || s.scripts == nil {
		return ""
	}
	key = strings.TrimSpace(key)
	if _, ok := s.scripts.runtimes[key]; ok {
		return key
	}
	model = strings.TrimSpace(model)
	if _, ok := s.scripts.runtimes[model]; ok {
		return model
	}
	if _, ok := s.scripts.runtimes[""]; ok {
		return ""
	}
	return ""
}

// Request runs the request Hook of this set under key.
func (s *ScriptSet) Request(ctx context.Context, key string, input RequestHookInput) (RequestHookResult, error) {
	if s == nil || s.scripts == nil {
		return RequestHookResult{}, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[key]
	if !ok {
		return RequestHookResult{}, errors.New("hookjs script is not in this set")
	}
	return runtime.Request(ctx, cloneRequestHookInput(input))
}

// Response runs the response Hook of this set under key, on a process-local
// copy so a test never reaches the published set's runtime pool.
func (s *ScriptSet) Response(ctx context.Context, key string, input ResponseHookInput) (ResponseHookResult, error) {
	if s == nil || s.scripts == nil {
		return ResponseHookResult{}, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[key]
	if !ok {
		return ResponseHookResult{}, errors.New("hookjs script is not in this set")
	}
	return runtime.Response(ctx, cloneResponseHookInput(input))
}

// Redact runs the redaction Hook of this set under key.
func (s *ScriptSet) Redact(ctx context.Context, key string, input RedactHookInput) ([]RedactMatch, error) {
	if s == nil || s.scripts == nil {
		return nil, errors.New("hookjs script set is closed")
	}
	runtime, ok := s.scripts.runtimes[key]
	if !ok {
		return nil, errors.New("hookjs script is not in this set")
	}
	return runtime.Redact(ctx, input)
}

// compileHookScripts builds one runtime per source. compileOnly checks the
// script's syntax without running a call, which answers a syntax error when the
// administrator saves the setting.
func compileHookScripts(sources map[string]string, compileOnly bool) (*scriptSet, error) {
	limit := len(sources)
	if limit == 0 {
		return &scriptSet{runtimes: map[string]*Runtime{}}, nil
	}
	compiled := &scriptSet{runtimes: make(map[string]*Runtime, limit)}
	for key, source := range sources {
		if strings.TrimSpace(key) == "" && key != "" {
			closeScriptSet(compiled)
			return nil, errors.New("hookjs script key must not contain only whitespace")
		}
		if strings.TrimSpace(source) == "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), scriptLoadTimeout)
		runtime, err := newScriptRuntime(ctx, source, key, compileOnly)
		cancel()
		if err != nil {
			closeScriptSet(compiled)
			return nil, fmt.Errorf("compile hookjs script %q: %w", key, err)
		}
		compiled.runtimes[key] = runtime
	}
	return compiled, nil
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
	if runtime, ok := scripts.runtimes[key]; ok {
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
