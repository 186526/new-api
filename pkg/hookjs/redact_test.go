package hookjs

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHookCallProgramSelectsRedactHook(t *testing.T) {
	program := hookCallProgram()
	assert.Contains(t, program, `__kind==="redact"?__newapiHook("redactHook")`)
	assert.Contains(t, program, `__newapiHook("hook")`)
}

func TestDecodeRedactResultReadsMatchesOnly(t *testing.T) {
	matches, err := decodeRedactResult([]byte(`{"matches":[{"id":1,"start":0,"end":2,"label":"CUSTOM"},{"id":3,"start":4,"end":9,"label":"EMAIL","restorable":true}]}`))
	require.NoError(t, err)
	require.Len(t, matches, 2)
	assert.Equal(t, RedactMatch{ID: 1, Start: 0, End: 2, Label: "CUSTOM"}, matches[0])
	assert.Equal(t, RedactMatch{ID: 3, Start: 4, End: 9, Label: "EMAIL", Restorable: true}, matches[1])

	matches, err = decodeRedactResult([]byte(`{}`))
	require.NoError(t, err)
	assert.Empty(t, matches)
}

func TestDecodeRedactResultRejectsAnythingButMatches(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
	}{
		{name: "unknown field", raw: `{"matches":[],"spans":[]}`},
		{name: "unknown item field", raw: `{"matches":[{"id":0,"start":0,"end":1,"label":"A1","text":"x"}]}`},
		{name: "rewrite action", raw: `{"action":"rewrite","body":{"model":"x"}}`},
		{name: "pass action", raw: `{"action":"pass"}`},
		{name: "body", raw: `{"body":{"model":"x"}}`},
		{name: "headers", raw: `{"headers":{"X-Test":["y"]}}`},
		{name: "status", raw: `{"status":403}`},
		{name: "model", raw: `{"model":"other"}`},
		{name: "message", raw: `{"message":"blocked"}`},
		{name: "note", raw: `{"note":"x"}`},
		{name: "tags", raw: `{"tags":{"k":"v"}}`},
		{name: "not json", raw: `matches`},
		{name: "multiple values", raw: `{}{}`},
		{name: "empty", raw: ` `},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := decodeRedactResult([]byte(test.raw))
			require.ErrorIs(t, err, ErrInvalidResult)
		})
	}
}

func TestRedactScriptCallCarriesItems(t *testing.T) {
	call := redactScriptCall(RedactHookInput{Items: []RedactItem{{ID: 2, Scope: "user_messages", Path: "messages/0/content", Text: "你好🙂"}}})
	encoded, err := encodeScriptCall(call)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(encoded, &decoded))
	assert.Equal(t, "redact", decoded["kind"])
	items, ok := decoded["items"].([]any)
	require.True(t, ok)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	assert.Equal(t, float64(2), item["id"])
	assert.Equal(t, "user_messages", item["scope"])
	assert.Equal(t, "messages/0/content", item["path"])
	assert.Equal(t, "你好🙂", item["text"])
	assert.Nil(t, decoded["body"])
}

func TestRuntimeRedactAnswersSpans(t *testing.T) {
	runner := &scriptedRunner{output: []byte(`{"matches":[{"id":1,"start":0,"end":2,"label":"CUSTOM"}]}`)}
	runtime := newRuntimeWithFactory("function redactHook(input) {}", normalizeTestConfig(), &staticRunnerFactory{value: runner})
	matches, err := runtime.Redact(context.Background(), RedactHookInput{Items: []RedactItem{{ID: 1, Text: "你好"}}})
	require.NoError(t, err)
	require.Len(t, matches, 1)
	assert.Equal(t, RedactMatch{ID: 1, Start: 0, End: 2, Label: "CUSTOM"}, matches[0])
}

func TestGatewayRunRedactAnswersFalseWithoutSelection(t *testing.T) {
	previous := activeScripts.Swap(nil)
	t.Cleanup(func() { activeScripts.Store(previous) })
	_, ok := RunRedact(context.Background(), "missing", RedactHookInput{Items: []RedactItem{{ID: 0, Text: "x"}}})
	assert.False(t, ok)
}

func TestGatewayRunRedactPassesSpansAndFailsClosedOnErrors(t *testing.T) {
	runner := &scriptedRunner{output: []byte(`{"matches":[{"id":1,"start":0,"end":2,"label":"CUSTOM"}]}`)}
	runtime := newRuntimeWithFactory("function redactHook(input) {}", normalizeTestConfig(), &staticRunnerFactory{value: runner})
	previous := activeScripts.Swap(&scriptSet{runtimes: map[string]*Runtime{"mask": runtime}})
	t.Cleanup(func() { activeScripts.Store(previous) })

	matches, ok := RunRedact(context.Background(), "mask", RedactHookInput{Items: []RedactItem{{ID: 1, Text: "你好"}}})
	require.True(t, ok)
	assert.Equal(t, []RedactMatch{{ID: 1, Start: 0, End: 2, Label: "CUSTOM"}}, matches)
	var call struct {
		Kind  string       `json:"kind"`
		Items []RedactItem `json:"items"`
	}
	require.NoError(t, json.Unmarshal(runner.input, &call))
	assert.Equal(t, "redact", call.Kind)
	require.Len(t, call.Items, 1)
	assert.Equal(t, "你好", call.Items[0].Text)

	broken := newRuntimeWithFactory("function redactHook(input) {}", normalizeTestConfig(), &staticRunnerFactory{value: &failingRunner{}})
	previous = activeScripts.Swap(&scriptSet{runtimes: map[string]*Runtime{"mask": broken}})
	t.Cleanup(func() { activeScripts.Store(previous) })
	_, ok = RunRedact(context.Background(), "mask", RedactHookInput{Items: []RedactItem{{ID: 1, Text: "x"}}})
	assert.False(t, ok)
}

func TestScriptSetRedactUsesTheNamedScript(t *testing.T) {
	runner := &scriptedRunner{output: []byte(`{"matches":[{"id":7,"start":3,"end":5,"label":"HOOK"}]}`)}
	runtime := newRuntimeWithFactory("function redactHook(input) {}", normalizeTestConfig(), &staticRunnerFactory{value: runner})
	set := &ScriptSet{scripts: &scriptSet{runtimes: map[string]*Runtime{"mask": runtime}}}
	matches, err := set.Redact(context.Background(), "mask", RedactHookInput{Items: []RedactItem{{ID: 7, Text: "abcde"}}})
	require.NoError(t, err)
	assert.Equal(t, []RedactMatch{{ID: 7, Start: 3, End: 5, Label: "HOOK"}}, matches)
	_, err = set.Redact(context.Background(), "other", RedactHookInput{})
	require.Error(t, err)
}

// scriptedRunner answers one fixed result and keeps the input it was handed.
type scriptedRunner struct {
	mu     sync.Mutex
	output []byte
	input  []byte
}

func (r *scriptedRunner) Run(_ context.Context, input []byte) ([]byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.input = append([]byte(nil), input...)
	return r.output, nil
}

func (*scriptedRunner) close(context.Context) error { return nil }
