package hookjs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScriptCallContract(t *testing.T) {
	input := RequestHookInput{
		Headers: map[string][]string{"X-Test": {"one", "two"}},
		Body:    json.RawMessage(`{"model":"gpt-test","messages":[]}`),
		Info: HookInfo{
			RequestID: "req_1",
			Model:     "gpt-test",
			Group:     "default",
			Path:      "/v1/chat/completions",
			Method:    "POST",
			HookName:  "redact",
		},
	}
	encoded, err := encodeScriptCall(requestScriptCall(input))
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, "request", decoded["kind"])
	assert.Equal(t, "request", decoded["side"])
	assert.Equal(t, map[string]any{"X-Test": []any{"one", "two"}}, decoded["headers"])
	assert.Equal(t, map[string]any{"model": "gpt-test", "messages": []any{}}, decoded["body"])
	assert.Equal(t, map[string]any{
		"request_id":    "req_1",
		"model":         "gpt-test",
		"group":         "default",
		"path":          "/v1/chat/completions",
		"method":        "POST",
		"stream":        false,
		"hook":          "redact",
		"has_tools":     false,
		"has_images":    false,
		"has_audio":     false,
		"context_chars": float64(0),
	}, decoded["info"])
}

func TestHookInfoCarriesTheReadOnlyRequestFacts(t *testing.T) {
	encoded, err := encodeScriptCall(requestScriptCall(RequestHookInput{
		Body: json.RawMessage(`{}`),
		Info: HookInfo{TokenGroup: "vip", TokenID: 42, HasTools: true, ContextChars: 7},
	}))
	require.NoError(t, err)

	var decoded struct {
		Info map[string]any `json:"info"`
	}
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, map[string]any{
		"stream":        false,
		"token_group":   "vip",
		"token_id":      float64(42),
		"has_tools":     true,
		"has_images":    false,
		"has_audio":     false,
		"context_chars": float64(7),
	}, decoded.Info)
}

func TestBodyFactsCountsTextAndFindsTools(t *testing.T) {
	tests := []struct {
		name       string
		body       string
		hasTools   bool
		contextRan int
	}{
		{name: "escaped text and surrogate pair", body: `{"input":[{"name" : "你\"好","text":"\ud83d\ude00"}]}`, contextRan: 4},
		{name: "duplicate input keeps last", body: `{"input":"old","input":"新"}`, contextRan: 1},
		{name: "absent", body: `{"model":"m"}`},
		{name: "not an object", body: `[]`},
		{
			name:     "chat tools and messages",
			body:     `{"tools":[{"type":"function","function":{"name":"lookup"}}],"messages":[{"role":"user","content":"你好"},{"role":"assistant","content":[{"type":"text","text":"hi"}]}]}`,
			hasTools: true, contextRan: 21,
		},
		{
			name:     "responses functions and input",
			body:     `{"functions":[],"input":[{"role":"user","content":[{"type":"input_text","text":"abc"}]}],"system":"sys"}`,
			hasTools: true, contextRan: 20,
		},
		{name: "tools that are not an array", body: `{"tools":"lookup","messages":[]}`, contextRan: 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			hasTools, chars := BodyFacts([]byte(test.body))
			assert.Equal(t, test.hasTools, hasTools)
			assert.Equal(t, test.contextRan, chars)
		})
	}
}

func TestResponseScriptCallRequiresTerminalForStream(t *testing.T) {
	runtime := newRuntimeWithFactory("function hook() { return { action: 'pass' }; }", normalizeTestConfig(), &idleRunnerFactory{})
	_, err := runtime.Response(context.Background(), ResponseHookInput{Stream: true, Body: json.RawMessage(`{}`)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "terminal")
}

func TestResponseScriptCallCarriesStreamState(t *testing.T) {
	call := responseScriptCall(ResponseHookInput{Stream: true, Terminal: "claude"})
	assert.True(t, call.Stream)
	assert.True(t, call.Info.Stream)
	assert.Equal(t, "claude", call.Terminal)
}

func TestDecodeRequestResult(t *testing.T) {
	result, err := decodeRequestResult([]byte(`{"action":"rewrite","body":{"model":"new"},"model":"new","headers":{"X-Test":["new"]}}`))
	require.NoError(t, err)
	assert.Equal(t, RequestActionRewrite, result.Action)
	assert.JSONEq(t, `{"model":"new"}`, string(result.Body))
	assert.Equal(t, "new", result.Model)
	assert.Equal(t, []string{"new"}, result.Headers["X-Test"])

	result, err = decodeRequestResult([]byte(`{"action":"reject","status":403,"message":"blocked"}`))
	require.NoError(t, err)
	assert.Equal(t, RequestActionReject, result.Action)
	assert.Equal(t, 403, result.Status)
	assert.Equal(t, "blocked", result.Message)
}

func TestDecodeResultRejectsInvalidContracts(t *testing.T) {
	tests := []struct {
		name  string
		value string
	}{
		{name: "empty", value: ""},
		{name: "unknown action", value: `{"action":"continue"}`},
		{name: "unknown field", value: `{"action":"pass","unexpected":true}`},
		{name: "invalid body", value: `{"action":"rewrite","body":not-json}`},
		{name: "rewrite without changes", value: `{"action":"rewrite"}`},
		{name: "multiple values", value: `{"action":"pass"}{"action":"pass"}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := decodeRequestResult([]byte(test.value))
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrInvalidResult), err)
		})
	}
}

func TestHookProgramUsesSafeEntrySelection(t *testing.T) {
	input, err := hookInputProgram([]byte(`{"kind":"request"}`))
	require.NoError(t, err)
	assert.Contains(t, input, `globalThis.__hookInput=JSON.parse("`)
	assert.True(t, strings.HasPrefix(input, `globalThis.__hookInput=JSON.parse("`))
	program := hookCallProgram()
	assert.NotContains(t, program, "JSON.parse")
	assert.Contains(t, program, `__kind==="observe"`)
	assert.Contains(t, program, `__kind==="response"`)
	assert.Contains(t, program, `typeof entry==="function"`)
	assert.Contains(t, program, `__newapiHook("hook")`)
	assert.NotContains(t, program, "__newAPIHookDecode")
}

func TestIdleRunnerTimeoutPropagation(t *testing.T) {
	config := normalizeTestConfig()
	config.Timeout = 20 * time.Millisecond
	runner := &blockingRunner{}
	runt := newRuntimeWithFactory("function hook() {}", config, &staticRunnerFactory{value: runner})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := runt.Request(ctx, RequestHookInput{Body: json.RawMessage(`{}`)})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Eventually(t, func() bool { return runner.contextDone.Load() }, time.Second, time.Millisecond)
}

func TestPoolBoundsAndIdleReclamation(t *testing.T) {
	now := time.Unix(100, 0)
	pool := newInstancePool[*idleRunner](2, time.Minute, func() time.Time { return now })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	first, err := pool.acquire(ctx)
	require.NoError(t, err)
	require.Nil(t, first)
	firstValue := &idleRunner{}
	pool.constructed()
	pool.put(firstValue)
	assert.Equal(t, 1, pool.idleCount())
	now = now.Add(time.Minute)
	pool.reap()
	assert.Eventually(t, func() bool { return firstValue.closed.Load() }, time.Second, time.Millisecond)
	assert.Equal(t, 0, pool.createdCount())
}

func TestPoolCloseReleasesIdleInstances(t *testing.T) {
	pool := newInstancePool[*idleRunner](2, time.Minute, time.Now)
	_, err := pool.acquire(context.Background())
	require.NoError(t, err)
	instance := &idleRunner{}
	pool.constructed()
	pool.put(instance)
	require.NoError(t, pool.close(context.Background()))
	assert.True(t, instance.closed.Load())
}

func TestPoolIdleInstanceDoesNotConsumeInFlightCapacity(t *testing.T) {
	pool := newInstancePool[*idleRunner](1, time.Minute, time.Now)
	_, err := pool.acquire(context.Background())
	require.NoError(t, err)
	instance := &idleRunner{}
	pool.constructed()
	pool.put(instance)

	admitted, err := pool.acquire(context.Background())
	require.NoError(t, err)
	require.Same(t, instance, admitted.value)
	assert.Equal(t, 0, pool.idleCount())
	pool.put(admitted.value)
	require.NoError(t, pool.close(context.Background()))
}

func TestRuntimeWithoutPayloadFailsClearly(t *testing.T) {
	if len(quickjsTestWASM()) == 0 {
		_, err := New(context.Background(), "function hook() { return { action: 'pass' }; }")
		require.ErrorIs(t, err, ErrRuntimeNotBundled)
		return
	}
	_, err := New(context.Background(), "function hook() { return { action: 'pass' }; }")
	if errors.Is(err, ErrRuntimeNotBundled) {
		assert.Contains(t, err.Error(), "runtime not bundled")
		return
	}
	if err == nil {
		t.Skip("QuickJS runtime is bundled")
	}
	assert.NotContains(t, err.Error(), "undefined")
}

type idleRunner struct {
	closed atomic.Bool
}

func (r *idleRunner) Run(context.Context, []byte) ([]byte, error) {
	return []byte(`{"action":"pass"}`), nil
}

func (r *idleRunner) close(context.Context) error {
	r.closed.Store(true)
	return nil
}

type idleRunnerFactory struct{}

func (*idleRunnerFactory) newRunner(context.Context, string) (runner, error) {
	return &idleRunner{}, nil
}

type blockingRunner struct {
	contextDone atomic.Bool
}

func (r *blockingRunner) Run(ctx context.Context, _ []byte) ([]byte, error) {
	<-ctx.Done()
	r.contextDone.Store(true)
	return nil, ctx.Err()
}

func (r *blockingRunner) close(context.Context) error { return nil }

type staticRunnerFactory struct {
	value runner
}

func (f *staticRunnerFactory) newRunner(context.Context, string) (runner, error) {
	return f.value, nil
}

func normalizeTestConfig() Config {
	config, err := normalizeConfig(Config{})
	if err != nil {
		panic(err)
	}
	return config
}

func TestDecodeObserveResultAcceptsOnlyAnnotateWithANote(t *testing.T) {
	result, err := decodeObserveResult([]byte(`{"action":"annotate","note":"slow upstream"}`))
	require.NoError(t, err)
	assert.Equal(t, ResponseActionAnnotate, result.Action)
	assert.Equal(t, "slow upstream", result.Note)

	for _, raw := range []string{
		`{"action":"rewrite","body":{}}`,
		`{"action":"reject"}`,
		`{"action":"annotate","note":"x","status":203}`,
	} {
		_, err := decodeObserveResult([]byte(raw))
		require.Error(t, err, raw)
	}
}

func TestDecodeObserveResultClampsTags(t *testing.T) {
	longValue := strings.Repeat("界", 300)
	longKey := strings.Repeat("k", 65)
	body := map[string]any{"action": "annotate", "tags": map[string]string{
		" keep.me ": " value ",
		"Upper":     "dropped",
		longKey:     "dropped",
		"empty":     "   ",
		"":          "dropped",
		"cjk":       longValue,
		"t_01":      "ok",
		"t-02":      "ok",
		"t.03":      "ok",
		"t04":       "ok",
		"t05":       "ok",
		"t06":       "ok",
		"t07":       "ok",
		"t08":       "ok",
		"t09":       "ok",
		"t10":       "ok",
		"t11":       "ok",
		"t12":       "ok",
		"t13":       "ok",
		"t14":       "ok",
		"t15":       "ok",
		"t16":       "ok",
		"t17":       "ok",
	}}
	encoded, err := json.Marshal(body)
	require.NoError(t, err)

	result, err := decodeObserveResult(encoded)
	require.NoError(t, err)
	assert.Equal(t, ResponseActionAnnotate, result.Action)
	assert.Empty(t, result.Note)
	require.Len(t, result.Tags, 16)
	assert.Equal(t, "value", result.Tags["keep.me"])
	// 256 bytes hold 85 three-byte characters, so the cut never splits one.
	assert.Equal(t, strings.Repeat("界", 85), result.Tags["cjk"])
	assert.NotContains(t, result.Tags, "Upper")
	assert.NotContains(t, result.Tags, "empty")
}

func TestDecodeObserveResultAcceptsTagsWithoutANote(t *testing.T) {
	result, err := decodeObserveResult([]byte(`{"action":"annotate","tags":{"finish":"stop"}}`))
	require.NoError(t, err)
	assert.Equal(t, ResponseActionAnnotate, result.Action)
	assert.Equal(t, map[string]string{"finish": "stop"}, result.Tags)

	empty, err := decodeObserveResult([]byte(`{"action":"annotate","tags":{"BAD":"x"}}`))
	require.NoError(t, err)
	assert.Equal(t, ResponseActionAnnotate, empty.Action)
	assert.Nil(t, empty.Tags)
}

func TestDecodeUpstreamRequestResultKeepsOnlyTheAddressMembers(t *testing.T) {
	result, err := decodeUpstreamRequestResult([]byte(`{"action":"rewrite","target":{"path":"/v1/messages","query":"b=2"}}`))
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"path": "/v1/messages", "query": "b=2"}, result.TargetMap)
	assert.Empty(t, result.Headers)

	_, err = decodeUpstreamRequestResult([]byte(`{"action":"rewrite","target":{"scheme":"http"}}`))
	require.ErrorIs(t, err, ErrInvalidResult)

	// The request already carries the channel's credentials, so a script that
	// names another host is refused rather than sending them to it.
	_, err = decodeUpstreamRequestResult([]byte(`{"action":"rewrite","target":{"host":"alt.example.com"}}`))
	require.ErrorIs(t, err, ErrInvalidResult)

	_, err = decodeUpstreamRequestResult([]byte(`{"action":"rewrite","target":{"method":"DELETE"}}`))
	require.ErrorIs(t, err, ErrInvalidResult)

	_, err = decodeUpstreamRequestResult([]byte(`{"action":"rewrite"}`))
	require.ErrorIs(t, err, ErrInvalidResult)
}
