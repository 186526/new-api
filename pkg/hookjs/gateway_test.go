package hookjs

import (
	"context"
	"encoding/json"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseScriptsMirrorsRoomContract(t *testing.T) {
	sources, err := ParseScripts(`{
		"fields":[{"key":"chat","path":"","mode":"exact","script":"function requestHook(){return {action: 'pass'}}"}],
		"size":1
	}`)
	require.NoError(t, err)
	assert.Equal(t, "function requestHook(){return {action: 'pass'}}", sources["chat"])
}

func TestParseScriptsRejectsDuplicateKeysAndNonStringScript(t *testing.T) {
	tests := []struct {
		name string
		raw  string
	}{
		{name: "duplicate", raw: `{"fields":[{"key":"chat","path":"","mode":"exact","script":"a"},{"key":"chat","path":"","mode":"exact","script":"b"}],"size":2}`},
		{name: "non-string", raw: `{"fields":[{"key":"chat","path":"","mode":"exact","script":{}}],"size":1}`},
		{name: "whitespace key", raw: `{"fields":[{"key":"   ","path":"","mode":"exact","script":"a"}],"size":1}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ParseScripts(test.raw)
			require.Error(t, err)
		})
	}
}

func TestRunRequestReturnsFalseWithoutSelection(t *testing.T) {
	previous := activeScripts.Swap(nil)
	t.Cleanup(func() { activeScripts.Store(previous) })
	_, ok := RunRequest(context.Background(), "missing", RequestHookInput{Body: json.RawMessage(`{}`)})
	assert.False(t, ok)
}

func TestRunRequestReturnsFalseWithoutBundledRuntime(t *testing.T) {
	if len(quickjsTestWASM()) != 0 {
		t.Skip("runtime is bundled")
	}
	previous := activeScripts.Swap(nil)
	t.Cleanup(func() { activeScripts.Store(previous) })
	require.ErrorIs(t, Load(map[string]string{"chat": "function hook(){}"}), ErrRuntimeNotBundled)
	_, ok := RunRequest(context.Background(), "chat", RequestHookInput{Body: json.RawMessage(`{}`)})
	assert.False(t, ok)
}

func TestRunRequestReturnsFalseWhenJavaScriptRefuses(t *testing.T) {
	for _, test := range []struct {
		name   string
		script string
	}{
		{name: "missing entry", script: "const untouched = true"},
		{name: "throws", script: "function hook(){ throw new Error('blocked') }"},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := newRuntimeWithFactory(test.script, normalizeTestConfig(), &staticRunnerFactory{value: &failingRunner{}})
			previous := activeScripts.Swap(&scriptSet{runtimes: map[string]*Runtime{"chat": runtime}})
			t.Cleanup(func() { activeScripts.Store(previous) })
			result, ok := RunRequest(context.Background(), "chat", RequestHookInput{Body: json.RawMessage(`{}`)})
			assert.False(t, ok)
			assert.Empty(t, result.Action)
		})
	}
}

func TestSelectUsesExactRoomThenEmptyFallback(t *testing.T) {
	previous := activeScripts.Swap(&scriptSet{runtimes: map[string]*Runtime{
		"chat":     {},
		"":         {},
		"gpt-test": {},
	}})
	t.Cleanup(func() { activeScripts.Store(previous) })
	assert.Equal(t, "chat", Select("gpt-test", "chat"))
	assert.Equal(t, "gpt-test", Select("gpt-test", "missing"))
	assert.Equal(t, "", Select("missing", "missing"))
}

type failingRunner struct{}

func (*failingRunner) Run(context.Context, []byte) ([]byte, error) {
	return nil, ErrInvalidResult
}

func (*failingRunner) close(context.Context) error { return nil }

func TestParseScriptsKeepsTheFallbackScript(t *testing.T) {
	sources, err := ParseScripts(`{
		"fields":[{"key":"","path":"","mode":"exact","script":"function requestHook(){return {action: 'pass'}}"}],
		"size":1
	}`)
	require.NoError(t, err)
	assert.Equal(t, "function requestHook(){return {action: 'pass'}}", sources[""])
}

func TestHookInputProgramCarriesChineseEmojiAndLineSeparators(t *testing.T) {
	body := json.RawMessage("{\"text\":\"中文 🙂 \\u2028 \\u2029 \\\"quote\\\" \\\\backslash\"}")
	call := ScriptCall{Kind: "request", Side: "request", Body: body, Info: HookInfo{Path: "/v1/chat/completions"}}
	encoded, err := encodeScriptCall(call)
	require.NoError(t, err)
	program, err := hookInputProgram(encoded)
	require.NoError(t, err)
	assert.True(t, utf8.ValidString(program))
	// The literal is pure ASCII, so a line separator cannot end the statement
	// early and the source stays compact for a large input.
	assert.NotContains(t, program, "\u2028")
	assert.NotContains(t, program, "\"kind\"")
	for _, char := range program {
		if char > 0x7E {
			t.Fatalf("program carries a non-ASCII character %q", char)
		}
	}

	read, err := encodedCallBytes(program)
	require.NoError(t, err)
	assert.Equal(t, encoded, read)
	var decoded struct {
		Body map[string]any `json:"body"`
	}
	require.NoError(t, json.Unmarshal(read, &decoded))
	assert.Equal(t, "中文 🙂 \u2028 \u2029 \"quote\" \\backslash", decoded.Body["text"])
}

// The embedded runtime writes a surrogate pair as its two halves, so the host
// rejoins a pair, replaces a half without its partner, and leaves the Arabic
// run that also starts with 0xED untouched.
func TestRepairWTF8SurrogatesRebuildsEmojiAndLeavesOtherText(t *testing.T) {
	// CESU-8 of 🙂 is ED A0 BD ED B9 82.
	repaired := repairWTF8Surrogates([]byte("\xed\xa0\xbd\xed\xb9\x82"))
	assert.Equal(t, "🙂", string(repaired))
	assert.Equal(t, "مرحبا 中文", string(repairWTF8Surrogates([]byte("مرحبا 中文"))))
	// A high half without its partner is not a character.
	assert.Equal(t, "\uFFFD", string(repairWTF8Surrogates([]byte("\xed\xa0\xbd"))))
}

func TestHookInputProgramRefusesMoreThanOneMiB(t *testing.T) {
	encoded := make([]byte, hookjsInputLimit+1)
	for index := range encoded {
		encoded[index] = 'a'
	}
	_, err := hookInputProgram(encoded)
	require.Error(t, err)
}
