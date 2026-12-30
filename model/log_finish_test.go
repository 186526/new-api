//go:build hookjs_wasi

package model

import (
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/pkg/hookjs"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestFinishHookOnlyAnnotatesAdminLog(t *testing.T) {
	raw := `{"fields":[{"key":"cost","mode":"finish","script":"finish.on().addHook(ctx=>({action:'apply',note:'units='+ctx.usage.quota}))"}],"lifecycle":{"finish":{"hook_script_key":"cost"}}}`
	sources, err := hookjs.ParseScripts(raw)
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(raw, sources))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(nil)) })
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	params := RecordConsumeLogParams{Quota: 73, PromptTokens: 8, CompletionTokens: 2}
	params.annotateFinish(ctx)
	require.EqualValues(t, 73, params.Quota)
	require.NotNil(t, params.Other)
	log := params.Other.JSONString()
	admin := formatLogOtherJSON(log, logOtherVisibilityAdmin)
	require.Equal(t, "units=73", gjson.Get(admin, "admin_info.hook_finish").String())
	require.Equal(t, "cost", gjson.Get(admin, "admin_info.hook_lifecycle.0.key").String())
	require.JSONEq(t, "{}", formatLogOtherJSON(log, logOtherVisibilityUser))
}
