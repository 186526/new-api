//go:build hookjs_wasi

package hookjs

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"

	_ "embed"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"
)

const (
	jsTagException    = 6
	jsEvalGlobal      = 0
	jsEvalStrict      = 1 << 3
	jsEvalCompileOnly = 1 << 5
)

//go:embed quickjs.wasm
var quickjsWASM []byte

func init() {
	bundled = len(quickjsWASM) > 0
}

type wasiRuntimeFactory struct {
	runtime          wazero.Runtime
	compiled         wazero.CompiledModule
	compilationCache wazero.CompilationCache
	compileOnly      bool
	scriptName       string
}

type wasiRuntimeLoader struct {
	mu      sync.Mutex
	runtime *wasiRuntimeFactory
}

var wasiLoader = &wasiRuntimeLoader{}

func bundledWASIRuntime(ctx context.Context) (*runtimeBundle, error) {
	if len(quickjsWASM) == 0 {
		return nil, ErrRuntimeNotBundled
	}
	return &runtimeBundle{factory: func() (runnerFactory, error) {
		wasiLoader.mu.Lock()
		defer wasiLoader.mu.Unlock()
		if wasiLoader.runtime != nil {
			return wasiLoader.runtime, nil
		}
		factory, err := newWASIRuntimeFactory(ctx)
		if err != nil {
			return nil, err
		}
		wasiLoader.runtime = factory
		return factory, nil
	}}, nil
}

func newWASIRuntimeFactory(ctx context.Context) (*wasiRuntimeFactory, error) {
	cache, ok := processCompilationCache.(wazero.CompilationCache)
	if !ok {
		cache = wazero.NewCompilationCache()
		processCompilationCache = cache
	}
	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCompilationCache(cache).
		WithMemoryLimitPages(DefaultMemoryLimitPages).
		WithCloseOnContextDone(true))
	// The QuickJS build imports its C environment as "env"; the reactor needs
	// no host functions from it, so an empty module satisfies the import.
	if _, err := runtime.NewHostModuleBuilder("env").
		NewFunctionBuilder().
		WithGoModuleFunction(api.GoModuleFunc(func(context.Context, api.Module, []uint64) {}), []api.ValueType{api.ValueTypeI32}, nil).
		Export("emscripten_notify_memory_growth").
		Instantiate(ctx); err != nil {
		_ = runtime.Close(ctx)
		_ = cache.Close(ctx)
		return nil, fmt.Errorf("instantiate env host module: %w", err)
	}
	if _, err := wasi_snapshot_preview1.Instantiate(ctx, runtime); err != nil {
		_ = runtime.Close(ctx)
		_ = cache.Close(ctx)
		return nil, fmt.Errorf("instantiate wasi: %w", err)
	}
	compiled, err := runtime.CompileModule(ctx, quickjsWASM)
	if err != nil {
		_ = runtime.Close(ctx)
		_ = cache.Close(ctx)
		return nil, fmt.Errorf("compile quickjs: %w", err)
	}
	return &wasiRuntimeFactory{runtime: runtime, compiled: compiled, compilationCache: cache}, nil
}

func (f *wasiRuntimeFactory) withCompileOnly(compileOnly bool) runnerFactory {
	copied := *f
	copied.compileOnly = compileOnly
	return &copied
}

func (f *wasiRuntimeFactory) withScriptName(name string) runnerFactory {
	copied := *f
	copied.scriptName = name
	return &copied
}

// checkScript compiles source and discards the instance, so a save reports a
// syntax error without holding a QuickJS instantiation in the pool.
func (f *wasiRuntimeFactory) checkScript(ctx context.Context, source string) error {
	checker := *f
	checker.compileOnly = true
	runtime, err := checker.newRunner(ctx, source)
	if err != nil {
		return err
	}
	return runtime.close(ctx)
}

// newRunner instantiates one QuickJS module for source.
func (f *wasiRuntimeFactory) newRunner(ctx context.Context, source string) (runner, error) {
	input, output, stdout := newMemoryPipe(), newMemoryPipe(), newMemoryPipe()
	module, err := f.runtime.InstantiateModule(ctx, f.compiled, wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions().
		WithStdin(input).
		WithStdout(stdout).
		WithStderr(output))
	if err != nil {
		return nil, fmt.Errorf("instantiate quickjs: %w", err)
	}
	runner := &wasiRuntime{
		module:       module,
		input:        input,
		output:       output,
		stdout:       stdout,
		source:       source,
		malloc:       module.ExportedFunction("malloc"),
		free:         module.ExportedFunction("free"),
		init:         module.ExportedFunction("qjs_init_argv"),
		initialize:   module.ExportedFunction("_initialize"),
		context:      module.ExportedFunction("qjs_get_context"),
		eval:         module.ExportedFunction("JS_Eval"),
		freeJS:       module.ExportedFunction("JS_FreeValue"),
		dump:         module.ExportedFunction("js_std_dump_error"),
		toStringFn:   module.ExportedFunction("JS_ToCStringLen2"),
		freeStringFn: module.ExportedFunction("JS_FreeCString"),
	}
	if f.scriptName != "" {
		runner.filename = f.scriptName
	}
	if err := runner.initializeRuntime(ctx); err != nil {
		_ = module.Close(context.Background())
		return nil, err
	}
	// Compile the source once now, so a syntax error is reported when the
	// script is saved instead of on its first request.
	if err := runner.compileSource(ctx); err != nil {
		_ = module.Close(context.Background())
		return nil, err
	}
	return runner, nil
}

// compileSource parses the source with JS_EVAL_FLAG_COMPILE_ONLY, so every
// statement is checked and a syntax error names the author's line. A
// reference that only fails at run time stays for the first call.
func (r *wasiRuntime) compileSource(ctx context.Context) error {
	values, err := r.evalProgram(ctx, r.source, jsEvalGlobal|jsEvalStrict|jsEvalCompileOnly)
	if err != nil {
		return err
	}
	value := values[0]
	if uint32(value>>32) == jsTagException {
		return fmt.Errorf("quickjs compile failed: %s", r.exceptionText(ctx))
	}
	r.releaseValue(ctx, value)
	return nil
}

func (f *wasiRuntimeFactory) close(context.Context) error { return nil }

type wasiRuntime struct {
	module       api.Module
	filename     string
	input        *memoryPipe
	output       *memoryPipe
	stdout       *memoryPipe
	source       string
	malloc       api.Function
	free         api.Function
	init         api.Function
	initialize   api.Function
	context      api.Function
	eval         api.Function
	freeJS       api.Function
	dump         api.Function
	toStringFn   api.Function
	freeStringFn api.Function
	ctxPtr       uint32
	scriptRan    bool
	scriptErr    error
	mu           sync.Mutex
}

func (r *wasiRuntime) initializeRuntime(ctx context.Context) error {
	if r.initialize != nil {
		if _, err := r.initialize.Call(ctx); err != nil {
			return fmt.Errorf("initialize wasi: %w", err)
		}
	}
	argv := []string{"qjs", "--std"}
	argvBytes := make([]byte, 4*len(argv))
	for index, argument := range argv {
		pointer, err := r.allocString(ctx, argument)
		if err != nil {
			return err
		}
		defer r.free.Call(ctx, uint64(pointer))
		putLittleEndianUint32(argvBytes[4*index:], pointer)
	}
	argvPointer, err := r.allocBytes(ctx, argvBytes)
	if err != nil {
		return err
	}
	defer r.free.Call(ctx, uint64(argvPointer))
	result, err := r.init.Call(ctx, uint64(len(argv)), uint64(argvPointer))
	if err != nil {
		return fmt.Errorf("initialize quickjs: %w", err)
	}
	if int32(result[0]) != 0 {
		return errors.New("initialize quickjs: qjs_init_argv returned an error")
	}
	result, err = r.context.Call(ctx)
	if err != nil {
		return fmt.Errorf("read quickjs context: %w", err)
	}
	r.ctxPtr = uint32(result[0])
	if r.ctxPtr == 0 {
		return errors.New("read quickjs context: context is null")
	}
	return nil
}

// Run evaluates the author's script once, then the input and the call as two
// separate programs. The embedded QuickJS silently answers undefined for later
// statements of some long multi-line programs, which is why the entry point is
// resolved in its own small program and the input is rebuilt in another one.
// The script keeps running across calls, so a top-level const is declared once.
func (r *wasiRuntime) Run(ctx context.Context, encodedCall []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	literal, err := hookInputProgram(encodedCall)
	if err != nil {
		return nil, err
	}
	r.output.Reset()
	r.stdout.Reset()
	if err := r.runScript(ctx); err != nil {
		return nil, err
	}
	if err := r.evalDiscarding(ctx, literal); err != nil {
		return nil, err
	}
	return r.evalString(ctx, hookCallProgram())
}

// runScript evaluates the author's script in its own program the first time
// this instance runs, and reports the error it threw since then. Re-evaluating
// it would redeclare a top-level const on the second call.
func (r *wasiRuntime) runScript(ctx context.Context) error {
	if !r.scriptRan {
		r.scriptRan = true
		r.scriptErr = r.evalDiscarding(ctx, r.source)
	}
	return r.scriptErr
}

// evalString evaluates source and answers the text its value reads as.
func (r *wasiRuntime) evalString(ctx context.Context, source string) ([]byte, error) {
	values, err := r.evalProgram(ctx, source, jsEvalGlobal|jsEvalStrict)
	if err != nil {
		return nil, err
	}
	value := values[0]
	if uint32(value>>32) == jsTagException {
		return nil, fmt.Errorf("quickjs evaluation failed: %s", r.exceptionText(ctx))
	}
	defer r.releaseValue(ctx, value)
	return r.readString(ctx, value)
}

// evalDiscarding runs source for its effect and drops the value it answers.
// The value is not converted to a string, because the last statement of a
// program may well answer an object and the conversion would fail.
func (r *wasiRuntime) evalDiscarding(ctx context.Context, source string) error {
	values, err := r.evalProgram(ctx, source, jsEvalGlobal|jsEvalStrict)
	if err != nil {
		return err
	}
	value := values[0]
	defer r.releaseValue(ctx, value)
	if uint32(value>>32) == jsTagException {
		return fmt.Errorf("quickjs evaluation failed: %s", r.exceptionText(ctx))
	}
	return nil
}

// evalProgram hands source to the reactor with the given evaluation flags.
func (r *wasiRuntime) evalProgram(ctx context.Context, source string, flags uint64) ([]uint64, error) {
	inputPointer, err := r.allocString(ctx, source)
	if err != nil {
		return nil, err
	}
	defer r.free.Call(ctx, uint64(inputPointer))
	filenamePointer, err := r.allocString(ctx, r.filename)
	if err != nil {
		return nil, err
	}
	defer r.free.Call(ctx, uint64(filenamePointer))
	return r.eval.Call(ctx, uint64(r.ctxPtr), uint64(inputPointer), uint64(len(source)), uint64(filenamePointer), flags)
}

// exceptionText answers the message the reactor printed for the exception it
// just returned, bounded so one deep stack cannot fill the error.
func (r *wasiRuntime) exceptionText(ctx context.Context) []byte {
	if r.dump != nil {
		_, _ = r.dump.Call(ctx, uint64(r.ctxPtr))
	}
	message := bytes.TrimSpace(r.output.Bytes())
	if len(message) == 0 {
		message = []byte("JavaScript exception")
	}
	if len(message) > 512 {
		message = message[:512]
	}
	return message
}

// releaseValue frees a value the reactor returned.
func (r *wasiRuntime) releaseValue(ctx context.Context, value uint64) {
	if r.freeJS != nil {
		_, _ = r.freeJS.Call(ctx, uint64(r.ctxPtr), value)
	}
}

// readString copies a value out as the C string it reads as.
func (r *wasiRuntime) readString(ctx context.Context, value uint64) ([]byte, error) {
	stringPointer, err := r.toString(ctx, value)
	if err != nil {
		return nil, err
	}
	if stringPointer == 0 {
		return nil, errors.New("quickjs result is not a string")
	}
	defer r.freeString(ctx, stringPointer)
	memory := r.module.Memory()
	data, ok := memory.Read(stringPointer, memory.Size()-stringPointer)
	if !ok {
		return nil, errors.New("quickjs result is outside guest memory")
	}
	if end := bytes.IndexByte(data, 0); end >= 0 {
		data = data[:end]
	}
	return bytes.Clone(data), nil
}

func (r *wasiRuntime) allocBytes(ctx context.Context, data []byte) (uint32, error) {
	values, err := r.malloc.Call(ctx, uint64(len(data)))
	if err != nil {
		return 0, err
	}
	pointer := uint32(values[0])
	if pointer == 0 {
		return 0, errors.New("quickjs malloc returned null")
	}
	if !r.module.Memory().Write(pointer, data) {
		_, _ = r.free.Call(ctx, uint64(pointer))
		return 0, errors.New("write to quickjs memory failed")
	}
	return pointer, nil
}

func putLittleEndianUint32(destination []byte, value uint32) {
	binary.LittleEndian.PutUint32(destination, value)
}

func (r *wasiRuntime) allocString(ctx context.Context, value string) (uint32, error) {
	return r.allocBytes(ctx, append([]byte(value), 0))
}

func (r *wasiRuntime) toString(ctx context.Context, value uint64) (uint32, error) {
	if r.toStringFn == nil {
		return 0, errors.New("quickjs reactor is missing JS_ToCStringLen2")
	}
	values, err := r.toStringFn.Call(ctx, uint64(r.ctxPtr), 0, value, 1)
	if err != nil {
		return 0, err
	}
	return uint32(values[0]), nil
}

func (r *wasiRuntime) freeString(ctx context.Context, pointer uint32) {
	if r.freeStringFn != nil && pointer != 0 {
		_, _ = r.freeStringFn.Call(ctx, uint64(r.ctxPtr), uint64(pointer))
	}
}

func (r *wasiRuntime) close(ctx context.Context) error {
	if r == nil || r.module == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if destroy := r.module.ExportedFunction("qjs_destroy"); destroy != nil {
		_, _ = destroy.Call(ctx)
	}
	return r.module.Close(ctx)
}

// memoryPipeLimit caps the bytes one pipe keeps. The WASM linear memory limit
// does not bound a host bytes.Buffer, so a script that loops on console.log
// would grow the Go heap until the call timeout; output past the cap is
// dropped and the script keeps running.
const memoryPipeLimit = 64 << 10

// memoryPipe provides WASI descriptors backed only by in-memory bytes.
type memoryPipe struct {
	mu      sync.Mutex
	buffer  bytes.Buffer
	dropped bool
}

func newMemoryPipe() *memoryPipe {
	return &memoryPipe{}
}

func (p *memoryPipe) Read([]byte) (int, error) {
	return 0, errors.New("stdin is disabled")
}

func (p *memoryPipe) Write(data []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if remaining := memoryPipeLimit - p.buffer.Len(); remaining <= 0 {
		p.dropped = true
		return len(data), nil
	} else if len(data) > remaining {
		_, _ = p.buffer.Write(data[:remaining])
		p.dropped = true
		return len(data), nil
	}
	return p.buffer.Write(data)
}

func (p *memoryPipe) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buffer.Reset()
	p.dropped = false
}

func (p *memoryPipe) Bytes() []byte {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buffer.Bytes()
}
