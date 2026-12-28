package requestplugin

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func fixture(t *testing.T, hooks string) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	plugin, err := pluginkit.CompilePlugin(`export const meta={apiVersion:1,key:"rp-check",name:"Check",version:"1.0.0",author:{name:"Test"}};
 `+hooks, pluginkit.Options{})
	require.NoError(t, err)
	previous := jsplugin.CurrentExtensions()
	t.Cleanup(func() { jsplugin.PublishExtensions(previous) })
	jsplugin.PublishExtensions(&jsplugin.Extensions{Instances: []jsplugin.Instance{{ID: 1, Kind: "request", Model: "model", Plugin: plugin}}})
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"model","messages":[]}`))
	ctx.Request.Header.Set("Content-Type", "application/json")
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "model")
	ctx.Set("channel_type", 1)
	ctx.Set("channel_id", 2)
	t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
	return ctx, recorder
}

func TestRequestPluginProtectedAndUnmatched(t *testing.T) {
	ctx, _ := fixture(t, `export function ingress(){return {action:"reject",code:"denied"}}`)
	original := ctx.Request
	ctx.Request = original.WithContext((&redaction.Session{}).ProtectedContext(t.Context()))
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	require.False(t, Active(ctx))
	ctx.Request = original
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "other")
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	require.False(t, Active(ctx))
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, "model")
	require.Equal(t, http.StatusBadRequest, Ingress(ctx, types.RelayFormatOpenAI).StatusCode)
}

func TestRequestPluginInlineText(t *testing.T) {
	ctx, _ := fixture(t, `export function ingress(ctx,req){
		const ref=req.body.input[0].file_data
		if (ref!=="[media:0]" || utils.media(ref).size!==5 || utils.mediaText(ref).text!=="hello") return {action:"reject",code:"attachment"}
		return {action:"continue",effects:[{type:"media.text",media:0,text:"ok"}]}
	}`)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"model","input":[{"file_data":"data:text/plain;base64,aGVsbG8="}]}`))
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAIResponses))
	body, err := readClient(ctx)
	require.NoError(t, err)
	require.Equal(t, "data:text/plain;base64,b2s=", gjson.GetBytes(body, "input.0.file_data").String())
}

func TestRequestPluginReencode(t *testing.T) {
	var imageBytes bytes.Buffer
	require.NoError(t, png.Encode(&imageBytes, image.NewNRGBA(image.Rect(0, 0, 256, 256))))
	payload := base64.StdEncoding.EncodeToString(imageBytes.Bytes())
	raw := []byte(`{"model":"model","messages":[{"content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,` + payload + `"}}]}]}`)
	current := plan{root: &relaycommon.RelayInfo{}}
	next, err := current.apply(t.Context(), "outbound", raw, []byte(`[{"type":"media.reencode","media":0,"format":"png","maxSide":16}]`))
	require.NoError(t, err)
	require.Less(t, len(next), len(raw))
	view, items := transformRequest(next)
	require.Len(t, items, 1)
	require.Equal(t, 16, view.Media[0].Width)
	require.Equal(t, "[media:0]", gjson.GetBytes(view.Body, "messages.0.content.0.image_url.url").String())
}

func TestRequestPluginScopeAndRevalidation(t *testing.T) {
	ctx, _ := fixture(t, `export function outbound(ctx,req){return {action:"continue",effects:[{type:"json.patch",ops:[{op:"add",path:"/temperature",value:0.4}]}]}}`)
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	info := &relaycommon.RelayInfo{OriginModelName: "model"}
	info.InitChannelMeta(ctx)
	finish := Attempt(ctx, info)
	defer finish()
	raw := []byte(`{"model":"model","messages":[]}`)
	for _, body := range []string{
		`{"model":"other","messages":[]}`, `{"Model":"other","model":"model","messages":[]}`,
		`{"model":"model","messages":[],"max_tokens":200}`,
		`{"model":"model","messages":[{"content":[{"type":"image_url"}]}]}`,
	} {
		require.False(t, SafeAfterBilling(info, raw, []byte(body)))
	}
	patched, refusal := Outbound(ctx, info, raw)
	require.Nil(t, refusal)
	require.Equal(t, 0.4, gjson.GetBytes(patched, "temperature").Float())
	child, refusal := Outbound(ctx.Copy(), &relaycommon.RelayInfo{}, raw)
	require.Nil(t, refusal)
	require.Equal(t, raw, child)
	for _, name := range []string{"X-Api-Key", "X-Auth-Token", "Authorization", "Cookie", "Host", "X-Forwarded-For"} {
		require.True(t, protectedHeader(name))
	}
}

func TestRequestPluginStreamHoldAndMask(t *testing.T) {
	ctx, recorder := fixture(t, `export function reply(ctx,res){
 const text=res.outputs[0].text;const start=text.indexOf("secret");
 return {action:"continue",hold:5,mask:start<0?[]:[{index:0,start:start,end:start+6}]}
 }`)
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAIResponses))
	finish := Attempt(ctx, &relaycommon.RelayInfo{IsStream: true})
	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	for _, fragment := range []string{
		"event: response.output_text.delta\nda",
		"ta: " + `{"type":"response.output_text.delta","delta":"hello 🌲 sec"}` + "\n\n",
		"data: " + `{"type":"response.output_text.delta","delta":"ret world"}` + "\n\n",
		"data: " + `{"type":"response.output_text.done","text":"hello 🌲 secret world"}` + "\n\n",
		"data: " + `{"type":"response.completed","response":{"output":[{"content":[{"text":"hello 🌲 secret world"}]}]}}` + "\n\n",
		"data: [DONE]\n\n",
	} {
		_, err := ctx.Writer.WriteString(fragment)
		require.NoError(t, err)
	}
	finish()
	require.Nil(t, Refusal(ctx))
	require.NotContains(t, recorder.Body.String(), "secret")
	require.Contains(t, recorder.Body.String(), "hello 🌲 *** world")
	require.Contains(t, recorder.Body.String(), "[DONE]")
}

func TestRequestPluginStopStream(t *testing.T) {
	ctx, recorder := fixture(t, `export function reply(ctx,res){return {action:"stop",code:"denied"}}`)
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	finish := Attempt(ctx, &relaycommon.RelayInfo{IsStream: true})
	attempt := ctx.Request.Context()
	ctx.Writer.Header().Set("Content-Type", "text/event-stream")
	_, err := ctx.Writer.WriteString("data: " + `{"choices":[{"index":0,"delta":{"content":"hidden"}}]}` + "\n\n")
	require.NoError(t, err)
	finish()
	require.ErrorIs(t, attempt.Err(), context.Canceled)
	require.NoError(t, ctx.Request.Context().Err())
	require.Empty(t, recorder.Body.String())
	require.Equal(t, types.ErrorCode("response_rejected"), Refusal(ctx).GetErrorCode())
}

func TestRequestPluginReportDispatch(t *testing.T) {
	ctx, recorder := fixture(t, `export function report(ctx,record) {
		if(ctx.stage==="report" && record.response.status===200 && record.request.body===null) throw Error("test")
	}`)
	previous := failedReports.Load()
	require.Nil(t, Ingress(ctx, types.RelayFormatOpenAI))
	finish := Attempt(ctx, &relaycommon.RelayInfo{})
	_, err := ctx.Writer.WriteString("ok")
	require.NoError(t, err)
	finish()
	Report(ctx)
	require.Eventually(t, func() bool { return failedReports.Load() == previous+1 }, 3*time.Second, time.Millisecond)
	require.Equal(t, 200, recorder.Code)
	require.Equal(t, "ok", recorder.Body.String())
}

func TestRequestPluginGeminiMultipleTextParts(t *testing.T) {
	ctx, recorder := fixture(t, `export function reply(ctx,res) {
		const text=res.outputs[0].text
		const start=text.indexOf("hidden")
		return start<0?{action:"continue"}:{action:"continue",mask:[{index:0,start:start,end:start+6}]}
	}`)
	require.Nil(t, Ingress(ctx, types.RelayFormatGemini))
	finish := Attempt(ctx, &relaycommon.RelayInfo{})
	_, err := ctx.Writer.WriteString(`{"candidates":[{"index":0,"content":{"parts":[{"text":"hid"},{"text":"den answer"},{"text":"reasoning","thought":true}]}}]}`)
	require.NoError(t, err)
	finish()
	require.Equal(t, "*** answer", gjson.Get(recorder.Body.String(), "candidates.0.content.parts.0.text").String())
	require.Equal(t, "reasoning", gjson.Get(recorder.Body.String(), "candidates.0.content.parts.2.text").String())
}
