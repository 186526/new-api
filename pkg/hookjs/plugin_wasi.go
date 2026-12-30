//go:build hookjs_wasi

package hookjs

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/evanw/esbuild/pkg/api"
	wasm "github.com/tetratelabs/wazero/api"
)

//go:embed plugin.js
var pluginPrelude string

const pluginPayloadLimit = 32 << 20

// NewPlugin caches the transformed module and shares compiled WASM only.
func NewPlugin(ctx context.Context, source string, timeout time.Duration, memoryMiB int) (*Plugin, error) {
	if memoryMiB == 0 {
		memoryMiB = 64
	}
	if memoryMiB < 1 || memoryMiB > 1024 {
		return nil, fmt.Errorf("invalid plugin memory limit %d MiB", memoryMiB)
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	result := api.Transform(source, api.TransformOptions{
		Sourcefile: "plugin.js", Loader: api.LoaderJS, Target: api.ES2020, Format: api.FormatIIFE,
		GlobalName: "__module", Charset: api.CharsetASCII, LegalComments: api.LegalCommentsNone,
	})
	if len(result.Errors) > 0 {
		return nil, errors.New(api.FormatMessages(result.Errors, api.FormatMessagesOptions{Kind: api.ErrorMessage})[0])
	}
	factory, err := globalWASIFactory(ctx, uint32(memoryMiB)*16)
	if err != nil {
		return nil, err
	}
	return &Plugin{pool: newInstancePool[runner](1, DefaultIdleTimeout, time.Now), factory: factory, program: pluginPrelude + "\n" + string(result.Code), timeout: timeout}, nil
}

type pluginInvocation struct {
	host      pluginHost
	timer     *time.Timer
	remaining time.Duration
	started   time.Time
	pending   []byte
	calls     int
}

// Each cached plugin owns one isolated realm per worker. Host capabilities are call-scoped.
func (p *Plugin) Execute(ctx context.Context, op string, path []string, args json.RawMessage, host pluginHost) (json.RawMessage, error) {
	if len(args) > pluginPayloadLimit {
		return nil, errors.New("plugin input exceeds limit")
	}
	input, err := json.Marshal(struct {
		Op   string          `json:"op"`
		Path []string        `json:"path"`
		Args json.RawMessage `json:"args"`
	}{op, path, args})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	call := &pluginInvocation{host: host, started: time.Now(), remaining: p.timeout}
	call.timer = time.AfterFunc(p.timeout, func() { cancel(context.DeadlineExceeded) })
	defer call.timer.Stop()
	ctx = context.WithValue(ctx, utilityKey{}, call)
	output, err := p.invoke(ctx, input)
	if cause := context.Cause(ctx); cause != nil {
		return nil, cause
	}
	return output, err
}

func (p *Plugin) invoke(ctx context.Context, input []byte) (json.RawMessage, error) {
	reserved, err := p.pool.acquire(ctx)
	if err != nil {
		return nil, err
	}
	if reserved == nil {
		instance, createErr := p.factory.newRunner(ctx, p.program)
		if createErr != nil {
			p.pool.releaseAdmission()
			return nil, createErr
		}
		p.pool.constructed()
		reserved = &pooledInstance[runner]{value: instance}
	}
	engine := reserved.value.(*wasiRuntime)
	reusable := false
	defer func() {
		if reusable && ctx.Err() == nil {
			p.pool.put(engine)
			return
		}
		p.pool.discard(engine)
	}()
	engine.output.Reset()
	engine.stdout.Reset()
	if err = engine.runScript(ctx); err != nil {
		return nil, err
	}
	output, err := engine.evalString(ctx, "__invoke(JSON.parse("+asciiJSONLiteral(input)+"))")
	if err != nil {
		return nil, err
	}
	if len(output) > pluginPayloadLimit || !json.Valid(output) {
		return nil, errors.New("invalid or oversized plugin result")
	}
	reusable = engine.module.Memory().Size() <= 16<<20
	return output, nil
}

// The C bridge has a 128 KiB output buffer. Empty calls drain an existing reply
// and never repeat a side effect.
func (call *pluginInvocation) exchange(module wasm.Module, pointer, size, output, capacity uint32) int32 {
	if size > 0 {
		if call.host == nil || size > pluginPayloadLimit || call.calls >= 1024 {
			return -1
		}
		data, ok := module.Memory().Read(pointer, size)
		if !ok || !call.callHost(data) {
			return -1
		}
	}
	count := min(len(call.pending), int(capacity))
	for count > 0 && count < len(call.pending) && !utf8.RuneStart(call.pending[count]) {
		count--
	}
	if !module.Memory().Write(output, call.pending[:count]) {
		return -1
	}
	call.pending = call.pending[count:]
	return int32(count)
}

func (call *pluginInvocation) callHost(data []byte) bool {
	var pair []json.RawMessage
	var name string
	if json.Unmarshal(data, &pair) != nil || len(pair) != 2 || json.Unmarshal(pair[0], &name) != nil {
		return false
	}
	call.calls++
	if !call.timer.Stop() {
		return false
	}
	call.remaining -= time.Since(call.started)
	if call.remaining <= 0 {
		call.timer.Reset(0)
		return false
	}
	result, err := call.host(name, pair[1])
	call.started = time.Now()
	call.timer.Reset(call.remaining)
	if err != nil {
		call.pending, _ = json.Marshal(map[string]string{"error": err.Error()})
		return true
	}
	if len(result) > pluginPayloadLimit {
		return false
	}
	call.pending, err = json.Marshal(map[string]json.RawMessage{"value": result})
	return err == nil
}
