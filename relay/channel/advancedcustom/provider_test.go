package advancedcustom

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/service/redaction"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const providerPath = "/v1/chat/completions"
const providerInput = `{"model":"gpt-test","messages":[{"role":"user","content":"hello"}],"max_tokens":12}`

func providerFixture(t *testing.T, request string) (*gin.Context, *relaycommon.RelayInfo) {
	t.Helper()
	plugin, err := pluginkit.CompilePlugin(`
export const meta = {apiVersion: 1, key:"vendor", name:"Vendor", version:"1.0.0", author:{name:"Test"},
  relay:[{incoming_path:"/v1/chat/completions",upstream_path:"/vendor/chat", converter:"plugin"}]};
export function convertRequest(ctx, req) {
  if(ctx.token || ctx.apiKey) throw new Error("credentials");
  `+request+`
}
export function convertResponse(ctx, resp) {
  if(resp.headers["Set-Cookie"] || ctx.state !== "first") throw new Error("invalid context");
  return {body:JSON.parse(resp.body).result,tools:{web_search:2}};
}
export function convertStreamEvent(ctx, input) {
  if(input.done) return {events:[{data:"[DONE]"}]};
  if(input.event==="final" && ctx.state !== 1) throw new Error("bad event order");
  return {events:[{data:JSON.parse(input.data).delta}],state:1,tools:{web_search:6000}};
}`, pluginkit.Options{})
	require.NoError(t, err)
	ctx := advancedCustomGinContext(providerPath)
	ctx.Set("plugin_extensions_snapshot", &jsplugin.Extensions{Instances: []jsplugin.Instance{
		{Kind: "provider", Plugin: plugin, ChannelID: 7, Config: []byte(`{"temperature":0.35}`)},
	}})
	info := advancedCustomRelayInfo(plugin.Meta.RelayConfig())
	info.ChannelId = 7
	return ctx, info
}

func TestProviderConvertsBeforeSendAndReportsUsage(t *testing.T) {
	ctx, info := providerFixture(t, `return {body:{...req.body,temperature:ctx.config.temperature},state:"first"};`)
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "/vendor/chat", req.URL.Path)
		assert.Equal(t, "Bearer "+info.ApiKey, req.Header.Get("Authorization"))
		body, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		assert.Contains(t, string(body), `"temperature":0.35`)
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("Set-Cookie", "private")
		_, _ = io.WriteString(writer, `{"result":{"id":"chatcmpl-example","object":"chat.completion","model":"gpt-test","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}}`)
	}))
	defer upstream.Close()
	info.ChannelBaseUrl = upstream.URL
	adaptor := &Adaptor{}
	_, err := adaptor.GetRequestURL(info)
	require.NoError(t, err)
	result, err := adaptor.DoRequest(ctx, info, strings.NewReader(providerInput))
	require.NoError(t, err)
	response := result.(*http.Response)
	defer response.Body.Close()
	ctx.Set("plugin_extensions_snapshot", &jsplugin.Extensions{})
	usage, apiErr := adaptor.DoResponse(ctx, response, info)
	require.Nil(t, apiErr)
	require.Equal(t, 8, usage.(*dto.Usage).TotalTokens)
	require.NotNil(t, info.ResponsesUsageInfo)
	require.Equal(t, 2, info.ResponsesUsageInfo.BuiltInTools["web_search"].CallCount)
}

func TestProviderRefusesUnsafeEffectsBeforeSend(t *testing.T) {
	var sends atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { sends.Add(1) }))
	defer upstream.Close()
	for name, request := range map[string]string{
		"model":       `return {body:{...req.body,model:"denied"}}`,
		"quota":       `return {body:{...req.body,max_tokens:99999}}`,
		"image":       `return {body:{...req.body,messages:[{role:"user",content:[{type:"image_url",image_url:{url:"image"}}]}]}}`,
		"target":      `return {body:req.body,path:"/other"}`,
		"credentials": `return {body:req.body,headers:{Authorization:"override"}}`,
		"error":       `throw new Error("sensitive details")`,
	} {
		t.Run(name, func(t *testing.T) {
			ctx, info := providerFixture(t, request)
			info.ChannelBaseUrl = upstream.URL
			_, err := (&Adaptor{}).DoRequest(ctx, info, strings.NewReader(providerInput))
			require.Error(t, err)
			require.NotContains(t, err.Error(), "sensitive details")
		})
	}
	require.Zero(t, sends.Load())
}

func TestProviderBindingStaysOnItsChannel(t *testing.T) {
	ctx, info := providerFixture(t, `throw new Error("wrong channel")`)
	info.ChannelId++
	info.ChannelOtherSettings.AdvancedCustom.Routes[0].UpstreamPath = "/other"
	require.NoError(t, (&Adaptor{}).resolve(ctx, info))
	info.ChannelId--
	require.Error(t, (&Adaptor{}).resolve(ctx, info))
}

func TestProviderStreamUsesNativeUsageAndBoundsTools(t *testing.T) {
	previousTimeout := constant.StreamingTimeout
	constant.StreamingTimeout = 30
	t.Cleanup(func() { constant.StreamingTimeout = previousTimeout })
	ctx, info := providerFixture(t, `return {body:req.body}`)
	info.IsStream = true
	recorder := httptest.NewRecorder()
	channelContext, _ := gin.CreateTestContext(recorder)
	channelContext.Request = ctx.Request
	channelContext.Set(extensionSnapshotKey, providerSnapshot(ctx))
	stream := strings.Join([]string{
		": heartbeat",
		"",
		`data: {"delta":`,
		`data: {"id":"chatcmpl-example","model":"gpt-test","choices":[{"index":0,"delta":{"content":"answer"}}]}}`,
		"",
		"event: final",
		`data: {"delta":{"id":"chatcmpl-example","model":"gpt-test","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":7,"completion_tokens":3,"total_tokens":10}}}`,
		"",
		"",
	}, "\r\n")
	response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(stream))}
	usage, apiErr := (&Adaptor{}).DoResponse(channelContext, response, info)
	require.Nil(t, apiErr)
	require.Equal(t, 10, usage.(*dto.Usage).TotalTokens)
	require.Contains(t, recorder.Body.String(), "answer")
	require.Equal(t, 1, strings.Count(recorder.Body.String(), "[DONE]"))
	require.Equal(t, relaycommon.MaxBillableToolCallCount, info.ResponsesUsageInfo.BuiltInTools["web_search"].CallCount)
}

func TestProviderDoesNotExposeProtectedDataOrDispatchCancelledCalls(t *testing.T) {
	ctx, info := providerFixture(t, `return {body:req.body}`)
	protected := (&redaction.Session{}).ProtectedContext(ctx.Request.Context())
	ctx.Request = ctx.Request.WithContext(protected)
	require.Error(t, (&Adaptor{}).resolve(ctx, info))

	ctx, info = providerFixture(t, `return {body:req.body}`)
	cancelled, cancel := context.WithCancel(ctx.Request.Context())
	cancel()
	ctx.Request = ctx.Request.WithContext(cancelled)
	adaptor := &Adaptor{}
	require.NoError(t, adaptor.resolve(ctx, info))
	_, err := adaptor.provider.request(ctx, info, strings.NewReader(providerInput))
	require.Error(t, err)
}

func TestProviderStreamRejectsInvalidInputWithoutSynthesizingSuccess(t *testing.T) {
	ctx, info := providerFixture(t, `return {body:req.body}`)
	adaptor := &Adaptor{}
	require.NoError(t, adaptor.resolve(ctx, info))
	body := adaptor.provider.stream(ctx, io.NopCloser(strings.NewReader("data: private malformed upstream\n\n")))
	defer body.Close()
	output, err := io.ReadAll(body)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "private")
	require.Empty(t, output)
}

func TestProviderBoundsToolNamesAcrossStreamEvents(t *testing.T) {
	attempt := &providerAttempt{}
	for index := range 64 {
		require.True(t, attempt.recordTools(map[string]int{fmt.Sprintf("tool%d", index): 1}))
	}
	require.False(t, attempt.recordTools(map[string]int{"tool0": 100, "one-too-many": 1}))
	require.Equal(t, 1, attempt.tools["tool0"])
	require.Len(t, attempt.tools, 64)
}
