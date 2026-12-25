//go:build hookjs_wasi

package hookjs

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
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
	// utilities answers globalThis.__newapiUtil. A user script's factory
	// answers only the hash and base64 functions.
	utilities hostUtility
	// hookConfig is the administrator's __hookConfig JSON, passed on to every
	// instance the factory creates.
	hookConfig string
}

type wasiRuntimeLoader struct {
	mu          sync.Mutex
	runtime     *wasiRuntimeFactory
	userRuntime *wasiRuntimeFactory
}

var wasiLoader = &wasiRuntimeLoader{}

func bundledWASIRuntime(ctx context.Context) (*runtimeBundle, error) {
	if len(quickjsWASM) == 0 {
		return nil, ErrRuntimeNotBundled
	}
	return &runtimeBundle{factory: func() (runnerFactory, error) {
		return globalWASIFactory(ctx, DefaultMemoryLimitPages)
	}}, nil
}

// bundledWASIUserRuntime answers the same payload with the smaller memory
// ceiling one user script runs in. Every user script shares it, so the
// process's user instances live in a runtime whose instances cannot grow past
// 16 MiB each.
func bundledWASIUserRuntime(ctx context.Context) (*runtimeBundle, error) {
	if len(quickjsWASM) == 0 {
		return nil, ErrRuntimeNotBundled
	}
	return &runtimeBundle{factory: func() (runnerFactory, error) {
		return globalWASIFactory(ctx, UserQuickJSMemoryPages)
	}}, nil
}

// globalWASIFactory answers the shared factory for a memory ceiling, building
// it on first use.
func globalWASIFactory(ctx context.Context, memoryPages uint32) (runnerFactory, error) {
	wasiLoader.mu.Lock()
	defer wasiLoader.mu.Unlock()
	if memoryPages == UserQuickJSMemoryPages {
		if wasiLoader.userRuntime != nil {
			return wasiLoader.userRuntime, nil
		}
		factory, err := newWASIRuntimeFactory(ctx, memoryPages)
		if err != nil {
			return nil, err
		}
		wasiLoader.userRuntime = factory
		return factory, nil
	}
	if wasiLoader.runtime != nil {
		return wasiLoader.runtime, nil
	}
	factory, err := newWASIRuntimeFactory(ctx, memoryPages)
	if err != nil {
		return nil, err
	}
	wasiLoader.runtime = factory
	return factory, nil
}

func newWASIRuntimeFactory(ctx context.Context, memoryPages uint32) (*wasiRuntimeFactory, error) {
	cache, ok := processCompilationCache.(wazero.CompilationCache)
	if !ok {
		cache = wazero.NewCompilationCache()
		processCompilationCache = cache
	}
	runtime := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().
		WithCompilationCache(cache).
		WithMemoryLimitPages(memoryPages).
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
	copied.utilities.scriptKey = name
	return &copied
}

// withConfig answers a copy whose instances see the administrator's JSON as
// globalThis.__hookConfig.
func (f *wasiRuntimeFactory) withConfig(config string) runnerFactory {
	copied := *f
	copied.hookConfig = config
	return &copied
}

// withUtilities answers a copy whose instances can reach the host utilities,
// limited to the functions allowAdmin permits.
func (f *wasiRuntimeFactory) withUtilities(allowAdmin bool) runnerFactory {
	copied := *f
	copied.utilities = hostUtility{Allowed: allowAdmin}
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
		WithStderr(output).
		WithSysNanosleep().
		WithSysWalltime())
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
	runner.utilities = f.utilities
	runner.hookConfig = f.hookConfig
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
	utilities    hostUtility
	// hookConfig is the administrator's read-only JSON, injected as
	// globalThis.__hookConfig; it is empty for a user script.
	hookConfig string
	// utilitiesDeclared records that this instance already holds the host
	// utility object, so a later call does not redeclare a global const.
	utilitiesDeclared bool
	// hookUtilitiesDeclared records that hookUtils and __hookConfig are loaded.
	hookUtilitiesDeclared bool
	mu                    sync.Mutex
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
	if err := r.declareUtilities(ctx); err != nil {
		return nil, err
	}
	if err := r.declareHookUtilities(ctx); err != nil {
		return nil, err
	}
	if err := r.runScript(ctx); err != nil {
		return nil, err
	}
	if err := r.evalDiscarding(ctx, literal); err != nil {
		return nil, err
	}
	return r.evalString(ctx, hookCallProgram())
}

// declareUtilities installs globalThis.__newapiUtil once per instance, before
// the author's script runs, so a top-level call sees it.
func (r *wasiRuntime) declareUtilities(ctx context.Context) error {
	if r.utilitiesDeclared {
		return nil
	}
	r.utilitiesDeclared = true
	return r.evalDiscarding(ctx, hostUtilityProgram(r.utilities))
}

// declareHookUtilities installs hookUtils (and the administrator's __hookConfig)
// once per instance, after __newapiUtil and before the author's script runs.
func (r *wasiRuntime) declareHookUtilities(ctx context.Context) error {
	if r.hookUtilitiesDeclared {
		return nil
	}
	r.hookUtilitiesDeclared = true
	return r.evalDiscarding(ctx, hookUtilitiesProgram(r.utilities, r.hookConfig))
}

// hookUtilitiesProgram installs the hookUtils object over __newapiUtil and the
// administrator's read-only __hookConfig, once per instance before the
// author's script runs.
func hookUtilitiesProgram(utilities hostUtility, config string) string {
	configLine := "globalThis.__hookConfig=undefined;\n"
	if config != "" {
		configLine = "globalThis.__hookConfig=" + config + ";\n"
	}
	return configLine +
		"globalThis.hookUtils={\n" +
		"sha256:function(t){return " + utilityCall("sha256", "String(t)") + ";},\n" +
		"base64_encode:function(t){return " + utilityCall("base64_encode", "String(t)") + ";},\n" +
		"base64_decode:function(t){return " + utilityCall("base64_decode", "String(t)") + ";},\n" +
		"hmac_sha256:function(d,k){return " + utilityCall("hmac_sha256", "String(d)", "String(k)") + ";},\n" +
		"uuid:function(){return " + utilityCall("uuid", `""`, `""`) + ";},\n" +
		"kv:{\n" +
		"get:function(k){var r=" + utilityCall("kv_get", "String(k)") + ";return r&&r.found?r.value:undefined;},\n" +
		"set:function(k,v,o){return " + utilityCall("kv_set", "String(k)", "JSON.stringify({value:String(v),ttl_ms:(o&&Number(o.ttl_ms))||0})") + `==="true";},\n` +
		"delete:function(k){return " + utilityCall("kv_delete", "String(k)") + `==="true";}\n` +
		"}\n" +
		"};\n"
}

// utilityCall spells one __newapiUtil call. A kv_* host answer is already JSON,
// so the script receives it as an object rather than a string.
func utilityCall(name string, arguments ...string) string {
	answer := "globalThis.__newapiUtil(" + strconv.Quote(name) + ","
	if strings.HasPrefix(name, "kv_") {
		return "JSON.parse(" + answer + strings.Join(arguments, ",") + "))"
	}
	return answer + strings.Join(arguments, ",") + ")"
}

// hostUtilityProgram answers the program that installs __newapiUtil. The
// function answers undefined for a name the instance may not use, so a script
// sees a missing value rather than a host error.
func hostUtilityProgram(utilities hostUtility) string {
	callable := make(map[string]bool, 5)
	callable["sha256"] = true
	callable["base64_encode"] = true
	callable["base64_decode"] = true
	if utilities.Allowed {
		callable["hmac_sha256"] = true
		callable["uuid"] = true
		callable["kv_get"] = true
		callable["kv_set"] = true
		callable["kv_delete"] = true
	}
	names := make([]string, 0, len(callable))
	for name := range callable {
		names = append(names, name)
	}
	sort.Strings(names)
	entries := make([]string, 0, len(names))
	for _, name := range names {
		entries = append(entries, fmt.Sprintf("%q:%q", name, name))
	}
	return "globalThis.__newapiHostAnswer=undefined;\n" +
		"globalThis.__newapiUtil=function(name,first,second){var allowed=({" + strings.Join(entries, ",") + "});" +
		"if(!allowed[name]){return undefined;}" +
		"if(globalThis.__newapiHostAnswer===undefined){" +
		"throw \"" + hostRequestTag + "\"+JSON.stringify([name,String(first===undefined?\"\":first),String(second===undefined?\"\":second)]);" +
		"}" +
		"var value=globalThis.__newapiHostAnswer;globalThis.__newapiHostAnswer=undefined;return value;};\n"
}

// runScript evaluates the author's script in its own program the first time
// this instance runs, and reports the error it threw since then. Re-evaluating
// it would redeclare a top-level const on the second call.
func (r *wasiRuntime) runScript(ctx context.Context) error {
	if !r.scriptRan {
		r.scriptRan = true
		_, r.scriptErr = r.evalSequence(ctx, func() ([]uint64, error) {
			return r.evalProgram(ctx, r.source, jsEvalGlobal|jsEvalStrict)
		})
	}
	return r.scriptErr
}

// evalString evaluates source and answers the text its value reads as.
func (r *wasiRuntime) evalString(ctx context.Context, source string) ([]byte, error) {
	values, err := r.evalSequence(ctx, func() ([]uint64, error) {
		return r.evalProgram(ctx, source, jsEvalGlobal|jsEvalStrict)
	})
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
	_, err := r.evalSequence(ctx, func() ([]uint64, error) {
		return r.evalProgram(ctx, source, jsEvalGlobal|jsEvalStrict)
	})
	return err
}

// hostRequestTag prefixes the exception a script throws when it asks the host
// for a utility. The tag keeps a program that throws this string apart from an
// ordinary failure even when the script's own code is what throws it.
const hostRequestTag = "newapi-host:"

// hostRequestFieldLimit bounds one field of a request, so a script cannot
// pass a megabyte through the exception path.
const hostRequestFieldLimit = 64 << 10

// evalSequence evaluates one program, answering every host utility it asks for
// and replaying it from the start. Each replay answers one more call, so the
// loop ends when the program finishes or throws something else.
func (r *wasiRuntime) evalSequence(ctx context.Context, evaluate func() ([]uint64, error)) ([]uint64, error) {
	answered := 0
	for {
		values, err := evaluate()
		if err == nil {
			return values, nil
		}
		name, first, second, ok := parseHostRequest(err)
		if !ok {
			return nil, err
		}
		if answered >= utilityUDPLimit {
			return nil, fmt.Errorf("quickjs script asked for more than %d host utilities", utilityUDPLimit)
		}
		value, ok := r.utilities.call(name, first, second)
		if !ok {
			return nil, fmt.Errorf("quickjs host utility %q failed", name)
		}
		if err := r.evalDiscarding(ctx, hostAnswerProgram(value)); err != nil {
			return nil, err
		}
		answered++
	}
}

// hostAnswerProgram stores the answer a utility returned where the next replay
// reads it.
func hostAnswerProgram(value string) string {
	return "globalThis.__newapiHostAnswer=" + asciiJSONLiteral([]byte(value)) + ";\n"
}

// parseHostRequest reads a host request out of a QuickJS exception message.
func parseHostRequest(err error) (name, first, second string, ok bool) {
	message := err.Error()
	index := strings.Index(message, hostRequestTag)
	if index < 0 {
		return "", "", "", false
	}
	payload := strings.TrimSpace(message[index+len(hostRequestTag):])
	var fields []string
	if json.Unmarshal([]byte(payload), &fields) != nil || len(fields) != 3 {
		return "", "", "", false
	}
	for _, field := range fields {
		if len(field) > hostRequestFieldLimit {
			return "", "", "", false
		}
	}
	return fields[0], fields[1], fields[2], true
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
