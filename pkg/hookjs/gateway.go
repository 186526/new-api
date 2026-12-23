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
	compiled, err := compileScripts(sources)
	if err != nil {
		return err
	}
	previous := activeScripts.Swap(compiled)
	if previous != nil {
		closeScriptSet(previous)
	}
	return nil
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

func compileScripts(sources map[string]string) (*scriptSet, error) {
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
		runtime, err := New(ctx, source)
		cancel()
		if err != nil {
			closeScriptSet(compiled)
			return nil, fmt.Errorf("compile hookjs script %q: %w", key, err)
		}
		compiled.runtimes[key] = runtime
	}
	return compiled, nil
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
