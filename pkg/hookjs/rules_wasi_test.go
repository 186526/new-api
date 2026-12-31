//go:build hookjs_wasi

package hookjs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func rulesForTest(t *testing.T, source string) *Runtime {
	t.Helper()
	runtime, err := NewWithConfig(t.Context(), source, Config{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, runtime.Close(context.Background())) })
	return runtime
}

func TestTypeScriptRuleOrderAndSession(t *testing.T) {
	runtime := rulesForTest(t, `
 const limit: number = 5
 request.on({family:"conversation",model:"large"})
 .where((_,ctx)=>ctx.session?.usage.costUsd>=limit)
 .addHook(it=>it.model="small")
 request.on({model:"small"}).addHook(async (it,ctx)=>{
    ctx.state.run=(ctx.state.run||0)+1
    const data=await ctx.tools.search({query:"abc"})
    it.temperature=data.weight
 })
 response.on().addHook((it,ctx)=>{it.body={runs:ctx.state.run??0}})
 `)
	for _, sample := range []struct{ path, body, temperature string }{
		{"/v1/chat/completions", `{"model":"large","messages":[]}`, "temperature"},
		{"/v1/messages", `{"model":"large","messages":[]}`, "temperature"},
		{"/v1/responses", `{"model":"large","input":"hello"}`, "temperature"},
		{"/v1beta/models/large:generateContent", `{"contents":[]}`, "generationConfig.temperature"},
	} {
		t.Run(sample.path, func(t *testing.T) {
			calls := 0
			ctx := WithExecution(t.Context(), &types.SessionUsage{CostUSD: 5})
			ctx = WithTools(ctx, func(_ context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
				calls++
				if name != "search" || gjson.GetBytes(args, "query").String() != "abc" {
					return nil, ErrInvalidResult
				}
				return json.RawMessage(`{"weight":0.75}`), nil
			})
			info := HookInfo{Path: sample.path, Model: "large"}
			input := RequestHookInput{Info: info, Body: json.RawMessage(sample.body)}
			result, err := runtime.Request(ctx, input)
			require.NoError(t, err)
			require.Equal(t, "small", result.Model)
			require.Equal(t, 0.75, gjson.GetBytes(result.Body, sample.temperature).Float())
			require.Equal(t, 1, calls)
			for _, check := range []struct {
				ctx  context.Context
				want string
			}{{ctx, `{"runs":1}`}, {WithExecution(t.Context(), nil), `{"runs":0}`}} {
				result, err := runtime.Response(check.ctx, ResponseHookInput{Info: info, Body: json.RawMessage("{}")})
				require.NoError(t, err)
				require.JSONEq(t, check.want, string(result.Body))
			}
			unchanged, err := runtime.Request(WithExecution(t.Context(), nil), input)
			require.NoError(t, err)
			require.Empty(t, unchanged.Model)
			require.Empty(t, unchanged.Body)
		})
	}
}

func TestRuleToolsBoundedAndCanceled(t *testing.T) {
	runtime := rulesForTest(t, `request.on().addHook(async(_,ctx)=>{for(let i=0;i<4;i++) await ctx.tools.fetch({url:"https://example.org"})})`)
	calls := 0
	ctx := WithTools(t.Context(), func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		calls++
		return PreviewTool(ctx, name, args)
	})
	input := RequestHookInput{Body: json.RawMessage("{}")}
	_, err := runtime.Request(ctx, input)
	require.Error(t, err)
	require.Equal(t, MaxToolCalls, calls)
	timeout, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	_, err = runtime.Request(WithTools(timeout, func(ctx context.Context, _ string, _ json.RawMessage) (json.RawMessage, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}), input)
	require.Error(t, err)
	require.ErrorIs(t, timeout.Err(), context.DeadlineExceeded)
}

func TestRuleChannelAndRedactionEvents(t *testing.T) {
	set, err := CompileSet(map[string]string{"channel": `
 upstream.request.on().addHook(it=>it.body.temperature=0.2)
 upstream.error.on({status_code:429}).addHook(()=>({action:"retry"}))
 redaction.on().addHook(it=>{it.matches.push({id:it.items[0].id,start:0,end:2,label:"test"})})
 `})
	require.NoError(t, err)
	defer set.Close(context.Background())
	runtime := set.scripts.runtimes["channel"]
	result, err := runtime.UpstreamRequest(t.Context(), UpstreamRequestInput{
		Body: json.RawMessage(`{"model":"small"}`), TargetMap: map[string]string{"method": "POST", "path": "/v1/messages", "query": "a=1"},
	})
	require.NoError(t, err)
	require.JSONEq(t, `{"model":"small","temperature":0.2}`, string(result.Body))
	require.Empty(t, result.TargetMap)
	failure, err := runtime.UpstreamError(t.Context(), UpstreamErrorInput{StatusCode: 429})
	require.NoError(t, err)
	require.Equal(t, UpstreamErrorRetry, failure.Action)
	matches, err := runtime.Redact(t.Context(), RedactHookInput{Items: []RedactItem{{ID: 3, Text: "hi"}}})
	require.NoError(t, err)
	require.Equal(t, []RedactMatch{{ID: 3, End: 2, Label: "test"}}, matches)
}

func TestRuleLargeRequestOnlyMaterializesOnAccess(t *testing.T) {
	runtime := rulesForTest(t, `request.on({model:"large"}).addHook(it=>it.model="small").on({model:"small"}).addHook(()=>({action:"pass"}))`)
	raw := json.RawMessage(`{"model":"large","messages":[{"role":"user","content":"` + strings.Repeat("x", 1<<20) + `"}]}`)
	result, err := runtime.Request(t.Context(), RequestHookInput{Body: raw})
	require.NoError(t, err)
	require.Equal(t, "small", result.Model)
	require.Empty(t, result.Body)
	runtime = rulesForTest(t, `request.on({family:"conversation"}).where(it=>it.messages[0].content.endsWith("界")).addHook(it=>it.model="small")`)
	raw = json.RawMessage(`{"model":"large","messages":[{"role":"user","content":"` + strings.Repeat("界", 50000) + `"}]}`)
	result, err = runtime.Request(t.Context(), RequestHookInput{Body: raw})
	require.NoError(t, err)
	require.Equal(t, "small", result.Model)
	require.Empty(t, result.Body)
}

func TestRuleExplicitFramesAndToolScope(t *testing.T) {
	runtime := rulesForTest(t, `
 const bootstrap=__newapiUtil("tool","search","{}")
 request.on().addHook((_,ctx)=>{ctx.state.n=0})
 stream.frame.on().addHook((it,ctx)=>{ctx.state.n++})
 stream.on().addHook((_,ctx)=>({action:"annotate",note:String(ctx.state.n)}))
 response.on().addHook(it=>{ __newapiUtil("tool","fetch","{}"); it.headers["X-Test"]=["ok"] })
 `)
	calls := 0
	ctx := WithTools(WithExecution(t.Context(), nil), func(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
		calls++
		return PreviewTool(ctx, name, args)
	})
	_, err := runtime.Request(ctx, RequestHookInput{Body: json.RawMessage("{}")})
	require.NoError(t, err)
	require.True(t, executionOf(ctx).current(runtime).Frames)
	_, err = runtime.dispatch(ctx, ScriptCall{Kind: "frame", Body: json.RawMessage(`{"data":"test"}`)})
	require.NoError(t, err)
	observed, err := runtime.Observe(ctx, ObserveInput{})
	require.NoError(t, err)
	require.Equal(t, "1", observed.Note)
	result, err := runtime.Response(ctx, ResponseHookInput{Body: json.RawMessage("{}"), Headers: map[string][]string{"Content-Type": {"application/json"}}})
	require.NoError(t, err)
	require.Empty(t, result.Body)
	require.Equal(t, map[string][]string{"X-Test": {"ok"}}, result.Headers)
	require.Zero(t, calls)
}

func TestRuleDraftSimulatesTools(t *testing.T) {
	set, err := CompileUserSet(map[string]string{"user": `request.on().addHook(async(it,ctx)=>{
   if ((await ctx.tools.search({query:"test"})).simulated) it.model="simulated"
 })`})
	require.NoError(t, err)
	defer set.Close(context.Background())
	require.Equal(t, "simulated", runUserDraft(t, set).Model)
}

func TestRuleUnifiedAnswerAndFrame(t *testing.T) {
	runtime := rulesForTest(t, `response.on({family:"conversation"}).addHook(it=>{it.body={seen:it.messages[0].role}})`)
	info := HookInfo{Path: "/v1/messages"}
	result, err := runtime.Response(t.Context(), ResponseHookInput{Info: info, Body: json.RawMessage(`{"content":[{"type":"text","text":"abc"}]}`)})
	require.NoError(t, err)
	require.JSONEq(t, `{"seen":"assistant"}`, string(result.Body))
	info.Protocol = "openai"
	raw, err := encodeHookFrame(info, `{"choices":[{"index":2,"delta":{"content":"hello"}}]}`)
	require.NoError(t, err)
	require.Equal(t, "delta", gjson.GetBytes(raw, "phase").String())
	require.Equal(t, "hello", gjson.GetBytes(raw, "text").String())
	require.EqualValues(t, 2, gjson.GetBytes(raw, "index").Int())
}

func TestDecisionHookLargeImageAndPreview(t *testing.T) {
	runtime := rulesForTest(t, `
  request.on({family:"decision"}).addHook(async (it,ctx)=>{
   if(!it.input[0].content[0].ref || it.input[0].content[0].image_url !== undefined) throw new Error("image visibility")
   const preview=await ctx.tools.decide({model:"fast",input:"x",questions:[{type:"predicate",instructions:"ok?"}]})
   if(preview.skipped_in_preview && preview.valid) it.input[0].content[1].text="checked"
  })
 `)
	data := "data:image/jpeg;base64," + strings.Repeat("A", 2<<20)
	raw := json.RawMessage(`{"model":"gpt","input":[{"role":"user","content":[{"type":"input_image","image_url":"` + data + `"},{"type":"input_text","text":"original"}]}],"questions":[{"type":"predicate","instructions":"ok?"}]}`)
	answer, err := runtime.Request(WithTools(t.Context(), PreviewTool), RequestHookInput{Info: HookInfo{Path: "/v1/decisions"}, Body: raw})
	require.NoError(t, err)
	require.Equal(t, "checked", gjson.GetBytes(answer.Body, "input.0.content.1.text").String())
	require.True(t, data == gjson.GetBytes(answer.Body, "input.0.content.0.image_url").String())
}

func TestLegacyDecisionMediaNeverReachesQuickJS(t *testing.T) {
	runtime := rulesForTest(t, `
 function requestHook(input){
  const asset=input.body.assets.img
  if(asset.data_base64 || !asset.ref) throw new Error("image visibility")
  input.body.state="checked img"
  return {action:"rewrite",body:input.body}
 }
 function upstreamRequestHook(input){return requestHook(input)}
 `)
	raw := json.RawMessage(`{"model":"jev-latest","state":"img","assets":{"img":{"type":"image","format":"png","data_base64":"YWJj"}},"questions":{"q":{"type":"noul","instructions":"ok?"}}}`)
	info := HookInfo{Path: "/v1/systemone"}
	request, err := runtime.Request(t.Context(), RequestHookInput{Info: info, Body: raw})
	require.NoError(t, err)
	outbound, err := runtime.UpstreamRequest(t.Context(), UpstreamRequestInput{Info: info, Body: raw})
	require.NoError(t, err)
	for _, body := range []json.RawMessage{request.Body, outbound.Body} {
		require.Equal(t, "checked img", gjson.GetBytes(body, "state").Str)
		require.Equal(t, "YWJj", gjson.GetBytes(body, "assets.img.data_base64").Str)
	}
}
