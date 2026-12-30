package pluginkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
)

// SandboxCall is a synchronous request to one compiled plugin. Path starts
// with an export name and may name nested v1 hooks.
type SandboxCall struct {
	Operation   string
	Path        []string
	Args        []any
	MemoryLimit int64
}

type SandboxHost func(name string, args json.RawMessage) (json.RawMessage, error)

type Sandbox interface {
	Execute(context.Context, SandboxCall, SandboxHost) (json.RawMessage, error)
}

type SandboxCompiler func(source string, timeout time.Duration, builtin bool) (Sandbox, error)

var sandboxCompiler atomic.Pointer[SandboxCompiler]

// SetSandboxCompiler lets the embedding gateway select an executor at load
// time. Standalone v1 hosts that don't install one keep their existing engine.
func SetSandboxCompiler(compiler SandboxCompiler) {
	sandboxCompiler.Store(&compiler)
}

func NewSandbox(source string, timeout time.Duration, builtin bool) (Sandbox, error) {
	compile := sandboxCompiler.Load()
	if compile == nil || *compile == nil {
		return nil, nil
	}
	return (*compile)(source, timeout, builtin)
}

func SandboxExports(sandbox Sandbox, limit int64) (map[string]struct{}, error) {
	raw, err := sandbox.Execute(context.Background(), SandboxCall{Operation: "exports", MemoryLimit: limit}, nil)
	if err != nil {
		return nil, fmt.Errorf("initialize plugin: %w", err)
	}
	var names []string
	if err = json.Unmarshal(raw, &names); err != nil {
		return nil, err
	}
	exports := make(map[string]struct{}, len(names))
	for _, name := range names {
		exports[name] = struct{}{}
	}
	return exports, nil
}

func SandboxCallable(ctx context.Context, sandbox Sandbox, path []string, limit int64) (bool, error) {
	raw, err := sandbox.Execute(ctx, SandboxCall{Operation: "callable", Path: path, MemoryLimit: limit}, nil)
	if err != nil {
		return false, err
	}
	var found bool
	err = json.Unmarshal(raw, &found)
	return found, err
}

func SandboxExport(ctx context.Context, sandbox Sandbox, name string, limit int64) (any, json.RawMessage, error) {
	raw, err := sandbox.Execute(ctx, SandboxCall{Operation: "export", Path: []string{name}, MemoryLimit: limit}, nil)
	if err != nil {
		return nil, nil, err
	}
	value, err := SandboxValue(raw)
	return value, raw, err
}

// SandboxValue preserves the v1 ToGo convention for integer results.
func SandboxValue(raw []byte) (any, error) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return pluginNumbers(value), nil
}

func pluginNumbers(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if integer, err := typed.Int64(); err == nil {
			return integer
		}
		number, _ := typed.Float64()
		return number
	case map[string]any:
		for name, child := range typed {
			typed[name] = pluginNumbers(child)
		}
	case []any:
		for index, child := range typed {
			typed[index] = pluginNumbers(child)
		}
	}
	return value
}

// SandboxMember returns the original ordered JSON of the first present path.
func SandboxMember(raw json.RawMessage, members []string) json.RawMessage {
	for _, path := range members {
		if path == "" {
			continue
		}
		value := gjson.ParseBytes(raw)
		for part := range strings.SplitSeq(path, ".") {
			value = value.Get(gjson.Escape(part))
		}
		if value.Exists() && value.Type != gjson.Null {
			return json.RawMessage(value.Raw)
		}
	}
	return nil
}

// SandboxException distinguishes a guest throw from worker infrastructure,
// cancellation, admission, execution deadline and memory failures.
type SandboxException struct{ Message string }

func (exception *SandboxException) Error() string { return exception.Message }

// PublicMessage returns the thrown message without an engine prefix or
// stack frames. The wrapped error retains the full diagnostic for operators.
func (exception *SandboxException) PublicMessage() string {
	message, _, _ := strings.Cut(exception.Message, "\n    at ")
	message = strings.TrimPrefix(message, "quickjs evaluation failed: ")
	for _, prefix := range []string{"Error: ", "TypeError: ", "RangeError: ", "ReferenceError: ", "SyntaxError: "} {
		if text, ok := strings.CutPrefix(message, prefix); ok {
			return text
		}
	}
	return message
}

// DecodeSandboxResult shares v1's ordered member extraction and target
// decoding between Task and Request/Provider calls.
func DecodeSandboxResult(raw json.RawMessage, target any, members []string) (any, json.RawMessage, error) {
	if target != nil {
		return nil, nil, json.Unmarshal(raw, target)
	}
	result, err := SandboxValue(raw)
	return result, SandboxMember(raw, members), err
}
