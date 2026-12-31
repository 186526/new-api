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

	"github.com/186526/new-api/relaykit/ir"
)

// hookjsInputLimit bounds the JSON a script is handed. The QuickJS instance
// has 64 MiB of linear memory (DefaultMemoryLimitPages), and the source string,
// its parsed object and the author's copy of it all live there at once, so a
// larger input would leave too little room for the call itself.
const hookjsInputLimit = 1 << 20

// hookInputProgram answers the program that stores the input object in
// globalThis.__hookInput. The JSON text travels as one ASCII-only string
// literal: the embedded QuickJS does not read a literal UTF-8 source string,
// and a byte-per-number array would expand a 1 MiB body to several megabytes of
// source for every request.
func hookInputProgram(encodedCall []byte) (string, error) {
	if len(encodedCall) > hookjsInputLimit {
		return "", errors.New("hook input exceeds 1 MiB")
	}
	if !utf8.Valid(encodedCall) {
		return "", errors.New("hook input is not valid UTF-8")
	}
	return hookInputLiteralPrefix + asciiJSONLiteral(encodedCall) + hookInputLiteralSuffix + hookInputLiteralMarker, nil
}

// hookCallProgram answers the program that resolves the entry point for the
// kind of the input already in globalThis.__hookInput, calls it and stores the
// JSON text of its answer in globalThis.__hookResult. It carries no input of
// its own, so a call decodes the bytes once.
func hookCallProgram() string {
	return "function __newapiHook(name){var entry=globalThis[name];return typeof entry===\"function\"?entry:undefined;}\n" +
		"var __kind=globalThis.__hookInput.kind;\n" +
		"var __entry=__kind===\"response\"||__kind===\"observe\"?__newapiHook(\"responseHook\"):__kind===\"redact\"?__newapiHook(\"redactHook\"):__kind===\"upstream_request\"?__newapiHook(\"upstreamRequestHook\"):__kind===\"upstream_error\"?__newapiHook(\"upstreamErrorHook\"):__newapiHook(\"requestHook\");\n" +
		"__entry=__entry||__newapiHook(\"hook\");\n" +
		"globalThis.__hookResult=undefined;globalThis.__hookFailure=undefined;\n" +
		"__dispatch(globalThis.__hookInput,__entry).then(value=>{globalThis.__hookResult=JSON.stringify(value)}).catch(err=>{globalThis.__hookFailure=String(err)})\n"
}

// hookInputLiteralPrefix, the literal and hookInputLiteralSuffix form the
// JavaScript that parses the input. The literal is pure ASCII: printable
// characters travel unchanged, a quote or a backslash takes a backslash, and
// everything else becomes one or two \\uXXXX escapes. The marker ends the
// statement on a line of its own: the embedded QuickJS answers an empty string
// for a JSON.parse call that starts a longer, multi-line program.
const hookInputLiteralPrefix = "globalThis.__hookInput=JSON.parse("
const hookInputLiteralSuffix = ")"
const hookInputLiteralMarker = "\n"

// asciiJSONLiteral spells the JSON text as an ASCII-only JavaScript string
// literal. Escaping every non-ASCII rune keeps the source valid for the
// embedded QuickJS, which reads a source string byte by byte, and avoids the
// multi-megabyte byte array the previous encoding built for the same input.
func asciiJSONLiteral(encodedCall []byte) string {
	var literal strings.Builder
	literal.Grow(len(encodedCall) + 2)
	literal.WriteByte('"')
	for _, char := range string(encodedCall) {
		switch {
		case char == '"':
			literal.WriteString(`\"`)
		case char == '\\':
			literal.WriteString(`\\`)
		case char >= 0x20 && char < 0x7F:
			literal.WriteByte(byte(char))
		case char <= 0xFFFF:
			fmt.Fprintf(&literal, `\u%04x`, char)
		default:
			high, low := utf16.EncodeRune(char)
			fmt.Fprintf(&literal, `\u%04x\u%04x`, high, low)
		}
	}
	literal.WriteByte('"')
	return literal.String()
}

// encodedCallBytes answers the bytes a program carries, so a test reads the
// input without a JavaScript engine.
func encodedCallBytes(program string) ([]byte, error) {
	start := strings.Index(program, hookInputLiteralPrefix)
	if start < 0 {
		return nil, errors.New("the program carries no input bytes")
	}
	encoded, _, err := parseASCIIJSONLiteral(program[start+len(hookInputLiteralPrefix):])
	return encoded, err
}

// parseASCIIJSONLiteral reads one string literal as asciiJSONLiteral wrote it.
// A surrogate pair is joined back into one character, so the bytes compare
// equal to the JSON text the program carries. The second answer is the number
// of bytes the literal occupies, quotes included.
func parseASCIIJSONLiteral(literal string) ([]byte, int, error) {
	if len(literal) == 0 || literal[0] != '"' {
		return nil, 0, errors.New("the program carries no input literal")
	}
	encoded := make([]byte, 0, len(literal))
	index := 1
	for index < len(literal) {
		char := literal[index]
		if char == '"' {
			return encoded, index + 1, nil
		}
		if char != '\\' {
			encoded = append(encoded, char)
			index++
			continue
		}
		index++
		if index >= len(literal) {
			return nil, 0, errors.New("the literal ends with a backslash")
		}
		switch literal[index] {
		case '"':
			encoded = append(encoded, '"')
			index++
		case '\\':
			encoded = append(encoded, '\\')
			index++
		case 'u':
			char, width, err := readEscapedRune(literal[index+1:])
			if err != nil {
				return nil, 0, err
			}
			encoded = utf8.AppendRune(encoded, char)
			index += 1 + width
		default:
			return nil, 0, fmt.Errorf("unsupported escape \\%c", literal[index])
		}
	}
	return nil, 0, errors.New("the literal is not closed")
}

// readEscapedRune reads the four hex digits of one \\uXXXX escape, joining a
// surrogate pair when the next escape is its low half. It answers the rune and
// the number of bytes it consumed.
func readEscapedRune(rest string) (rune, int, error) {
	if len(rest) < 4 {
		return 0, 0, errors.New("invalid \\u escape")
	}
	value, err := strconv.ParseUint(rest[:4], 16, 32)
	if err != nil {
		return 0, 0, errors.New("invalid \\u escape")
	}
	char := rune(value)
	if char < 0xD800 || char > 0xDBFF || len(rest) < 10 || rest[4] != '\\' || rest[5] != 'u' {
		return char, 4, nil
	}
	low, err := strconv.ParseUint(rest[6:10], 16, 32)
	if err != nil {
		return 0, 0, errors.New("invalid surrogate pair")
	}
	return utf16.DecodeRune(char, rune(low)), 10, nil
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
	factory func(context.Context) (runnerFactory, error)
}

// Runtime is a Hook implementation backed by reusable QuickJS instances.
type Runtime struct {
	chained bool
	source  string
	config  Config
	factory runnerFactory
	pool    *instancePool[runner]
}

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
	factory, err := bundle.factory(ctx)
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
	compiled, err := transformSource(source)
	if err != nil {
		return nil, err
	}
	return newRuntimeWithFactory(compiled, normalized, factory), nil
}

func newRuntimeWithFactory(source string, config Config, factory runnerFactory) *Runtime {
	return &Runtime{
		source: source, chained: strings.Contains(source, "addHook"),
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
// high half as ED A0.. ED 80.. and a low half as ED B0.. ED 80.., which no
// UTF-8 reader accepts, so an emoji arrives as six bytes. The wasm is fixed, so
// the host repairs every answer: a high half followed by a low half becomes the
// character, a half without its partner becomes U+FFFD, and text that is
// already valid UTF-8 passes through untouched.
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

// readWTF8CodeUnit reads one surrogate half, which the runtime writes as the
// three-byte ED A0.. / ED B0.. form: ED carries five bits, the continuation
// bytes six each. Any other bytes are ordinary UTF-8 and answer no width.
func readWTF8CodeUnit(data []byte) (rune, int) {
	if len(data) < 3 || data[0] != 0xED || data[1] < 0xA0 || data[1] > 0xBF || data[2] < 0x80 || data[2] > 0xBF {
		return 0, 0
	}
	return 0xD000 | rune(data[1]&0x3F)<<6 | rune(data[2]&0x3F), 3
}

// Request evaluates the installed script against one request.
func (r *Runtime) Request(ctx context.Context, input RequestHookInput) (RequestHookResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return RequestHookResult{}, err
	}
	var media *ir.DecisionMedia
	if !r.chained && decisionRoute(ctx, input.Info) {
		var err error
		input.Body, media, err = ir.DecisionHookBody(input.Body)
		if err != nil {
			return RequestHookResult{}, err
		}
	}
	result, err := r.dispatch(ctx, requestScriptCall(input))
	if err != nil {
		return RequestHookResult{}, err
	}
	reply, err := decodeRequestResult(result)
	if err == nil && media != nil && reply.Action == RequestActionRewrite && len(reply.Body) > 0 {
		reply.Body, err = media.Restore(reply.Body)
	}
	return reply, err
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
	result, err := r.dispatch(ctx, responseScriptCall(input))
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
	result, err := r.dispatch(ctx, observeScriptCall(input))
	if err != nil {
		return ObserveResult{}, err
	}
	return decodeObserveResult(result)
}

// UpstreamRequest asks the installed script to repair the outbound request
// about to be sent. Only the administrator may bind this kind, so the caller
// passes the parsed answer straight to the request builder.
func (r *Runtime) UpstreamRequest(ctx context.Context, input UpstreamRequestInput) (UpstreamRequestResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var media *ir.DecisionMedia
	if len(input.Body) > 0 && decisionRoute(ctx, input.Info) {
		var err error
		input.Body, media, err = ir.DecisionHookBody(input.Body)
		if err != nil {
			return UpstreamRequestResult{}, err
		}
	}
	result, err := r.dispatch(ctx, upstreamRequestScriptCall(input))
	if err != nil {
		return UpstreamRequestResult{}, err
	}
	reply, err := decodeUpstreamRequestResult(result)
	if err == nil && media != nil && reply.Action == RequestActionRewrite && len(reply.Body) > 0 {
		reply.Body, err = media.Restore(reply.Body)
	}
	return reply, err
}

// UpstreamError asks the installed script how a failed upstream attempt should
// be classified: retried elsewhere, passed through, or failed with a rewritten
// message.
func (r *Runtime) UpstreamError(ctx context.Context, input UpstreamErrorInput) (UpstreamErrorResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result, err := r.dispatch(ctx, upstreamErrorScriptCall(input))
	if err != nil {
		return UpstreamErrorResult{}, err
	}
	return decodeUpstreamErrorResult(result)
}

// Redact asks the installed script for extra spans over the request strings.
// The script answers only spans; the host performs every replacement.
func (r *Runtime) Redact(ctx context.Context, input RedactHookInput) ([]RedactMatch, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result, err := r.dispatch(ctx, redactScriptCall(input))
	if err != nil {
		return nil, err
	}
	return decodeRedactResult(result)
}

func (r *Runtime) run(ctx context.Context, encodedCall []byte) ([]byte, error) {
	if r.config.inputLimit != 0 && len(encodedCall) > r.config.inputLimit {
		return nil, errLargeInput
	}
	if r.config.actions != 0 {
		ctx = context.WithValue(ctx, actionLimitKey{}, r.config.actions)
	}
	callCtx, cancel := callContext(ctx, r.config.Timeout)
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

func decisionRoute(ctx context.Context, info HookInfo) bool {
	if call := executionOf(ctx); call != nil && call.route.Family == ir.Decision {
		return true
	}
	return ir.RouteForPath(info.Path).Family == ir.Decision
}
