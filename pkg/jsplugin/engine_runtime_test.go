package jsplugin

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEngineBoundsConcurrentCallsAndCancelsAnOccupiedRuntime(t *testing.T) {
	entered := make(chan struct{}, 2)
	release := make(chan struct{})
	defer close(release)
	engine, err := Compile(`export function run(loop) { utils.unixNow(); if (loop) { while (true) {} } return 42; }`, Options{
		Concurrency: 2,
		Now: func() time.Time {
			entered <- struct{}{}
			<-release
			return time.Unix(1, 0)
		},
	})
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	canceled := make(chan error, 1)
	healthy := make(chan error, 1)
	go func() { _, err := engine.Call(ctx, "run", true); canceled <- err }()
	go func() { _, err := engine.Call(t.Context(), "run", false); healthy <- err }()
	<-entered
	<-entered
	_, err = engine.CallPathWithAdmissionTimeout(t.Context(), time.Nanosecond, "run", nil, false)
	require.ErrorIs(t, err, ErrCallAdmissionTimeout)
	cancel()
	release <- struct{}{}
	release <- struct{}{}
	require.ErrorIs(t, <-canceled, context.Canceled)
	require.NoError(t, <-healthy)
}

func TestEngineFetchContract(t *testing.T) {
	engine, err := Compile(`
export function run(request) { return utils.fetch(request); }
export function fetchBytes(url) { return Array.from(new Uint8Array(utils.fetch({url: url, responseType: "bytes"}).body)); }
export function fetchFiveTimes() {
  const failures = [];
  for (let i = 0; i < 5; i++) {
    try { utils.fetch({url: "https://api.example/json"}); } catch (e) { failures.push(e.message); }
  }
  return failures;
}`, Options{Key: "fetch"})
	require.NoError(t, err)
	var requests []FetchRequest
	ctx := WithFetcher(t.Context(), func(_ context.Context, request FetchRequest) (FetchResponse, error) {
		requests = append(requests, request)
		switch request.URL {
		case "https://api.example/json":
			return FetchResponse{Status: http.StatusOK, Headers: map[string]string{"Content-Type": "application/json"}, Body: []byte(`{"file":{"id":7}}`)}, nil
		case "https://api.example/text":
			return FetchResponse{Status: http.StatusNotFound, Body: []byte("not found")}, nil
		case "https://api.example/bytes":
			return FetchResponse{Status: http.StatusPartialContent, Body: []byte{0, 0x80, 0xff, '{'}}, nil
		case "https://api.example/large":
			return FetchResponse{Status: http.StatusOK, Body: bytes.Repeat([]byte("a"), MaxFetchBodyBytes+1)}, nil
		case "https://api.example/down?token=secret":
			return FetchResponse{}, &url.Error{Op: "Get", URL: request.URL, Err: errors.New("connection refused")}
		}
		return FetchResponse{Status: http.StatusOK, Body: []byte(`{"ignored":true}`)}, nil
	})

	_, err = engine.Call(t.Context(), "run", map[string]any{"url": "https://api.example/json"})
	assert.ErrorContains(t, err, "utils.fetch is not available in run")

	value, err := engine.Call(ctx, "run", map[string]any{"url": "https://api.example/json", "headers": map[string]any{"Authorization": "Bearer key"}})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{
		"status":  int64(http.StatusOK),
		"headers": map[string]any{"Content-Type": "application/json"},
		"body":    map[string]any{"file": map[string]any{"id": int64(7)}},
	}, value)
	assert.Equal(t, []FetchRequest{{Hook: "run", URL: "https://api.example/json", Method: http.MethodGet, Headers: map[string]string{"Authorization": "Bearer key"}}}, requests)

	value, err = engine.Call(ctx, "run", map[string]any{"url": "https://api.example/text"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"status": int64(http.StatusNotFound), "headers": map[string]any{}, "body": "not found"}, value)

	value, err = engine.Call(ctx, "run", map[string]any{"url": "https://api.example/head", "method": "head"})
	require.NoError(t, err)
	assert.Equal(t, "", value.(map[string]any)["body"])
	assert.Equal(t, http.MethodHead, requests[len(requests)-1].Method)

	// Bytes that are neither JSON nor UTF-8 reach the plugin unchanged.
	value, err = engine.Call(ctx, "fetchBytes", "https://api.example/bytes")
	require.NoError(t, err)
	assert.Equal(t, []any{int64(0), int64(0x80), int64(0xff), int64('{')}, value)

	sent := len(requests)
	for name, request := range map[string]map[string]any{
		"unsupported member \"body\"":            {"url": "https://api.example/json", "body": "x"},
		"only GET and HEAD":                      {"url": "https://api.example/json", "method": "POST"},
		`responseType must be "json" or "bytes"`: {"url": "https://api.example/json", "responseType": "text"},
		"request header \"Host\" is not":         {"url": "https://api.example/json?token=secret", "headers": map[string]any{"Host": "other.example"}},
		"absolute http(s) URL":                   {"url": "/v1/files/retrieve"},
		"exceeds 65536 bytes":                    {"url": "https://api.example/" + strings.Repeat("a", 64<<10)},
	} {
		_, err = engine.Call(ctx, "run", request)
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), name)
		assert.NotContains(t, err.Error(), "secret")
	}
	assert.Len(t, requests, sent, "rejected requests must not reach the fetcher")

	_, err = engine.Call(ctx, "run", map[string]any{"url": "https://api.example/large"})
	assert.ErrorContains(t, err, "utils.fetch response from api.example exceeds 1048576 bytes")

	_, err = engine.Call(ctx, "run", map[string]any{"url": "https://api.example/down?token=secret"})
	var hookErr *HookError
	require.ErrorAs(t, err, &hookErr)
	assert.Equal(t, "utils.fetch to api.example failed: connection refused", hookErr.Message)

	value, err = engine.Call(ctx, "fetchFiveTimes")
	require.NoError(t, err)
	assert.Equal(t, []any{"utils.fetch allows at most 4 requests per hook call"}, value)
}

func TestEngineFetchLendsItsExecutionSlot(t *testing.T) {
	engine, err := Compile(`
export function fetchOnce() { return utils.fetch({url: "https://api.example/slow"}).body; }
export function plain() { return 42; }`, Options{Key: "fetch-slot", Concurrency: 1})
	require.NoError(t, err)
	entered := make(chan struct{})
	release := make(chan struct{})
	ctx := WithFetcher(t.Context(), func(context.Context, FetchRequest) (FetchResponse, error) {
		close(entered)
		<-release
		return FetchResponse{Status: http.StatusOK, Body: []byte(`"done"`)}, nil
	})
	fetched := make(chan any, 1)
	go func() {
		value, err := engine.Call(ctx, "fetchOnce")
		assert.NoError(t, err)
		fetched <- value
	}()
	<-entered

	// The only slot is lent while the fetch waits; without that this call
	// would wait for its deadline.
	waitContext, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	value, err := engine.Call(waitContext, "plain")
	require.NoError(t, err)
	assert.Equal(t, int64(42), value)

	close(release)
	assert.Equal(t, "done", <-fetched)
}

func TestEngineFetchWaitDoesNotCountTowardCallTimeout(t *testing.T) {
	engine, err := Compile(`export function run() { return utils.fetch({url: "https://api.example/slow"}).status; }`, Options{
		Key: "fetch-clock", Timeout: 20 * time.Millisecond,
	})
	require.NoError(t, err)
	entered := make(chan struct{})
	release := make(chan struct{})
	ctx := WithFetcher(t.Context(), func(context.Context, FetchRequest) (FetchResponse, error) {
		close(entered)
		<-release
		return FetchResponse{Status: http.StatusNoContent}, nil
	})
	result := make(chan error, 1)
	var value any
	go func() {
		var err error
		value, err = engine.Call(ctx, "run")
		result <- err
	}()
	<-entered
	// Five times the JavaScript timeout: the clock is stopped while waiting.
	time.Sleep(100 * time.Millisecond)
	close(release)
	require.NoError(t, <-result)
	assert.Equal(t, int64(http.StatusNoContent), value)
}

func TestEngineInterruptsAFetchThatCannotResume(t *testing.T) {
	engine, err := Compile(`
let calls = 0;
export function run(fetch) {
  calls++;
  if (!fetch) return calls;
  try { utils.fetch({url: "https://api.example/slow"}); } catch (e) { return "caught: " + e.message; }
  return "resumed";
}`, Options{Key: "fetch-resume", Concurrency: 1})
	require.NoError(t, err)
	entered := make(chan struct{})
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx = WithFetcher(ctx, func(context.Context, FetchRequest) (FetchResponse, error) {
		close(entered)
		<-release
		return FetchResponse{Status: http.StatusOK}, nil
	})
	result := make(chan error, 1)
	go func() {
		_, err := engine.Call(ctx, "run", true)
		result <- err
	}()
	<-entered
	// Another call takes the lent slot and the caller leaves before the fetch
	// returns, so the slot cannot be taken back.
	require.NoError(t, engine.acquireCallSlot(t.Context(), 0))
	cancel()
	close(release)
	err = <-result
	engine.releaseCallSlot()

	require.ErrorIs(t, err, context.Canceled)
	var hookErr *HookError
	assert.False(t, errors.As(err, &hookErr), "JavaScript must not catch a failed resume")
	value, err := engine.Call(t.Context(), "run", false)
	require.NoError(t, err)
	assert.Equal(t, int64(1), value, "an interrupted runtime must be discarded")
	assert.Zero(t, engine.Stats().Running)
	assert.Zero(t, engine.Stats().Parked)
}

func TestEnginePreservesMutableExportAndMemberBindings(t *testing.T) {
	engine, err := Compile(`
export let run = function(){return 1;};
export const native = {render:function(){return 1;}};
export function replace(){run=function(){return 2;};native.render=function(){return 3;};}
`, Options{Concurrency: 1})
	require.NoError(t, err)
	value, err := engine.Call(t.Context(), "run")
	require.NoError(t, err)
	assert.Equal(t, int64(1), value)
	_, err = engine.Call(t.Context(), "replace")
	require.NoError(t, err)
	value, err = engine.Call(t.Context(), "run")
	require.NoError(t, err)
	assert.Equal(t, int64(2), value)
	value, err = engine.CallMember(t.Context(), "native", "render")
	require.NoError(t, err)
	assert.Equal(t, int64(3), value)
}

func TestEngineHasExportUsesBindingsAsLoaded(t *testing.T) {
	engine, err := Compile(`
export let later;
export const unset = undefined;
export function run(){return 1;}
export function assign(){later=function(){return 2;};}
`, Options{Concurrency: 1})
	require.NoError(t, err)

	require.NoError(t, engine.acquireCallSlot(t.Context(), 0))
	assert.True(t, engine.HasExport("run"))
	assert.False(t, engine.HasExport("later"))
	assert.False(t, engine.HasExport("unset"))
	assert.False(t, engine.HasExport("missing"))
	engine.releaseCallSlot()

	_, err = engine.Call(t.Context(), "assign")
	require.NoError(t, err)
	assert.False(t, engine.HasExport("later"))
	value, err := engine.Call(t.Context(), "later")
	require.NoError(t, err)
	assert.Equal(t, int64(2), value)
}

func TestEngineHookErrorExtractsSanitizedJSMessage(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name        string
		source      string
		wantMessage string
		wantLen     int
	}{
		{
			name:        "Error object",
			source:      `export function run() { throw new Error("model is required"); }`,
			wantMessage: "model is required",
		},
		{
			name:        "raw string throw",
			source:      `export function run() { throw "raw string"; }`,
			wantMessage: "raw string",
		},
		{
			name:        "truncates to 512 runes",
			source:      `export function run() { throw new Error("x".repeat(2000)); }`,
			wantLen:     512,
			wantMessage: strings.Repeat("x", 512),
		},
		{
			name:        "scrubs control characters",
			source:      "export function run() { throw new Error(\"line1\\nline2\\x1b[31mred\"); }",
			wantMessage: "line1 line2 [31mred",
		},
		{
			name:        "throwing message getter falls back without crashing",
			source:      `export function run() { throw {get message() { throw {get message() { return "deep"; }}; }}; }`,
			wantMessage: "plugin hook failed",
		},
	}
	for _, testCase := range tests {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			engine, err := Compile(testCase.source, Options{Key: "diag", Version: "1.0.0"})
			require.NoError(t, err)

			_, err = engine.Call(context.Background(), "run")
			require.Error(t, err)

			var hookErr *HookError
			require.True(t, errors.As(err, &hookErr))
			assert.Equal(t, "run", hookErr.Hook)
			assert.Equal(t, testCase.wantMessage, hookErr.Message)
			if testCase.wantLen > 0 {
				assert.Equal(t, testCase.wantLen, utf8.RuneCountInString(hookErr.Message))
			}
			assert.Contains(t, hookErr.Error(), "plugin diag@1.0.0")
			assert.NotContains(t, hookErr.Message, "Error:")
			assert.NotContains(t, hookErr.Message, "plugin diag@")
		})
	}
}

func TestEngineReportsProtocolAdmissionTimeoutSeparately(t *testing.T) {
	engine, err := Compile(`
export const protocols = {
	responses: {renderEvents: function() { return {events: [], done: false}; }},
};
`, Options{Key: "admission", Version: "1", Concurrency: 1})
	require.NoError(t, err)

	require.NoError(t, engine.acquireCallSlot(t.Context(), 0))
	_, err = engine.CallPathWithAdmissionTimeout(
		context.Background(),
		time.Nanosecond,
		"protocols",
		[]string{"responses", "renderEvents"},
	)
	engine.releaseCallSlot()

	require.ErrorIs(t, err, ErrCallAdmissionTimeout)
	result, err := engine.CallPathWithAdmissionTimeout(
		context.Background(),
		time.Second,
		"protocols",
		[]string{"responses", "renderEvents"},
	)
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"events": []any{}, "done": false}, result)
}

func TestEngineExportInterruptsLongRunningGetter(t *testing.T) {
	t.Parallel()
	engine, err := Compile(`
export const meta = {
	apiVersion: 1,
	get name() { while (true) {} },
};
`, Options{Key: "meta-loop", Version: "1.0.0", Timeout: 20 * time.Millisecond})
	require.NoError(t, err)

	_, err = engine.Export(context.Background(), "meta")
	require.ErrorContains(t, err, "export meta interrupted")
}

func TestEngineExportReturnsThrownGetterError(t *testing.T) {
	t.Parallel()
	engine, err := Compile(`
export const meta = {
	apiVersion: 1,
	get name() { throw new Error("getter failed"); },
};
`, Options{Key: "meta-throw", Version: "1.0.0"})
	require.NoError(t, err)

	_, err = engine.Export(context.Background(), "meta")
	require.ErrorContains(t, err, "export meta failed")
	assert.Contains(t, err.Error(), "getter failed")
}

func TestEngineNestedHooksRequireOwnProperties(t *testing.T) {
	t.Parallel()
	engine, err := Compile(`
const inheritedRenderers = {
	inherited: function(value) { return value; },
	constructor: function(value) { return value; },
	toString: function(value) { return value; },
	["__proto__"]: function(value) { return value; },
};
export const renderers = Object.create(inheritedRenderers);
renderers.own = function(value) { return {id: value.id}; };

const inheritedProtocol = {
	renderFinal: function(value) { return value; },
};
export const protocols = {
	responses: Object.create(inheritedProtocol),
};
`, Options{Key: "own-hooks", Version: "1.0.0"})
	require.NoError(t, err)

	found, err := engine.HasCallablePath(context.Background(), "renderers", "own")
	require.NoError(t, err)
	assert.True(t, found)
	result, err := engine.CallMember(context.Background(), "renderers", "own", map[string]any{"id": "task-1"})
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"id": "task-1"}, result)

	for _, member := range []string{"inherited", "constructor", "toString", "__proto__"} {
		t.Run(member, func(t *testing.T) {
			found, err := engine.HasCallablePath(context.Background(), "renderers", member)
			require.NoError(t, err)
			assert.False(t, found)

			_, err = engine.CallMember(context.Background(), "renderers", member)
			require.ErrorContains(t, err, "not found")
		})
	}

	found, err = engine.HasCallablePath(context.Background(), "protocols", "responses", "renderFinal")
	require.NoError(t, err)
	assert.False(t, found)
	_, err = engine.CallPath(context.Background(), "protocols", []string{"responses", "renderFinal"})
	require.ErrorContains(t, err, "not found")
}

func TestCompileInterruptsLongRunningInitialization(t *testing.T) {
	t.Parallel()
	_, err := Compile(`while (true) {}; export function run() {}`, Options{
		Key: "loop", Version: "1", Timeout: 20 * time.Millisecond,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "initialization timed out")
}

func TestValidateRequestURL(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		requestURL   string
		baseURL      string
		allowedHosts []string
		wantError    string
	}{
		{name: "same host", requestURL: "https://api.example.com/v1/task", baseURL: "https://api.example.com/v1"},
		{name: "default port", requestURL: "https://api.example.com:443/v1/task", baseURL: "https://api.example.com"},
		{name: "approved host", requestURL: "https://upload.example.com/task", baseURL: "https://api.example.com", allowedHosts: []string{"upload.example.com"}},
		{name: "approved host with port", requestURL: "http://192.168.1.10:8080/task", baseURL: "http://192.168.1.10:8000", allowedHosts: []string{"192.168.1.10:8080"}},
		{name: "approved host with explicit default port", requestURL: "https://upload.example.com/task", baseURL: "https://api.example.com", allowedHosts: []string{"upload.example.com:443"}},
		{name: "approved host port mismatch", requestURL: "http://192.168.1.10:9000/task", baseURL: "http://192.168.1.10:8000", allowedHosts: []string{"192.168.1.10:8080"}, wantError: "not allowed"},
		{name: "subdomain is not implicit", requestURL: "https://evil.api.example.com/task", baseURL: "https://api.example.com", wantError: "not allowed"},
		{name: "userinfo trick", requestURL: "https://api.example.com@evil.example/task", baseURL: "https://api.example.com", wantError: "not allowed"},
		{name: "relative URL", requestURL: "/v1/task", baseURL: "https://api.example.com", wantError: "absolute"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := ValidateRequestURL(test.requestURL, test.baseURL, test.allowedHosts)
			if test.wantError == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.True(t, strings.Contains(err.Error(), test.wantError), err.Error())
		})
	}
}
