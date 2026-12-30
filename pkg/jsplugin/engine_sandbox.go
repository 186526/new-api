package jsplugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/186526/new-api/pluginkit"
)

// The Go host retains its existing call slot, budget and permission checks.
// Construct the utility namespace lazily on the first callback only.
func (call *runtimeCall) runSandbox(options callOptions, path []string, args []any) (any, json.RawMessage, error) {
	engine := call.engine
	if !engine.HasExport(path[0]) {
		if len(path) == 1 {
			return nil, nil, fmt.Errorf("plugin export %q not found", path[0])
		}
		return nil, nil, fmt.Errorf("plugin hook %q not found", path[0])
	}
	call.hook = strings.Join(path, ".")
	call.fetcher, _ = call.ctx.Value(fetcherContextKey{}).(Fetcher)

	host, release := call.sandboxHost()
	defer release()
	request := pluginkit.SandboxCall{Operation: "call", Path: path, Args: args, MemoryLimit: pluginMemoryLimit()}

	raw, err := engine.sandbox.Execute(call.ctx, request, host)
	if err != nil {
		var exception *pluginkit.SandboxException
		if !errors.As(err, &exception) {
			return nil, nil, err
		}
		wrapped := fmt.Errorf("plugin %s@%s hook %s failed: %w", engine.key, engine.version, call.hook, err)
		return nil, nil, newHookError(call.hook, exception.PublicMessage(), wrapped)
	}
	result, text, err := pluginkit.DecodeSandboxResult(raw, nil, []string{options.jsonMember})
	if err == nil && options.target != nil {
		// ToGoInto resolves case-insensitive field collisions in the order of the
		// host codec's sorted map. A requested member retains its original order.
		if !options.stringify {
			raw, err = json.Marshal(result)
		}
		if err == nil {
			err = json.Unmarshal(raw, options.target)
		}
		result = nil
	}
	if err != nil {
		return nil, nil, &ResultError{err: err}
	}
	return result, text, nil
}

// sandboxHost owns the trusted utility runtime until the worker finishes.
func (call *runtimeCall) sandboxHost() (pluginkit.SandboxHost, func()) {
	engine := call.engine
	var instance *runtimeInstance
	release := func() {
		if instance != nil {
			call.watchdog.stop()
			instance.call = nil
			instance.logContext.context = nil
			instance.runtime.ClearInterrupt()
			instance.runtime.ReleaseCallData()
			engine.putRuntime(instance)
		}
	}
	host := func(name string, data json.RawMessage) (json.RawMessage, error) {
		if instance == nil {
			var err error
			instance, err = engine.getRuntime(call.ctx)
			if err != nil {
				return nil, err
			}
			instance.call = call
			call.runtime = instance.runtime
			call.watchdog = watchRuntimeContext(call.runtime, call.ctx, engine.timeout, errors.New("plugin utility timed out"))
		}
		return pluginkit.RunSandboxUtility(call.runtime, name, data)
	}
	return host, release
}

// Sandboxed identifies the executor pinned to this compiled version.
func (e *Engine) Sandboxed() bool { return e.sandbox != nil }
