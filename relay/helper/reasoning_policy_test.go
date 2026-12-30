//go:build hookjs_wasi

package helper

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/hookjs"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/relayconvert/reasoning"
	"github.com/186526/new-api/relaykit/types"
	hostreasoning "github.com/186526/new-api/setting/reasoning"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func bindReasoningScript(t testing.TB, script, mode, onError string) {
	t.Helper()
	source, err := json.Marshal(script)
	require.NoError(t, err)
	raw := fmt.Sprintf(`{"size":1,"fields":[{"key":"goal","mode":"reasoning","script":%s}],"lifecycle":{"reasoning":{"hook_script_key":"goal","hook_mode":%q,"hook_on_error":%q}}}`, source, mode, onError)
	sources, err := hookjs.ParseScripts(raw)
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(raw, sources))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(nil)) })
	require.True(t, hookjs.Enabled("reasoning"))
}

func policyFixture(t testing.TB) *relaycommon.RelayInfo {
	t.Helper()
	rules, err := hostreasoning.ParseAutoEffortOption(`{"enabled":true,"conflict_policy":"always_override"}`)
	require.NoError(t, err)
	return &relaycommon.RelayInfo{
		OriginModelName: "alias", UsingGroup: "dev", RelayFormat: types.RelayFormatOpenAI,
		Request:       &dto.GeneralOpenAIRequest{Model: "alias", Tools: make([]dto.ToolCallRequest, 4)},
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: 7, ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: "gpt-5"},
		AutoReasoning: &relaycommon.AutoReasoningMeta{Rules: rules, Scale: 2400},
	}
}

const reasoningScript = `reasoning.on().addHook(ctx=>{
 if(ctx.channelId!==7 || ctx.mappedModel!=="gpt-5" || ctx.group!=="dev" || !ctx.config.enabled) return {action:"reject"}
 if (ctx.explicitlyDisabled) return {action:"apply",effort:"high"}
 if(ctx.defaultDecision.effort==="medium" && ctx.summary.toolCount>3 && ctx.summary.estimatedTokens===2400) return {action:"apply", effort:"high"}
 return {action:"default"}
})`

func TestReasoningHook(t *testing.T) {
	for _, test := range []struct {
		name, script, mode, onError, explicit, want string
		reject                                      bool
	}{
		{"apply", reasoningScript, "enforce", "reject", "", "high", false},
		{"disable", reasoningScript, "enforce", "reject", "none", "none", false},
		{"observe", reasoningScript, "observe", "reject", "", "medium", false},
		{"fallback", `reasoning.on().addHook(()=>({action:"apply",effort:"invalid"}))`, "enforce", "fallback_go", "", "medium", false},
		{"skip", `reasoning.on().addHook(()=>({action:"skip"}))`, "enforce", "reject", "", "", false},
		{"reject", `reasoning.on().addHook(()=>({action:"reject"}))`, "enforce", "fallback_go", "", "", true},
		{"unknown", `reasoning.on().addHook(()=>({action:"apply",effort:"low",model:"bad"}))`, "enforce", "reject", "", "", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			bindReasoningScript(t, test.script, test.mode, test.onError)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
			info := policyFixture(t)
			request := info.Request.(*dto.GeneralOpenAIRequest)
			request.ReasoningEffort = test.explicit
			outbound := *request
			err := ApplyReasoningModelSuffix(ctx, info, &outbound)
			if test.reject {
				require.True(t, reasoning.IsClientError(err))
				return
			}
			require.NoError(t, err)
			require.Equal(t, test.want, outbound.ReasoningEffort)
			require.Equal(t, test.explicit, request.ReasoningEffort)
			records, _ := ctx.Get(hookjs.LifecycleLogKey)
			require.Len(t, records, 1)
		})
	}
}

func TestReasoningHookIgnoresPassthrough(t *testing.T) {
	bindReasoningScript(t, `reasoning.on().addHook(()=>({action:"reject"}))`, "enforce", "reject")
	info := policyFixture(t)
	info.ChannelSetting.PassThroughBodyEnabled = true
	require.NoError(t, ApplyReasoningModelSuffix(nil, info))
	require.Equal(t, "passthrough", info.AutoReasoning.Reason)
}

func BenchmarkReasoningPolicy(b *testing.B) {
	for _, test := range []struct{ name, script string }{
		{"native", ""},
		{"default", `reasoning.on().addHook(()=>({action:"default"}))`},
		{"custom", reasoningScript},
	} {
		b.Run(test.name, func(b *testing.B) {
			if test.script != "" {
				bindReasoningScript(b, test.script, "enforce", "reject")
			}
			info := policyFixture(b)
			run := func() {
				native := info.AutoReasoning.Rules.Resolve(reasoning.Intent{}, info.AutoReasoning.Scale)
				if hookjs.Enabled("reasoning") {
					policy := reasoningPolicy{info: info, model: "gpt-5", native: native}
					if _, err := policy.decide(nil); err != nil {
						b.Error(err)
					}
				}
			}
			run()
			b.Run("serial", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					run()
				}
			})
			b.Run("parallel", func(b *testing.B) {
				b.ReportAllocs()
				b.RunParallel(func(worker *testing.PB) {
					for worker.Next() {
						run()
					}
				})
				b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "decisions/s")
			})
		})
	}
}
