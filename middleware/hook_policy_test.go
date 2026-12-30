//go:build hookjs_wasi

package middleware

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func installInboundScripts(t *testing.T, sources map[string]string, mode string) {
	t.Helper()
	fields := []map[string]string{}
	bindings := map[string]hookjs.Binding{}
	for name, script := range sources {
		fields = append(fields, map[string]string{"mode": name, "key": name, "script": script})
		bindings[name] = hookjs.Binding{Key: name, Mode: mode, OnError: "reject"}
	}
	raw, err := json.Marshal(map[string]any{"fields": fields, "lifecycle": bindings})
	require.NoError(t, err)
	parsed, err := hookjs.ParseScripts(string(raw))
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(string(raw), parsed))
	t.Cleanup(func() { require.NoError(t, hookjs.Load(nil)) })
}

func TestMediaPolicyKeepsToolPairing(t *testing.T) {
	const message = "YOU ARE NOT ALLOWED TO READ MULTIMEDIA IN THIS SESSION, USE TEXT MESSAGE ONLY"
	installInboundScripts(t, map[string]string{"media": `media.on({kind:"image"}).where(item=>item.source==="tool_result" && item.bytes>1048576).addHook(()=>({action:"replace",text:"` + message + `"}))`}, "enforce")
	require.Empty(t, hookjs.Select("media", "media"))
	for _, test := range []struct{ route, body, path, id string }{
		{"/v1/chat/completions", `{"messages":[{"role":"tool","tool_call_id":"pair","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,PAYLOAD"}},{"type":"text","text":"ok"}]}]}`, "messages.0.content.0", "messages.0.tool_call_id"},
		{"/v1/messages", `{"messages":[{"role":"user","content":[{"type":"tool_result","tool_use_id":"pair","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"PAYLOAD"}},{"type":"text","text":"ok"}]}]}]}`, "messages.0.content.0.content.0", "messages.0.content.0.tool_use_id"},
		{"/v1/responses", `{"input":[{"type":"function_call_output","call_id":"pair","output":[{"type":"input_image","image_url":"data:image/jpeg;base64,PAYLOAD"},{"type":"input_text","text":"ok"}]}]}`, "input.0.output.0", "input.0.call_id"},
		{"/v1beta/models/gemini-pro:generateContent", `{"contents":[{"role":"user","parts":[{"functionResponse":{"id":"pair","name":"screenshot","response":{"result":"ok"},"parts":[{"inlineData":{"data":"PAYLOAD","mimeType":"image/png"}},{"inline_data":{"data":"pdf","mime_type":"application/pdf"}}]}}]}]}`, "contents.0.parts.0.functionResponse.parts.0", "contents.0.parts.0.functionResponse.id"},
	} {
		t.Run(test.route, func(t *testing.T) {
			body := strings.Replace(test.body, "PAYLOAD", strings.Repeat("A", 2<<20), 1)
			ctx := hookTestContext(t, body)
			ctx.Request.URL.Path = test.route
			rejection, _ := runRequestChain(ctx, nil)
			require.Nil(t, rejection)
			storage, err := common.GetBodyStorage(ctx)
			require.NoError(t, err)
			defer storage.Close()
			rewritten, err := storage.Bytes()
			require.NoError(t, err)
			require.Less(t, len(rewritten), 1024)
			require.Equal(t, message, gjson.GetBytes(rewritten, test.path+".text").String())
			require.Equal(t, "pair", gjson.GetBytes(rewritten, test.id).String())
			require.Contains(t, string(rewritten), "ok")
			if test.route == "/v1/responses" {
				require.Equal(t, "input_text", gjson.GetBytes(rewritten, test.path+".type").String())
			}
			if strings.Contains(test.route, "gemini") {
				require.Contains(t, string(rewritten), "application/pdf")
			}
		})
	}
}

func TestInboundDecisions(t *testing.T) {
	installInboundScripts(t, map[string]string{
		"context":    `context.on().addHook(()=>({action:"apply",keepLast:1}))`,
		"toolPolicy": `toolPolicy.on().addHook(ctx=>({action:"apply",allow:ctx.tools.slice(0,1),choice:"auto"}))`,
		"sampling":   `sampling.on().addHook(()=>({action:"apply",temperature:0,maxTokens:120}))`,
		"toolResult": `toolResult.on().addHook(item=>({action:"apply",text:item.text.slice(0,3)}))`,
	}, "enforce")
	body := `{"messages":[{"role":"system","content":"sys"},{"role":"user","content":"old"},{"role":"user","content":"current"},{"role":"assistant","tool_calls":[{"id":"id","function":{"name":"foo"}}]},{"role":"tool","tool_call_id":"id","content":"abcdef"}],"tools":[{"function":{"name":"foo"}},{"function":{"name":"bar"}}],"max_completion_tokens":3}`
	ctx := hookTestContext(t, body)
	raw, rejection := applyInboundPolicy(ctx, []byte(body))
	require.Nil(t, rejection)
	require.Equal(t, "abc", gjson.GetBytes(raw, "messages.3.content").String())
	require.Equal(t, "sys", gjson.GetBytes(raw, "messages.0.content").String())
	require.Equal(t, "foo", gjson.GetBytes(raw, "tools.0.function.name").String())
	require.Equal(t, int64(1), gjson.GetBytes(raw, "tools.#").Int())
	require.Equal(t, int64(120), gjson.GetBytes(raw, "max_completion_tokens").Int())
	require.Equal(t, "0", gjson.GetBytes(raw, "temperature").Raw)
}

func TestObserveAndFailClosed(t *testing.T) {
	const body = `{"messages":[{"role":"user","content":[{"type":"input_audio","input_audio":{"data":"Zm9v"}}]}]}`
	for _, mode := range []string{"observe", "enforce"} {
		t.Run(mode, func(t *testing.T) {
			installInboundScripts(t, map[string]string{"media": `media.on().addHook(()=>{throw Error('private')})`}, mode)
			ctx := hookTestContext(t, body)
			raw, rejection := applyInboundPolicy(ctx, []byte(body))
			require.Equal(t, body, string(raw))
			require.Equal(t, mode == "enforce", rejection != nil)
			require.Equal(t, mode == "enforce", ctx.GetBool(hookRejectionKey))
		})
	}
}
