//go:build hookjs_wasi

package helper

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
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

// An annotate may carry only tags: the tags reach the consume log's admin
// fields and the client still receives the upstream bytes unchanged.
func TestStreamScannerHandler_ObservesTagsWithoutANote(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{
		"chat": `
function responseHook(input) {
	if (input.kind !== "observe") { return { action: "pass" }; }
	return { action: "annotate", tags: { finish: input.observe.finish_reason } };
}`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })

	recorder := httptest.NewRecorder()
	c, resp, info := setupStreamTestWithRecorder(t, strings.NewReader("data: one\n\ndata: [DONE]\n\n"), recorder)
	c.Set(hookjs.ContextKeyHookKey, "chat")
	StreamScannerHandler(c, resp, info, func(data string, _ *StreamResult) {
		if data == "" {
			return
		}
		assert.NoError(t, StringData(c, data))
	})

	_, found := c.Get(hookjs.ContextKeyObservation)
	assert.False(t, found, "a tag-only annotate writes no note")
	tags, found := c.Get(hookjs.ContextKeyObservationTags)
	require.True(t, found, "the observation must record its tags")
	assert.Contains(t, tags.(map[string]string), "finish")
	assert.Equal(t, "data: one\n\n", recorder.Body.String())
}

func TestStreamTerminalRespectsRequestCancellation(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{"chat": `function responseHook(){ return {action:"annotate",note:"should not run"}; }`}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })
	request, _, info := setupStreamTest(t, strings.NewReader(""))
	ctx, cancel := context.WithCancel(request.Request.Context())
	request.Request = request.Request.WithContext(ctx)
	request.Set(hookjs.ContextKeyHookKey, "chat")
	info.StreamStatus = relaycommon.NewStreamStatus()
	cancel()
	observeStreamTerminal(request, info)
	_, found := request.Get(hookjs.ContextKeyObservation)
	require.False(t, found)
}

// A live request with no readable body still supplies zero facts.
func TestObserveStreamTerminalKeepsZeroFactsWithoutABody(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{
		"chat": `
function responseHook(input) {
	if (input.kind !== "observe") { return { action: "pass" }; }
	return { action: "annotate", note: "tools=" + input.info.has_tools + " chars=" + input.info.context_chars };
}`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })

	c, _, info := setupStreamTest(t, strings.NewReader(""))
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	c.Set(hookjs.ContextKeyHookKey, "chat")
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.MarkCompleted()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
	observeStreamTerminal(c, info)

	note, found := c.Get(hookjs.ContextKeyObservation)
	require.True(t, found)
	assert.Equal(t, "tools=false chars=0", note)
}

// A request body the stream can no longer read leaves the facts at zero and
// still runs the observation.
func TestStreamScannerHandler_ObservationWithoutAReadableBody(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{
		"chat": `
function responseHook(input) {
	if (input.kind !== "observe") { return { action: "pass" }; }
	return { action: "annotate", note: "tools=" + input.info.has_tools + " chars=" + input.info.context_chars };
}`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })

	recorder := httptest.NewRecorder()
	c, resp, info := setupStreamTestWithRecorder(t, strings.NewReader("data: [DONE]\n\n"), recorder)
	c.Set(hookjs.ContextKeyHookKey, "chat")
	StreamScannerHandler(c, resp, info, func(string, *StreamResult) {})

	note, found := c.Get(hookjs.ContextKeyObservation)
	require.True(t, found)
	assert.Equal(t, "tools=false chars=0", note)
}

func TestObserveStreamTerminalUsesCachedFacts(t *testing.T) {
	require.NoError(t, hookjs.Load(map[string]string{
		"chat": `function responseHook(input) {
			return {action: "annotate", note: "tools=" + input.info.has_tools + " chars=" + input.info.context_chars};
		}`,
	}))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(map[string]string{})) })

	c, _, info := setupStreamTest(t, strings.NewReader(""))
	c.Set(hookjs.ContextKeyHookChain, []hookjs.Scope{{Level: hookjs.ScopeGlobal, Key: "chat"}})
	c.Set(hookjs.ContextKeyRequestFacts, hookjs.RequestFacts{HasTools: true, ContextChars: 17})
	info.StreamStatus = relaycommon.NewStreamStatus()
	observeStreamTerminal(c, info)
	require.Equal(t, "tools=true chars=17", c.GetString(hookjs.ContextKeyObservation))
}
