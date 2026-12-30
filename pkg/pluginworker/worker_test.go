//go:build hookjs_wasi

package pluginworker

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	"github.com/stretchr/testify/require"
)

func enable(t testing.TB) {
	t.Helper()
	Register()
	t.Cleanup(func() { pluginkit.SetSandboxCompiler(nil) })
}

func TestPluginHostCallbacks(t *testing.T) {
	enable(t)
	engine, err := pluginkit.Compile(`
 export const info = {name:"sample"};
 export const native={ render(value){
    const key = utils.hmacSHA256("hello","test","bytes")
    return { msg:value, signature:utils.hmacSHA256("hello",key),
      time:utils.unixNow(), clone:utils.json.clone([7]),cap:utils.hasCapability("json-clone@1")}
 }};
 `, pluginkit.Options{Now: func() time.Time { return time.Unix(22, 0) }})
	require.NoError(t, err)
	require.True(t, engine.HasExport("info"))
	require.True(t, engine.Sandboxed())
	_, err = engine.Call(t.Context(), "missingHook")
	require.EqualError(t, err, `plugin export "missingHook" not found`)
	has, err := engine.HasCallablePath(t.Context(), "native", "render")
	require.NoError(t, err)
	require.True(t, has)
	raw := pluginkit.RawJSON(`{"z":1,"a":2}`)
	result, ordered, err := engine.CallPathWithMemberJSON(t.Context(), 0, "msg", "native", []string{"render"}, raw)
	require.NoError(t, err)
	require.Equal(t, string(raw), string(ordered))
	values := result.(map[string]any)
	require.Equal(t, int64(22), values["time"])
	require.Equal(t, true, values["cap"])
	require.Equal(t, []any{int64(7)}, values["clone"])
	require.Len(t, values["signature"], 64)
}

func TestTaskHostCallbacks(t *testing.T) {
	enable(t)
	var logs []string
	engine, err := jsplugin.Compile(`
 export function request(arg){
   console.log("running",arg.input);
   return {prompt:utils.responses.input(arg).prompt,result:utils.fetch({url:"https://example.com/"}).body}
 }`, jsplugin.Options{Key: "test", Version: "1", Log: func(msg string) { logs = append(logs, msg) }})
	require.NoError(t, err)
	require.True(t, engine.Sandboxed())
	_, err = engine.Call(t.Context(), "missingHook")
	require.EqualError(t, err, `plugin export "missingHook" not found`)
	attempts := 0
	ctx := jsplugin.WithFetcher(t.Context(), func(ctx context.Context, req jsplugin.FetchRequest) (jsplugin.FetchResponse, error) {
		attempts++
		require.Equal(t, "request", req.Hook)
		return jsplugin.FetchResponse{Status: 200, Body: []byte(`{"msg":"ok"}`)}, nil
	})
	result, err := engine.Call(ctx, "request", map[string]string{"input": "hello"})
	require.NoError(t, err)
	require.Equal(t, 1, attempts)
	require.Equal(t, []string{"[plugin:test@1] running hello"}, logs)
	require.Equal(t, map[string]any{"prompt": "hello", "result": map[string]any{"msg": "ok"}}, result)
	_, err = engine.Call(t.Context(), "request", map[string]string{"input": "hello"})
	require.ErrorContains(t, err, "not available")
	var failure *jsplugin.HookError
	require.ErrorAs(t, err, &failure)
	require.NotContains(t, failure.Message, "quickjs")
	require.NotContains(t, failure.Message, "at __invoke")
}

func TestWorkerRecovery(t *testing.T) {
	workers := newPool()
	defer workers.close()
	module := sandbox{pool: workers, timeout: time.Second, source: `
 export function fail(){throw new Error("oops")}
 export function spin(){while(true){}}
 export function memory(){return new ArrayBuffer(64*1024*1024).byteLength}
 export function ok(){return 42}
 `}
	for _, name := range []string{"fail", "spin", "memory"} {
		_, err := module.Execute(t.Context(), pluginkit.SandboxCall{Operation: "call", Path: []string{name}, MemoryLimit: 16 << 20}, nil)
		switch name {
		case "spin":
			require.ErrorIs(t, err, pluginkit.ErrCallTimeout)
		case "memory":
			require.ErrorIs(t, err, pluginkit.ErrMemoryLimit)
		case "fail":
			var exception *pluginkit.SandboxException
			require.ErrorAs(t, err, &exception)
			require.Equal(t, "oops", exception.PublicMessage())
		}
		raw, err := module.Execute(t.Context(), pluginkit.SandboxCall{Operation: "call", Path: []string{"ok"}, MemoryLimit: 16 << 20}, nil)
		require.NoError(t, err)
		require.Equal(t, "42", string(raw))
	}
}

func TestWorkerCrashAfterCallbackDoesNotReplay(t *testing.T) {
	workers := newPool()
	defer workers.close()
	module := sandbox{pool: workers, timeout: time.Second, source: `
 export function run(){return utils.unixNow()}
 export function ok(){return true}
 `}
	child, err := workers.acquire(t.Context())
	require.NoError(t, err)
	workers.release(child, true)
	calls := 0
	_, err = module.Execute(t.Context(), pluginkit.SandboxCall{Operation: "call", Path: []string{"run"}}, func(string, json.RawMessage) (json.RawMessage, error) {
		calls++
		child.close()
		return json.RawMessage("1"), nil
	})
	require.Error(t, err)
	require.Equal(t, 1, calls)
	raw, err := module.Execute(t.Context(), pluginkit.SandboxCall{Operation: "call", Path: []string{"ok"}}, nil)
	require.NoError(t, err)
	require.Equal(t, "true", string(raw))
}

func TestLargePluginInput(t *testing.T) {
	enable(t)
	engine, err := pluginkit.Compile("export function size(data){return data.length}", pluginkit.Options{})
	require.NoError(t, err)
	result, err := engine.Call(t.Context(), "size", strings.Repeat("x", 2<<20))
	require.NoError(t, err)
	require.Equal(t, int64(2<<20), result)
}

func BenchmarkWorkerCall(b *testing.B) {
	enable(b)
	engine, err := pluginkit.Compile("export function request(){return {action:'continue'}}", pluginkit.Options{})
	require.NoError(b, err)
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := engine.Call(b.Context(), "request"); err != nil {
				b.Error(err)
				return
			}
		}
	})
}

func TestWorkerSelectionPinsExistingVersion(t *testing.T) {
	enable(t)
	t.Cleanup(func() { hookjs.SyncPluginEngine("{}") })
	source := "export function ping(){return true}"
	existing, err := pluginkit.Compile(source, pluginkit.Options{})
	require.NoError(t, err)
	require.True(t, existing.Sandboxed())
	hookjs.SyncPluginEngine(`{"runtime":{"plugin_engine":"moejs"}}`)
	legacy, err := pluginkit.Compile(source, pluginkit.Options{})
	require.NoError(t, err)
	require.False(t, legacy.Sandboxed())
	require.True(t, existing.Sandboxed())
}

func TestWorkerQueueIsBounded(t *testing.T) {
	workers := newPool()
	defer workers.close()
	for range cap(workers.pending) {
		workers.pending <- struct{}{}
	}
	_, err := workers.acquire(t.Context())
	require.ErrorIs(t, err, pluginkit.ErrCallAdmissionTimeout)
}

func TestSeparateWorkerTrustDomains(t *testing.T) {
	embedded, err := compile("export const value=true", time.Second, true)
	require.NoError(t, err)
	uploaded, err := compile("export const value=true", time.Second, false)
	require.NoError(t, err)
	require.NotSame(t, embedded.(*sandbox).pool, uploaded.(*sandbox).pool)
}
