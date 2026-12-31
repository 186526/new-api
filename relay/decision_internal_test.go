//go:build hookjs_wasi

package relay

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/setting/model_setting"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func installDecisionTestHook(t *testing.T) {
	t.Helper()
	settings := model_setting.GetGlobalSettings()
	prior := settings.HookJS
	t.Cleanup(func() {
		settings.HookJS = prior
		sources, err := hookjs.ParseScripts(settings.HookJSValue())
		require.NoError(t, err)
		require.NoError(t, hookjs.LoadSetting(settings.HookJSValue(), sources))
	})
	source := `request.on().addHook(async(it,ctx)=>{
 const reply=await ctx.tools.decide({model:"safeguard-judge",input:"short question",questions:[{type:"predicate",instructions:"simple?"}]})
 if(reply.answers[0].probability>0.7) it.temperature=0.2
 })`
	config, err := json.Marshal(map[string]any{"fields": []map[string]string{{"key": "", "script": source}}})
	require.NoError(t, err)
	raw := json.RawMessage(config)
	settings.HookJS = &raw
	sources, err := hookjs.ParseScripts(string(raw))
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(string(raw), sources))
}

func TestDecisionHookChildChargeAndIsolation(t *testing.T) {
	upstream := newSafeguardTestUpstream(t, `{"model":"safeguard-judge","answers":[{"type":"predicate","probability":0.91}],"usage":{"input_tokens":10,"output_tokens":2,"total_tokens":12}}`)
	setupSafeguardTestStack(t, upstream.server.URL)
	require.NoError(t, model.DB.Model(&model.Channel{}).Where("id = ?", 11).Update("setting", `{"decision":{"enabled":true,"protocol":"openai_decisions"}}`).Error)
	require.NoError(t, model.DB.AutoMigrate(&model.SessionUsageSummary{}, &model.SessionUsageEvent{}))
	installDecisionTestHook(t)
	for _, authorized := range []bool{false, true} {
		parent := safeguardContext(t)
		parent.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"primary","messages":[{"role":"user","content":"original"}]}`))
		parent.Request.Header.Set("Content-Type", "application/json")
		parent.Request.Header.Set("X-Session-Id", "decision-child-session")
		parent.Set(common.RequestIdKey, "parent")
		common.SetContextKey(parent, constant.ContextKeyTokenModelLimitEnabled, true)
		grants := map[string]bool{"primary": true}
		if authorized {
			grants[safeguardTestModel] = true
		}
		common.SetContextKey(parent, constant.ContextKeyTokenModelLimit, grants)
		middleware.GatewayHook()(parent)
		defer common.CleanupBodyStorage(parent)
		require.Equal(t, "parent", parent.GetString(common.RequestIdKey))
		require.Equal(t, "/v1/messages", parent.Request.URL.Path)
		storage, err := common.GetBodyStorage(parent)
		require.NoError(t, err)
		raw, err := storage.Bytes()
		require.NoError(t, err)
		require.Equal(t, "original", gjson.GetBytes(raw, "messages.0.content").String())
		var token model.Token
		require.NoError(t, model.DB.First(&token, safeguardTestTokenID).Error)
		if !authorized {
			require.Zero(t, upstream.hits.Load())
			require.Equal(t, safeguardTestQuota, token.RemainQuota)
			continue
		}
		require.Equal(t, int32(1), upstream.hits.Load())
		require.Equal(t, 0.2, gjson.GetBytes(raw, "temperature").Float())
		require.Equal(t, "short question", gjson.GetBytes(<-upstream.bodies, "input").String())
		require.Less(t, token.RemainQuota, safeguardTestQuota)
		summary, err := model.NewSessionUsageStore().Read(t.Context(), parent.GetString("gateway_scoped_session"))
		require.NoError(t, err)
		require.EqualValues(t, 1, summary.Requests)
		require.EqualValues(t, safeguardTestQuota-token.RemainQuota, summary.Quota)
		require.EqualValues(t, 10, summary.InputTokens)
		require.EqualValues(t, 2, summary.OutputTokens)
	}
}
