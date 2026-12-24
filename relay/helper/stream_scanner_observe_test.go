//go:build hookjs_wasi

package helper

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/pkg/hookjs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A stream observation runs once, after the stream ended, and only an annotate
// answer reaches the consume log; the bytes the client receives are unchanged.
func TestStreamScannerHandler_ObservesTheTerminalEventOnce(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{
		"chat": `
function responseHook(input) {
	if (input.kind !== "observe") { return { action: "pass" }; }
	return { action: "annotate", note: "observed " + input.observe.finish_reason };
}`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })

	recorder := httptest.NewRecorder()
	c, resp, info := setupStreamTestWithRecorder(t, strings.NewReader("data: one\n\ndata: [DONE]\n\n"), recorder)
	c.Set(hookjs.ContextKeyHookKey, "chat")
	var received []string
	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
		if data == "" {
			return
		}
		received = append(received, data)
		assert.NoError(t, StringData(c, data))
	})

	note, found := c.Get(hookjs.ContextKeyObservation)
	require.True(t, found, "the observation must record its note on the request")
	assert.Contains(t, note.(string), "observed ")
	assert.Equal(t, []string{"one"}, received)
	assert.Equal(t, "data: one\n\n", recorder.Body.String())
}

// A Hook that answers rewrite, throws or passes leaves the request untouched.
func TestStreamScannerHandler_ObservesOnlyAnnotate(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{
		"chat": `function responseHook() { return { action: "rewrite", body: {} }; }`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })

	c, resp, info := setupStreamTest(t, strings.NewReader("data: [DONE]\n\n"))
	c.Set(hookjs.ContextKeyHookKey, "chat")
	StreamScannerHandler(c, resp, info, func(string, *StreamResult) {})
	_, found := c.Get(hookjs.ContextKeyObservation)
	assert.False(t, found, "a rewrite cannot be honoured after the bytes were sent")
}
