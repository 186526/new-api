package hookjs

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// runner executes one pre-encoded ScriptCall. A production runner owns the
// QuickJS module. Tests can replace it without the wasm payload.
type runner interface {
	Run(ctx context.Context, encodedCall []byte) ([]byte, error)
	close(ctx context.Context) error
}

// buildHookProgram creates one self-contained script. JSON is base64 decoded
// with a decoder written into the script itself, because the embedded QuickJS
// runtime carries no atob. No quote, backslash or line break can appear in the
// alphabet, so the literal cannot alter the wrapper.
func buildHookProgram(userSource string, encodedCall []byte) (string, error) {
	if len(encodedCall) > 1<<20 {
		return "", errors.New("hook input exceeds 1 MiB")
	}
	input := base64.StdEncoding.EncodeToString(encodedCall)
	program := "globalThis.__hookInput=JSON.parse((function(s){var a=\"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/\",o=[],i=0,b=0,n=0;" +
		"for(;i<s.length;i++){var c=s.charAt(i);if(c===\"=\")break;var v=a.indexOf(c);if(v<0)continue;b=(b<<6)|v;n+=6;if(n>=8){n-=8;o.push(String.fromCharCode((b>>n)&255));}}" +
		"var out=\"\";for(var j=0;j<o.length;j++)out+=o[j];return out;})(" + strconv.Quote(input) + "));\n" +
		"(function(){\"use strict\";\n" + userSource + "\n" +
		"var __kind=globalThis.__hookInput.kind;\n" +
		"var __entry=(__kind===\"response\"?(typeof responseHook!==\"undefined\"?responseHook:undefined):(typeof requestHook!==\"undefined\"?requestHook:undefined))||(typeof hook!==\"undefined\"?hook:undefined);\n" +
		"if(typeof __entry!==\"function\"){throw new Error(\"missing requestHook, responseHook, or hook\");}\n" +
		"globalThis.__hookResult=JSON.stringify(__entry(globalThis.__hookInput));\n" +
		"}).call(globalThis);\n"
	return program, nil
}

type runnerFactory interface {
	newRunner(ctx context.Context, source string) (runner, error)
}

type runtimeBundle struct {
	factory func() (runnerFactory, error)
}

// Runtime is a Hook implementation backed by reusable QuickJS instances.
type Runtime struct {
	source  string
	config  Config
	factory runnerFactory
	pool    *instancePool[runner]
}

// wasmCompilationCache is implemented by wazero.CompilationCache in the
// tagged runtime, while this interface keeps the default build independent of
// the wasm dependency.
type wasmCompilationCache interface {
	Close(context.Context) error
}

var processCompilationCache wasmCompilationCache

// New creates a Hook runtime for source. The embedded QuickJS payload is
// compiled once and its compilation cache is shared by every instance.
func New(ctx context.Context, source string) (*Runtime, error) {
	return NewWithConfig(ctx, source, Config{})
}

// NewWithConfig creates a Hook runtime with explicit resource limits.
func NewWithConfig(ctx context.Context, source string, config Config) (*Runtime, error) {
	if strings.TrimSpace(source) == "" {
		return nil, errors.New("hookjs source is empty")
	}
	normalized, err := normalizeConfig(config)
	if err != nil {
		return nil, err
	}
	bundle, err := loadRuntimeBundle(ctx)
	if err != nil {
		return nil, err
	}
	factory, err := bundle.factory()
	if err != nil {
		return nil, err
	}
	return newRuntimeWithFactory(source, normalized, factory), nil
}

func newRuntimeWithFactory(source string, config Config, factory runnerFactory) *Runtime {
	return &Runtime{
		source:  source,
		config:  config,
		factory: factory,
		pool:    newInstancePool[runner](config.PoolSize, config.IdleTimeout, config.now),
	}
}

// Close releases this Runtime's idle instances. The process-wide compilation
// cache and compiled QuickJS module remain available to other Hook runtimes.
func (r *Runtime) Close(ctx context.Context) error {
	if r == nil || r.pool == nil {
		return nil
	}
	return r.pool.close(ctx)
}

// Request evaluates the installed script against one request.
func (r *Runtime) Request(ctx context.Context, input RequestHookInput) (RequestHookResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RequestHookResult{}, err
	}
	encoded, err := encodeScriptCall(requestScriptCall(input))
	if err != nil {
		return RequestHookResult{}, err
	}
	result, err := r.run(ctx, encoded)
	if err != nil {
		return RequestHookResult{}, err
	}
	return decodeRequestResult(result)
}

// Response evaluates the installed script after a complete body or a stream's
// terminal frame. The caller is responsible for not invoking it per delta.
func (r *Runtime) Response(ctx context.Context, input ResponseHookInput) (ResponseHookResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ResponseHookResult{}, err
	}
	if input.Stream && strings.TrimSpace(input.Terminal) == "" {
		return ResponseHookResult{}, errors.New("hookjs streamed response requires a terminal event")
	}
	encoded, err := encodeScriptCall(responseScriptCall(input))
	if err != nil {
		return ResponseHookResult{}, err
	}
	result, err := r.run(ctx, encoded)
	if err != nil {
		return ResponseHookResult{}, err
	}
	return decodeResponseResult(result)
}

func (r *Runtime) run(ctx context.Context, encodedCall []byte) ([]byte, error) {
	callCtx, cancel := context.WithTimeout(ctx, r.config.Timeout)
	defer cancel()
	reserved, err := r.pool.acquire(callCtx)
	if err != nil {
		return nil, err
	}
	if reserved == nil {
		instance, createErr := r.factory.newRunner(callCtx, r.source)
		if createErr != nil {
			r.pool.releaseAdmission()
			if callCtx.Err() != nil {
				return nil, callCtx.Err()
			}
			return nil, fmt.Errorf("create hookjs instance: %w", createErr)
		}
		r.pool.constructed()
		reserved = &pooledInstance[runner]{value: instance}
	}
	instance := reserved.value
	output, runErr := runWithContext(callCtx, instance, encodedCall)
	if runErr == nil {
		r.pool.put(instance)
		return output, nil
	}
	r.pool.discard(instance)
	if callCtx.Err() != nil {
		return nil, callCtx.Err()
	}
	return nil, runErr
}

func runWithContext(ctx context.Context, instance runner, encodedCall []byte) ([]byte, error) {
	type runResult struct {
		output []byte
		err    error
	}
	done := make(chan runResult, 1)
	go func() {
		output, err := instance.Run(ctx, encodedCall)
		done <- runResult{output: output, err: err}
	}()
	select {
	case result := <-done:
		if result.err != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return result.output, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

var defaultBundle *runtimeBundle
var defaultBundleMu sync.Mutex

func loadRuntimeBundle(ctx context.Context) (*runtimeBundle, error) {
	defaultBundleMu.Lock()
	defer defaultBundleMu.Unlock()
	if defaultBundle != nil {
		return defaultBundle, nil
	}
	bundle, err := bundledRuntime(ctx)
	if err != nil {
		if errors.Is(err, ErrRuntimeNotBundled) {
			return nil, ErrRuntimeNotBundled
		}
		return nil, fmt.Errorf("load hookjs runtime: %w", err)
	}
	defaultBundle = bundle
	return defaultBundle, nil
}
