package hookjs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"unicode/utf16"
	"unicode/utf8"
)

// hookjsInputLimit bounds the JSON a script is handed. The QuickJS instance
// has 64 MiB of linear memory (DefaultMemoryLimitPages) and the input travels
// as one byte per array element, so the number literal itself is about four
// times the payload; a larger one would run out while the array is built. The
// embedded QuickJS runtime carries neither atob nor TextDecoder, which is why
// the bytes are read one at a time instead of passing the text itself.
const hookjsInputLimit = 1 << 20

// hookInputProgram answers the program that stores the input object in
// globalThis.__hookInput.
func hookInputProgram(encodedCall []byte) (string, error) {
	if len(encodedCall) > hookjsInputLimit {
		return "", errors.New("hook input exceeds 1 MiB")
	}
	if !utf8.Valid(encodedCall) {
		return "", errors.New("hook input is not valid UTF-8")
	}
	return "globalThis.__hookInput=" + encodedCallLiteral(encodedCall) + hookInputLiteralMarker, nil
}

// hookCallProgram answers the program that resolves the entry point for the
// kind of the input already in globalThis.__hookInput, calls it and stores the
// JSON text of its answer in globalThis.__hookResult. It carries no input of
// its own, so a call decodes the bytes once.
func hookCallProgram() string {
	return "function __newapiHook(name){var entry=globalThis[name];return typeof entry===\"function\"?entry:undefined;}\n" +
		"var __kind=globalThis.__hookInput.kind;\n" +
		"var __entry=__kind===\"response\"||__kind===\"observe\"?__newapiHook(\"responseHook\"):__newapiHook(\"requestHook\");\n" +
		"__entry=__entry||__newapiHook(\"hook\");\n" +
		"if(typeof __entry!==\"function\"){throw new Error(\"missing requestHook, responseHook, or hook\");}\n" +
		"globalThis.__hookResult=JSON.stringify(__entry(globalThis.__hookInput))\n"
}

// hookInputLiteralPrefix, the byte list and hookInputLiteralSuffix form the
// JavaScript that rebuilds the JSON text of the input. The bytes are numbers
// joined with commas, read one at a time so a multi-byte character reads back
// byte by byte, and the marker ends the statement on a line of its own: the
// embedded QuickJS answers an empty string for a JSON.parse call that starts a
// longer, multi-line program.
const hookInputLiteralPrefix = "JSON.parse((function(){var bytes=["
const hookInputLiteralSuffix = "],text='',index=0;while(index<bytes.length){text+=String.fromCharCode(bytes[index]);index=index+1;}return text;})())"
const hookInputLiteralMarker = "\n"

// encodedCallLiteral answers the JavaScript expression the input object is
// parsed from.
//
// The embedded QuickJS does not read literal UTF-8 in a source string, and an
// escape such as \\u4e2d survives parsing as those six characters, so the
// bytes travel as numbers instead.
func encodedCallLiteral(encodedCall []byte) string {
	var values strings.Builder
	for index, value := range encodedCall {
		if index > 0 {
			values.WriteByte(',')
		}
		values.WriteString(strconv.Itoa(int(value)))
	}
	return hookInputLiteralPrefix + values.String() + hookInputLiteralSuffix
}

// encodedCallBytes answers the bytes a program carries, so a test reads the
// input without a JavaScript engine.
func encodedCallBytes(program string) ([]byte, error) {
	start := strings.Index(program, hookInputLiteralPrefix)
	end := strings.Index(program, hookInputLiteralSuffix)
	if start < 0 || end < start {
		return nil, errors.New("the program carries no input bytes")
	}
	encoded := make([]byte, 0)
	for _, field := range strings.Split(program[start+len(hookInputLiteralPrefix):end], ",") {
		value, err := strconv.Atoi(strings.TrimSpace(field))
		if err != nil || value < 0 || value > 0xFF {
			return nil, errors.New("the program carries a byte outside 0..255")
		}
		encoded = append(encoded, byte(value))
	}
	return encoded, nil
}

// isLoneSurrogate reports whether data starts with the WTF-8 form of a
// surrogate half, which UTF-8 readers reject.
func isLoneSurrogate(data []byte) bool {
	return len(data) >= 3 && data[0] == 0xED && data[1] >= 0xA0 && data[1] <= 0xBF
}

// readLoneSurrogate answers the surrogate half a WTF-8 encoding spells, or
// U+FFFD when the bytes encode a different replacement character.
func readLoneSurrogate(data []byte) rune {
	if len(data) < 3 || data[0] != 0xED {
		return utf8.RuneError
	}
	return rune(data[1]&0x3F)<<6 | rune(data[2]&0x3F)
}

// runner executes one pre-encoded ScriptCall. A production runner owns the
// QuickJS module. Tests can replace it without the wasm payload.
type runner interface {
	Run(ctx context.Context, encodedCall []byte) ([]byte, error)
	close(ctx context.Context) error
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
	return newRuntime(ctx, source, config, false)
}

// newWithMode answers NewWithConfig, optionally building a runtime that
// compiles the script without running it.
func newWithMode(ctx context.Context, source string, compileOnly bool) (*Runtime, error) {
	return newRuntime(ctx, source, Config{}, compileOnly)
}

func newRuntime(ctx context.Context, source string, config Config, compileOnly bool) (*Runtime, error) {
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
	if compileOnly {
		if asCompileOnly, ok := factory.(interface {
			withCompileOnly(bool) runnerFactory
		}); ok {
			factory = asCompileOnly.withCompileOnly(true)
		}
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

// repairWTF8Surrogates turns the halves this QuickJS build writes for a
// surrogate pair back into one character. The embedded runtime reaches UTF-8
// through a narrow code-unit path: JS_ToCStringLen2 and its JSON writer emit a
// high half as ED A0.. and a low half as ED B0.. plus six bits, which no UTF-8
// reader accepts, so an emoji arrives as bytes ED A0.. ED B9... The wasm is
// fixed, so the host repairs every answer: a high half followed by a low half
// becomes the character, a half without its partner becomes U+FFFD, and text
// that is already valid UTF-8 passes through untouched. The C0.. form denotes
// a 12-bit unit of the same kind.
func repairWTF8Surrogates(data []byte) []byte {
	if !bytes.Contains(data, []byte("\xed")) {
		return data
	}
	repaired := make([]byte, 0, len(data))
	for index := 0; index < len(data); {
		surrogate, width := readWTF8CodeUnit(data[index:])
		if width == 0 {
			code, size := utf8.DecodeRune(data[index:])
			repaired = utf8.AppendRune(repaired, code)
			index += size
			continue
		}
		if surrogate < 0xDC00 {
			low, lowWidth := readWTF8CodeUnit(data[index+width:])
			if low >= 0xDC00 && low <= 0xDFFF && lowWidth > 0 {
				repaired = utf8.AppendRune(repaired, utf16.DecodeRune(surrogate, low))
				index += width + lowWidth
				continue
			}
		}
		repaired = utf8.AppendRune(repaired, utf8.RuneError)
		index += width
	}
	return repaired
}

// readWTF8CodeUnit reads one surrogate half: the ED A0.. / ED B0.. three-byte
// form, or the C0.. / D8.. DB.. two-byte form the runtime writes elsewhere.
func readWTF8CodeUnit(data []byte) (rune, int) {
	if len(data) >= 3 && data[0] == 0xED && data[1] >= 0xA0 && data[1] <= 0xBF && data[2] >= 0x80 && data[2] <= 0xBF {
		return rune(data[1]&0x0F)<<6 | rune(data[2]&0x3F), 3
	}
	if len(data) >= 2 && (data[0] == 0xC0 || data[0] >= 0xD8 && data[0] <= 0xDB) && data[1] >= 0x80 && data[1] <= 0xBF {
		return rune(data[0]&0x1F)<<6 | rune(data[1]&0x3F), 2
	}
	return 0, 0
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

// Observe offers the parsed end of a stream to the response Hook. The stream
// has already been written to the client, so the only outcomes are pass and
// annotate with a note for the consume log.
func (r *Runtime) Observe(ctx context.Context, input ObserveInput) (ObserveResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return ObserveResult{}, err
	}
	encoded, err := encodeScriptCall(observeScriptCall(input))
	if err != nil {
		return ObserveResult{}, err
	}
	result, err := r.run(ctx, encoded)
	if err != nil {
		return ObserveResult{}, err
	}
	return decodeObserveResult(result)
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
