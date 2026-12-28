package requestplugin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	requestpatch "github.com/186526/new-api/relay/requestplugin/patch"
	"github.com/186526/new-api/relaykit/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestParamOverrideConditions(t *testing.T) {
	call := pluginkit.TransformContext{
		Stage: "outbound", Format: "openai", Path: "/v1/chat/completions", Model: "original",
		UpstreamModel: "mapped", Group: "gold", Attempt: 1, Channel: &pluginkit.TransformChannel{ID: 9, Type: 1},
	}
	reply, err := ParamOverride(call, json.RawMessage(`{}`), json.RawMessage(`{
		"operations":[{"mode":"set","path":"temperature","value":0.1,"logic":"AND","conditions":[
			{"mode":"full","path":"model","value":"mapped"},
			{"mode":"full","path":"original_model","value":"original"},
			{"mode":"full","path":"upstream_model","value":"mapped"},
			{"mode":"full","path":"using_group","value":"gold"},
			{"mode":"full","path":"channel_id","value":9},
			{"mode":"full","path":"channel_type","value":1},
			{"mode":"full","path":"format","value":"openai"},
			{"mode":"full","path":"request_path","value":"/v1/chat/completions"},
			{"mode":"full","path":"retry.index","value":1},
			{"mode":"full","path":"is_retry","value":true}
		]}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"body":{"temperature":0.1}}`, string(reply))
	reply, err = ParamOverride(pluginkit.TransformContext{Model: "m"}, json.RawMessage(`{}`),
		json.RawMessage(`{"operations":[{"mode":"set","path":"seed","value":8,"conditions":[{"mode":"full","path":"upstream_model","value":"m"}]}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"body":{"seed":8}}`, string(reply))
}

func TestParamOverrideRejectAndInvalidObjects(t *testing.T) {
	call := pluginkit.TransformContext{Stage: "outbound"}
	empty := json.RawMessage(`{}`)
	for _, invalid := range []json.RawMessage{nil, []byte("null"), []byte("[]"), []byte("true"), []byte("{")} {
		_, err := ParamOverride(call, empty, invalid)
		require.Error(t, err)
		_, err = ParamOverride(call, invalid, empty)
		require.Error(t, err)
	}
	for input, want := range map[string]string{" Denied ": "denied", "bad code": "param_override"} {
		reply, err := ParamOverride(call, empty, json.RawMessage(`{"operations":[{"mode":"return_error","value":{"code":"`+input+`","message":"`+strings.Repeat("界", 257)+`"}}]}`))
		require.NoError(t, err)
		require.Equal(t, want, gjson.GetBytes(reply, "reject.code").String())
		require.Equal(t, strings.Repeat("界", 256), gjson.GetBytes(reply, "reject.message").String())
		require.False(t, gjson.GetBytes(reply, "body").Exists())
	}
}

func TestParamOverrideOperationLimit(t *testing.T) {
	legacy := make(map[string]int)
	for index := range requestpatch.MaxOperations + 1 {
		legacy[fmt.Sprintf("field%d", index)] = index
	}
	override, err := json.Marshal(legacy)
	require.NoError(t, err)
	_, err = ParamOverride(pluginkit.TransformContext{}, json.RawMessage(`{}`), override)
	require.ErrorContains(t, err, "too many operations")

	const operation = `{"mode":"set","path":"temperature","value":0.1}`
	commands := strings.Repeat(operation+",", requestpatch.MaxOperations-1) + operation
	_, err = ParamOverride(pluginkit.TransformContext{}, json.RawMessage(`{}`), json.RawMessage(`{"operations":[`+commands+`]}`))
	require.NoError(t, err)
	_, err = ParamOverride(pluginkit.TransformContext{}, json.RawMessage(`{}`), json.RawMessage(`{"model":"m","operations":[`+commands+`]}`))
	require.ErrorContains(t, err, "too many operations")
}

func TestParamOverrideProtectedHeaders(t *testing.T) {
	for _, header := range []string{"Authorization", "X-Api-Key", "X-Forwarded-For", "X-Auth-Token", "Connection", "Host", "X Illegal"} {
		reply, err := ParamOverride(pluginkit.TransformContext{}, json.RawMessage(`{}`),
			json.RawMessage(`{"operations":[{"mode":"set_header","path":"`+header+`","value":"forbidden"}]}`))
		require.Error(t, err, header)
		require.Empty(t, reply)
	}
	_, err := ParamOverride(pluginkit.TransformContext{}, json.RawMessage(`{}`),
		json.RawMessage(`{"operations":[{"mode":"set_header","path":"X-Safe","value":"ok\r\nX-Test:bad"}]}`))
	require.Error(t, err)
}

func TestParamOverrideRealOutbound(t *testing.T) {
	pluginkit.SetParamOverrideFunc(ParamOverride)
	t.Cleanup(func() { pluginkit.SetParamOverrideFunc(nil) })
	ctx, _ := fixture(t, `export function outbound(ctx, req) {
		const result = utils.paramOverride(req.body, {operations:[
			{mode:"set",path:"temperature",value:0.25},
			{mode:"set_header",path:"X-Mode",value:"ok"},
			{mode:"copy_header",from:"Authorization",to:"X-Copy"}
		]});
		return {action:"continue",effects:[
			{type:"json.patch",ops:[{op:"add",path:"/temperature",value:result.body.temperature}]},
			{type:"header.patch",set:result.headers.set}
		]};
	}`)
	ctx.Request.Header.Set("Authorization", "not-visible")
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	info := &relaycommon.RelayInfo{OriginModelName: "model"}
	info.InitChannelMeta(ctx)
	info.HeadersOverride = map[string]any{"Authorization": "not-visible"}
	defer Attempt(ctx, info)()
	patched, refusal := Outbound(ctx, info, []byte(`{"model":"model","messages":[]}`))
	require.Nil(t, refusal)
	require.JSONEq(t, `{"model":"model","messages":[],"temperature":0.25}`, string(patched))
	headers := make(http.Header)
	ApplyHeaders(ctx, info, headers)
	require.Equal(t, http.Header{"X-Mode": {"ok"}}, headers)
}

func TestParamOverrideCannotChangeBilledModel(t *testing.T) {
	pluginkit.SetParamOverrideFunc(ParamOverride)
	t.Cleanup(func() { pluginkit.SetParamOverrideFunc(nil) })
	ctx, _ := fixture(t, `export function outbound(ctx, req) {
		const result = utils.paramOverride(req.body, {model:"changed"});
		return {action:"continue",effects:[{type:"json.patch",ops:[{op:"replace",path:"/model",value:result.body.model}]}]};
	}`)
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	info := &relaycommon.RelayInfo{OriginModelName: "model"}
	info.InitChannelMeta(ctx)
	defer Attempt(ctx, info)()
	patched, refusal := Outbound(ctx, info, []byte(`{"model":"model"}`))
	require.NotNil(t, refusal)
	require.Empty(t, patched)
}
