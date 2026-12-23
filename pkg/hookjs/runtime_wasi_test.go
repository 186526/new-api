//go:build hookjs_wasi

package hookjs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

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
		Terminal: "message_stop",
	})
	require.NoError(t, err)
	assert.JSONEq(t, `{"done":true,"terminal":"message_stop"}`, string(responseResult.Body))
}
