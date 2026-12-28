package jsplugin

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/constant"
	pluginruntime "github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/plugins"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAlibabaNativeStreamOptIn(t *testing.T) {
	source, err := plugins.Source("alibaba")
	require.NoError(t, err)
	plugin, err := pluginruntime.CompilePlugin(source, pluginruntime.Options{Key: "alibaba"})
	require.NoError(t, err)
	const complete = "event:result\ndata:{\"output\":{\"choices\":[{\"message\":{\"content\":[{\"image\":\"https://cdn.example/1.png\"}]},\"finish_reason\":\"stop\"}]},\"usage\":{\"image_count\":1}}\n\n"
	const failure = "event:error\ndata:{\"code\":\"InvalidParameter\",\"message\":\"bad input\"}\n\n"
	partial := strings.Replace(complete, "stop", "null", 1)
	const metadata = "event:result\ndata:{\"request_id\":\"synthetic\"}\n\n"
	const usage = "event:result\ndata:{\"usage\":{\"image_count\":0}}\n\n"
	empty := strings.Replace(complete, `[{"image":"https://cdn.example/1.png"}]`, "[]", 1)
	blank := strings.Replace(complete, `{"image":"https://cdn.example/1.png"}`, `{"text":" "},{"image":""}`, 1)
	text := strings.Replace(partial, `{"image":"https://cdn.example/1.png"}`, `{"text":"hello"}`, 1)
	for _, tc := range []struct {
		name, header, body, output string
		noUsage, failed            bool
	}{
		{"legacy JSON", "", complete, "", false, false},
		{"stream", "enable", complete, complete, false, false},
		{"error before output", "enable", failure, failure, true, true},
		{"error after output", "enable", partial + failure, partial + failure, true, false},
		{"metadata then error", "enable", metadata + failure, metadata + failure, true, true},
		{"usage then error", "enable", usage + failure, usage + failure, true, true},
		{"metadata EOF", "enable", metadata, metadata, true, true},
		{"metadata truncated", "enable", metadata + "data:{", metadata, true, true},
		{"empty terminal", "enable", empty, empty, true, true},
		{"blank terminal", "enable", blank, blank, true, true},
		{"blank legacy terminal", "", blank, "", true, true},
		{"empty legacy terminal", "", empty, "", true, true},
		{"legacy error after upstream image", "", partial + failure, "", true, true},
		{"text then error", "enable", text + failure, text + failure, true, false},
		{"metadata then image", "enable", metadata + complete, metadata + complete, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{
				OriginModelName: "wan2.6-image",
				ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "wan2.6-image", ChannelBaseUrl: "https://provider.example"},
				TaskRelayInfo:   &relaycommon.TaskRelayInfo{PublicTaskID: "public-image"},
			}
			adaptor := New(plugin)
			adaptor.Init(info)
			recorder := httptest.NewRecorder()
			client, _ := gin.CreateTestContext(recorder)
			client.Request = httptest.NewRequest(http.MethodPost, "/ali/api/v1/services/aigc/multimodal-generation/generation", nil)
			client.Request.Header.Set("X-DashScope-Sse", tc.header)
			client.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Plugin: plugin})
			client.Set("task_request", map[string]any{"model": info.OriginModelName, "prompt": "a cat", "metadata": map[string]any{"upstream_mode": "sync", "parameters": map[string]any{"enable_interleave": true, "max_images": 3}}})
			require.Nil(t, adaptor.ValidateRequestAndSetAction(client, info))
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			parsed, taskErr := adaptor.ParseResponse(client, resp, info)
			require.Equal(t, tc.output, recorder.Body.String())
			if tc.failed {
				require.NotNil(t, taskErr)
				require.True(t, taskErr.NoRetry)
				return
			}
			require.Nil(t, taskErr)
			require.Equal(t, "SUCCESS", parsed.Immediate.Status)
			if tc.noUsage {
				require.Nil(t, parsed.Immediate.UsageFacts)
				require.Nil(t, adaptor.AdjustBillingOnSubmit(info, parsed.TaskData))
				return
			}
			require.Equal(t, float64(1), parsed.Immediate.UsageFacts["image_count"])
		})
	}
}

func TestNativeTaskSubmitStreamDelivery(t *testing.T) {
	plugin, err := pluginruntime.CompilePlugin(documentStreamPlugin+`
export function extractUsageOnSubmit(){return {units:1};}
`, pluginruntime.Options{})
	require.NoError(t, err)
	const frame = "id:1\nevent:result\n:status 200\ndata:{\"part\":\"value\",\"units\":2}\n\n"
	const heartbeat = ": heartbeat\n\n"
	const failure = "data:{\"error\":true}\n\n"
	for _, tc := range []struct {
		name, body, output string
		failed, keep       bool
	}{
		{"clean EOF", frame, frame, false, false},
		{"interrupted data", frame + "data:{", frame, false, true},
		{"invalid next event", frame + failure, frame, false, true},
		{"heartbeat only", heartbeat + failure, heartbeat, true, false},
		{"no delivery", failure, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: "document", ChannelBaseUrl: "https://provider.example"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "public-document"}}
			adaptor := New(plugin)
			adaptor.Init(info)
			recorder := httptest.NewRecorder()
			client, _ := gin.CreateTestContext(recorder)
			client.Request = httptest.NewRequest(http.MethodPost, "/compile", nil)
			client.Set("task_request", map[string]any{})
			client.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Plugin: plugin})
			require.Nil(t, adaptor.ValidateRequestAndSetAction(client, info))
			resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(tc.body))}
			parsed, taskErr := adaptor.ParseResponse(client, resp, info)
			require.Equal(t, tc.output, recorder.Body.String())
			if tc.failed {
				require.NotNil(t, taskErr)
				require.True(t, taskErr.NoRetry)
				return
			}
			require.Nil(t, taskErr)
			require.Equal(t, "text/event-stream", recorder.Header().Get("Content-Type"))
			require.True(t, recorder.Flushed)
			if tc.keep {
				require.Equal(t, info.PublicTaskID, parsed.UpstreamTaskID)
				require.Nil(t, parsed.Immediate.UsageFacts)
				require.Nil(t, adaptor.AdjustBillingOnSubmit(info, parsed.TaskData))
				return
			}
			require.Equal(t, float64(2), parsed.Immediate.UsageFacts["units"])
		})
	}
}

func TestSubmitStreamGatewayJSON(t *testing.T) {
	plugin, err := pluginruntime.CompilePlugin(documentStreamPlugin, pluginruntime.Options{})
	require.NoError(t, err)
	info := &relaycommon.RelayInfo{OriginModelName: "alias", ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeNewAPI, UpstreamModelName: "document", ChannelBaseUrl: "https://provider.example"}, TaskRelayInfo: &relaycommon.TaskRelayInfo{PublicTaskID: "public-document"}}
	adaptor := New(plugin)
	adaptor.Init(info)
	client, _ := gin.CreateTestContext(httptest.NewRecorder())
	client.Request = httptest.NewRequest(http.MethodPost, "/compile", nil)
	client.Set("task_request", map[string]any{})
	require.Nil(t, adaptor.ValidateRequestAndSetAction(client, info))
	for _, body := range []string{`{"document":"hello","units":2}`, "invalid"} {
		resp := &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/json; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(body))}
		parsed, taskErr := adaptor.ParseResponse(client, resp, info)
		require.False(t, client.Writer.Written())
		if body == "invalid" {
			require.NotNil(t, taskErr)
			require.True(t, taskErr.NoRetry)
			continue
		}
		require.Nil(t, taskErr)
		require.Equal(t, float64(2), parsed.Immediate.UsageFacts["units"])
	}
}
