//go:build hookjs_wasi

package hookjs

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestUnboundLifecycleDoesNotRun(t *testing.T) {
	raw := `{"fields":[{"mode":"retry","key":"stop","script":"retry.on().addHook(()=>({action:'skip'}))"}],"runtime":{"admin_timeout_ms":1200}}`
	sources, err := ParseScripts(raw)
	require.NoError(t, err)
	require.NoError(t, LoadSetting(raw, sources))
	t.Cleanup(func() { require.NoError(t, Load(nil)) })
	require.False(t, HasGatewayScripts())
	require.False(t, HasScripts())
	require.False(t, Enabled("retry"))
	require.Equal(t, 1200*time.Millisecond, ScopeTimeout(Scope{}))
	apply, err := Decide(t.Context(), "retry", make(chan int), nil)
	require.NoError(t, err)
	require.False(t, apply)
	require.Zero(t, activeScripts.Load().runtimes["stop"].pool.createdCount())
	bound := `{"fields":[{"mode":"retry","key":"stop","script":"retry.on().addHook(()=>({action:'skip'}))"}],"lifecycle":{"retry":{"hook_script_key":"stop"}}}`
	require.NoError(t, LoadSetting(bound, sources))
	require.True(t, HasScripts())
	require.False(t, HasGatewayScripts())
}

func TestDraftCannotModifySharedKV(t *testing.T) {
	const key = "preview-check"
	require.True(t, processHookKV.Set(key, "existing", "original", time.Minute))
	t.Cleanup(func() { processHookKV.Delete(key, "existing"); processHookKV.Delete(key, "new") })
	draft, err := CompileSet(map[string]string{key: `function requestHook(){
 try {hookUtils.kv.set("new","secret")}catch{}
 try {hookUtils.kv.delete("existing")}catch{}
 return {action:"pass"}
 }`})
	require.NoError(t, err)
	defer draft.Close(t.Context())
	_, err = draft.Request(t.Context(), key, RequestHookInput{Body: json.RawMessage(`{}`)})
	require.NoError(t, err)
	value, ok := processHookKV.Get(key, "existing")
	require.True(t, ok)
	require.Equal(t, "original", value)
	_, ok = processHookKV.Get(key, "new")
	require.False(t, ok)
}
