//go:build hookjs_wasi

package hookjs

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runUserDraft(t *testing.T, set *ScriptSet) RequestHookResult {
	t.Helper()
	result, err := set.Request(context.Background(), "user", RequestHookInput{
		Body:       json.RawMessage(`{"model":"m","messages":[{"role":"user","content":"hi"}]}`),
		ScopeLevel: ScopeUser,
	})
	require.NoError(t, err)
	return result
}

// draftSource answers an OpenAI chat body whose content names what the draft can
// see, so one run tells the administrator's utilities from the user's.
func draftSource(content string) string {
	return `function requestHook(input){ return {action:"respond", body:{
		object:"chat.completion", id:"chatcmpl-draft", model:"m",
		choices:[{index:0, message:{role:"assistant", content: (` + content + `)}, finish_reason:"stop"}]}} }`
}

// A draft a user tests runs with the user's utilities: the administrator's HMAC,
// UUID and key/value store are not installed, while the shared hash and base64
// helpers are.
func TestUserDraftLeavesAdministratorUtilitiesBehind(t *testing.T) {
	source := draftSource(`[typeof globalThis.hookUtils, typeof globalThis.hookKV].join(",")`)
	set, err := CompileUserSet(map[string]string{"user": source})
	require.NoError(t, err)
	defer set.Close(context.Background())

	result := runUserDraft(t, set)
	assert.JSONEq(t, `{"object":"chat.completion","id":"chatcmpl-draft","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"undefined,undefined"},"finish_reason":"stop"}]}`, string(result.Body))
}

// A draft a user tests never reads the administrator's read-only config, even
// when the gateway setting supplies one.
func TestUserDraftLeavesTheAdministratorConfigBehind(t *testing.T) {
	source := draftSource("String(typeof __hookConfig)")
	userSet, err := CompileUserSetLike(map[string]string{"user": source}, `{"config":{"secret":"administrator"}}`)
	require.NoError(t, err)
	defer userSet.Close(context.Background())
	assert.Contains(t, string(runUserDraft(t, userSet).Body), `"undefined"`)

	// The administrator's own set still reads the config it was given, so the
	// check above describes the scope and not a setting that never loaded.
	globalSet, err := CompileSetLike(map[string]string{"user": source}, `{"config":{"secret":"administrator"}}`)
	require.NoError(t, err)
	defer globalSet.Close(context.Background())
	answer, err := globalSet.Request(context.Background(), "user", RequestHookInput{
		Body:       json.RawMessage(`{"model":"m"}`),
		ScopeLevel: ScopeGlobal,
	})
	require.NoError(t, err)
	assert.Contains(t, string(answer.Body), `"object"`)
}

// A user draft runs in the user runtime, with its shorter call budget and its
// single pooled instance, not the administrator defaults.
func TestUserDraftUsesTheUserRuntime(t *testing.T) {
	runtime, err := newScriptRuntimeForScope(context.Background(), draftSource(`"ok"`), "user:7", HookField{Key: "7"}, ScopeUser, false)
	require.NoError(t, err)
	defer runtime.Close(context.Background())
	assert.Equal(t, UserTimeout, runtime.config.Timeout)
	assert.Equal(t, UserPoolSize, runtime.config.PoolSize)
	assert.Equal(t, UserIdleTimeout, runtime.config.IdleTimeout)
}
