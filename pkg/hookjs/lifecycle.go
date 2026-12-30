package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/186526/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type Binding struct {
	Key     string `json:"hook_script_key"`
	Mode    string `json:"hook_mode"`
	OnError string `json:"hook_on_error"`
}

type Limits struct {
	AdminTimeout int    `json:"admin_timeout_ms"`
	UserTimeout  int    `json:"user_timeout_ms"`
	AdminMemory  int    `json:"admin_memory_mib"`
	UserMemory   int    `json:"user_memory_mib"`
	Input        int    `json:"input_bytes"`
	Actions      int    `json:"max_actions"`
	PluginEngine string `json:"plugin_engine"`
}

func IsLifecycle(name string) bool {
	switch name {
	case "reasoning", "imageCompression", "imageEviction", "media", "toolPolicy", "toolResult", "context", "sampling", "routing", "retry", "streamFrame", "finish":
		return true
	}
	return false
}

func (cfg scriptConfig) validateBindings(sources map[string]string) error {
	modes := make(map[string]string)
	for _, field := range cfg.Fields {
		key := strings.TrimSpace(field.Key)
		if IsLifecycle(field.Mode) && (key == "" || ParseScope(key).IsUser() || channelBinding(field.Binding) > 0) {
			return fmt.Errorf("invalid lifecycle key or binding for %s", field.Mode)
		}
		modes[key] = field.Mode
	}
	for name, binding := range cfg.Lifecycle {
		if !IsLifecycle(name) || binding.Key != "" && (sources[binding.Key] == "" || modes[binding.Key] != name) {
			return fmt.Errorf("invalid %s lifecycle script %q", name, binding.Key)
		}
		if binding.Mode != "" && binding.Mode != "enforce" && binding.Mode != "observe" {
			return fmt.Errorf("invalid %s hook_mode", name)
		}
		if binding.OnError != "" && binding.OnError != "fallback_go" && binding.OnError != "reject" {
			return fmt.Errorf("invalid %s hook_on_error", name)
		}
	}
	return cfg.Runtime.validate()
}

func (limits Limits) validate() error {
	if limits.PluginEngine != "" && limits.PluginEngine != "moejs" && limits.PluginEngine != "quickjs_worker" {
		return errors.New("invalid plugin_engine")
	}
	if limits.AdminTimeout < 0 || limits.AdminTimeout > 2000 || limits.UserTimeout < 0 || limits.UserTimeout > 100 {
		return errors.New("invalid hook timeout")
	}
	validMemory := func(size, maximum int) bool { return size == 0 || size >= 8 && size <= maximum && size&(size-1) == 0 }
	if !validMemory(limits.AdminMemory, 64) || !validMemory(limits.UserMemory, 16) {
		return errors.New("invalid hook memory limit")
	}
	if limits.Input != 0 && (limits.Input < 1024 || limits.Input > hookjsInputLimit) || limits.Actions < 0 || limits.Actions > 32 {
		return errors.New("invalid hook input or action limit")
	}
	return nil
}

func activeLimits() Limits {
	if scripts := activeScripts.Load(); scripts != nil {
		return scripts.limits
	}
	return Limits{}
}

func Enabled(name string) bool {
	scripts := activeScripts.Load()
	return scripts != nil && scripts.bindings[name].Key != ""
}

const LifecycleLogKey = "gateway_lifecycle_log"

type DecisionRecord struct {
	Name    string `json:"name"`
	Key     string `json:"key"`
	Version string `json:"version"`
	Action  string `json:"action"`
	Source  string `json:"source"`
	Failure string `json:"failure,omitempty"`
	Elapsed int64  `json:"elapsed_us"`
}

func (record DecisionRecord) log(ctx context.Context, start time.Time) {
	record.Elapsed = time.Since(start).Microseconds()
	if record.Failure != "" {
		common.SysLog(common.LogText("gateway hook %s (%s): %s, %s", record.Key, record.Name, record.Failure, record.Source))
	}
	if request, ok := ctx.(*gin.Context); ok {
		records, _ := common.GetContextKeyType[[]DecisionRecord](request, LifecycleLogKey)
		if len(records) < 64 {
			request.Set(LifecycleLogKey, append(records, record))
		}
	}
}

func decisionFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, ErrInvalidResult):
		return "invalid_result"
	case errors.Is(err, errLargeInput):
		return "input_limit"
	default:
		return "script_error"
	}
}

var errLargeInput = errors.New("hook input exceeds configured limit")

// Decide returns true only when a validated decision should replace the Go default.
// Validation must not mutate the request, including in observation mode.
func Decide(ctx context.Context, name string, input any, validate func(json.RawMessage) error) (bool, error) {
	scripts := activeScripts.Load()
	if scripts == nil {
		return false, nil
	}
	binding := scripts.bindings[name]
	if binding.Key == "" {
		return false, nil
	}
	start := time.Now()
	record := DecisionRecord{Name: name, Key: binding.Key, Version: scripts.versions[binding.Key], Source: "script"}
	defer func() { record.log(ctx, start) }()
	callCtx := ctx
	if request, ok := ctx.(*gin.Context); ok && request.Request != nil {
		callCtx = request.Request.Context()
	}
	output, err := scripts.runtimes[binding.Key].decision(callCtx, name, input)
	if err == nil {
		if err = validate(output); err != nil {
			err = fmt.Errorf("%w: %w", ErrInvalidResult, err)
		}
	}
	if err != nil {
		record.Failure = decisionFailure(err)
		record.Source = "fallback_go"
		if binding.Mode != "observe" && binding.OnError == "reject" {
			record.Source = "reject"
			return false, fmt.Errorf("%w: %s", ErrRejected, record.Failure)
		}
		return false, nil
	}
	record.Action = gjson.GetBytes(output, "action").String()
	if len(output) > 0 && output[0] == '[' {
		record.Action = "batch"
	}
	if binding.Mode == "observe" {
		record.Source = "observe"
		return false, nil
	}
	if record.Action == "default" {
		record.Source = "go"
		return false, nil
	}
	return true, nil
}

func (runtime *Runtime) decision(ctx context.Context, name string, input any) (json.RawMessage, error) {
	if runtime == nil {
		return nil, ErrRuntimeNotBundled
	}
	payload, err := json.Marshal(struct {
		Name  string `json:"lifecycle"`
		Input any    `json:"input"`
	}{name, input})
	if err != nil {
		return nil, err
	}
	if len(payload) > hookjsInputLimit {
		return nil, errLargeInput
	}
	output, err := runtime.run(ctx, payload)
	if err != nil {
		return nil, err
	}
	if len(output) > hookjsInputLimit || !json.Valid(output) || !validDecision(name, output) {
		return nil, ErrInvalidResult
	}
	return output, nil
}

type limitsKey struct{}
type actionLimitKey struct{}

type PreviewInput struct {
	Name    string
	Data    json.RawMessage
	Resolve func(string, json.RawMessage, json.RawMessage) (any, error)
}

func (set *ScriptSet) Preview(ctx context.Context, key string, draft PreviewInput) (json.RawMessage, error) {
	name, input := draft.Name, draft.Data
	if !IsLifecycle(name) || set.user {
		return nil, ErrInvalidResult
	}
	runtime := set.scripts.runtimes[key]
	if runtime == nil {
		return nil, ErrInvalidResult
	}
	if set.scripts.fields[key].Mode != name {
		return nil, ErrInvalidResult
	}
	decision, err := runtime.decision(previewContext(ctx), name, input)
	if err != nil {
		return nil, err
	}
	native := gjson.GetBytes(input, "defaultDecision").Value()
	if native == nil {
		native = gjson.GetBytes(input, "config").Value()
	}
	effective, err := draft.Resolve(name, input, decision)
	if err != nil {
		return nil, err
	}
	reason := "script"
	action := gjson.GetBytes(decision, "action").String()
	switch {
	case set.scripts.bindings[name].Mode == "observe":
		effective, reason = native, "observe"
	case action == "default":
		effective, reason = native, "default"
	case action == "skip":
		reason = "skip"
	case action == "" && !gjson.ParseBytes(decision).IsArray():
		return nil, ErrInvalidResult
	}
	return json.Marshal(map[string]any{"decision": decision, "native": native, "effective": effective, "reason": reason})
}
