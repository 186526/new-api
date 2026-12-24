//go:build hookjs_wasi

package hookjs

import (
	"context"
	"encoding/json"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func quickjsTestWASM() []byte { return quickjsWASM }

func TestBundledQuickJSHook(t *testing.T) {
	if len(quickjsWASM) == 0 {
		t.Skip("quickjs.wasm is not present")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	runtime, err := NewWithConfig(ctx, `
function requestHook(input) {
	return {
		action: "rewrite",
		body: { model: "rewritten", source: input.info.path },
		model: "rewritten",
		headers: { "X-Hook": ["request"] }
	};
}
function responseHook(input) {
	return { action: "rewrite", body: { done: true, terminal: input.terminal } };
}
`, Config{Timeout: 2 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	requestResult, err := runtime.Request(ctx, RequestHookInput{
		Body: json.RawMessage(`{"model":"original"}`),
		Info: HookInfo{Path: "/v1/chat/completions"},
	})
	require.NoError(t, err)
	assert.Equal(t, RequestActionRewrite, requestResult.Action)
	assert.JSONEq(t, `{"model":"rewritten","source":"/v1/chat/completions"}`, string(requestResult.Body))

	responseResult, err := runtime.Response(ctx, ResponseHookInput{
		Body:     json.RawMessage(`{}`),
		Stream:   true,
		Terminal: "claude",
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"done":true,"terminal":"claude"}`, string(responseResult.Body))
}

func TestBundledQuickJSHookRunsOnASecondCall(t *testing.T) {
	if len(quickjsWASM) == 0 {
		t.Skip("quickjs.wasm is not present")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runtime, err := NewWithConfig(ctx, `
const allowed = new Set(["gpt-test"]);
function requestHook(input) {
	return { action: "rewrite", body: { model: allowed.has(input.body.model) ? input.body.model : "other" } };
}
`, Config{Timeout: 2 * time.Second, PoolSize: 1})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	for _, model := range []string{"gpt-test", "gpt-test"} {
		result, callErr := runtime.Request(ctx, RequestHookInput{Body: json.RawMessage(`{"model":"` + model + `"}`)})
		require.NoError(t, callErr)
		assert.JSONEq(t, `{"model":"gpt-test"}`, string(result.Body))
	}
}

func TestBundledQuickJSReportsTheAuthorsLineOnASyntaxError(t *testing.T) {
	if len(quickjsWASM) == 0 {
		t.Skip("quickjs.wasm is not present")
	}
	err := Compile(map[string]string{
		"broken": "function requestHook(input) {\n\treturn { action: \"pass\" }\n}\nconst unfinished = (\n",
	})
	require.Error(t, err)
	message := err.Error()
	assert.Contains(t, message, "broken")
	assert.Regexp(t, `:\d+`, message)
}

func TestBundledQuickJSReadsAndWritesChineseEmojiAndLineSeparators(t *testing.T) {
	if len(quickjsWASM) == 0 {
		t.Skip("quickjs.wasm is not present")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runtime, err := NewWithConfig(ctx, `
function requestHook(input) {
	return {
		action: "rewrite",
		body: {
			length: input.body.text.length,
			first: input.body.text.charCodeAt(0),
			text: input.body.text,
			model: input.body.model
		}
	};
}
`, Config{Timeout: 2 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	body, err := json.Marshal(map[string]string{
		"model": "gpt-test",
		"text":  "中文 🙂 \u2028 \u2029 \"q\" \\backslash",
	})
	require.NoError(t, err)
	result, err := runtime.Request(ctx, RequestHookInput{Body: body})
	require.NoError(t, err)
	var answered struct {
		Length int    `json:"length"`
		First  int    `json:"first"`
		Text   string `json:"text"`
		Model  string `json:"model"`
	}
	require.NoError(t, json.Unmarshal(result.Body, &answered))
	assert.Equal(t, "gpt-test", answered.Model)
	// Both line separators reach the script without ending a line of the
	// program that carries the input, and so do a quote and a backslash.
	assert.Contains(t, answered.Text, "\u2028")
	assert.Contains(t, answered.Text, "\u2029")
	assert.Contains(t, answered.Text, "\"q\"")
	assert.Contains(t, answered.Text, "\\backslash")
	assert.Equal(t, utf8.RuneCountInString(answered.Text), answered.Length)
	assert.NotZero(t, answered.First)
}

func TestBundledQuickJSAnnotatesAnObservation(t *testing.T) {
	if len(quickjsWASM) == 0 {
		t.Skip("quickjs.wasm is not present")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	runtime, err := NewWithConfig(ctx, `
function responseHook(input) {
	if (input.kind !== "observe") { return { action: "pass" }; }
	if (input.observe.truncated) { return { action: "annotate", note: "the answer was truncated" }; }
	return { action: "pass" };
}
`, Config{Timeout: 2 * time.Second})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })

	annotated, err := runtime.Observe(ctx, ObserveInput{
		Terminal: ObserveTerminal{Format: "claude", Truncated: true, FinishReason: "length"},
	})
	require.NoError(t, err)
	assert.Equal(t, ResponseActionAnnotate, annotated.Action)
	assert.Equal(t, "the answer was truncated", annotated.Note)

	passed, err := runtime.Observe(ctx, ObserveInput{Terminal: ObserveTerminal{Format: "claude"}})
	require.NoError(t, err)
	assert.Equal(t, ResponseActionPass, passed.Action)
}
