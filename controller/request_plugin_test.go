package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/jsplugin"
	"github.com/186526/new-api/pluginkit"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestRequestPluginRelay(t *testing.T) {
	fixture := preparePartialBilling(t)
	disableRelayRetryPerfMetrics(t)
	startExactTestStorage(t)
	previousPolicy := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previousPolicy) })
	policy := gatewaypolicy.Defaults()
	policy.ExactCache = &gatewaypolicy.ExactCachePolicy{Version: "plugins", Models: []string{partialTestModel}}
	gatewaypolicy.Publish(policy)
	previous := jsplugin.CurrentExtensions()
	t.Cleanup(func() { jsplugin.PublishExtensions(previous) })
	upstream := newRelayRetryUpstream(t, func(_ int32, writer http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil || gjson.GetBytes(body, "messages.0.content").String() != "patched" ||
			request.Header.Get("X-Plugin-Test") != "ok" {
			relayRetryFailure(writer, 400)
			return
		}
		// A hot update between send and reply must not drop the reply filter.
		jsplugin.PublishExtensions(&jsplugin.Extensions{})
		relayRetryAnswer(writer)
	})
	channel := &model.Channel{Name: "request-plugin", Type: constant.ChannelTypeOpenAI, Key: "test", Status: common.ChannelStatusEnabled, Group: "default", Models: partialTestModel, BaseURL: &upstream.server.URL}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Group: "default", Model: partialTestModel, Enabled: true}).Error)
	t.Cleanup(func() {
		drainGoPool(t)
		require.NoError(t, model.DB.Where("channel_id=?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Unscoped().Delete(channel).Error)
	})
	engine := gin.New()
	path := "/v1/chat/completions"
	engine.POST(path, middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute(), func(ctx *gin.Context) {
		ctx.Set(common.RequestIdKey, common.GetUUID())
		Relay(ctx, types.RelayFormatOpenAI)
	})
	post := func(hooks string) *httptest.ResponseRecorder {
		t.Helper()
		plugin, err := pluginkit.CompilePlugin(`export const meta={apiVersion:1,key:"rp-check",name:"Check",version:"1.0.0",author:{name:"Test"}};
`+hooks, pluginkit.Options{})
		require.NoError(t, err)
		jsplugin.PublishExtensions(&jsplugin.Extensions{Instances: []jsplugin.Instance{{Kind: "request", ID: 1, Plugin: plugin}}})
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(exactTestInput))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", fmt.Sprintf("Bearer sk-%s", fixture.token.Key))
		reply := httptest.NewRecorder()
		engine.ServeHTTP(reply, request)
		return reply
	}
	for _, hooks := range []string{
		`export function ingress(){return {action:"reject",code:"denied"}}`,
		`export function ingress(){return {action:"continue",effects:[{type:"json.patch",ops:[{op:"replace",path:"/model",value:"other"}]}]}}`,
		`export function request(){return {action:"reject",code:"denied"}}`,
		`export function outbound(){return {action:"continue",effects:[{type:"json.patch",ops:[{op:"add",path:"/max_tokens",value:9999}]}]}}`,
		`export function egress(){return {action:"reject",code:"denied"}}`,
	} {
		reply := post(hooks)
		if strings.Contains(hooks, `action:"reject"`) {
			require.Equal(t, http.StatusBadRequest, reply.Code, reply.Body.String())
		} else {
			require.Equal(t, http.StatusInternalServerError, reply.Code, reply.Body.String())
		}
		require.Zero(t, upstream.attempts.Load(), hooks)
	}
	const chain = `
export function ingress(){return {action:"continue",effects:[{type:"json.patch",ops:[{op:"replace",path:"/messages/0/content",value:"patched"}]}]}}
export function request(ctx,req){return req.body.messages[0].content==="patched"?{action:"continue"}:{action:"reject",code:"order"}}
export function outbound(){return {action:"continue",effects:[{type:"header.patch",set:{"X-Plugin-Test":"ok"}}]}}
export function egress(ctx,req){return req.headers.authorization?{action:"reject",code:"credentials"}:{action:"continue"}}
export function reply(ctx,res){return {action:"continue",mask:[{index:0,start:0,end:2}]}}
export function report(){return {}}
`
	reply := post(chain)
	require.Equal(t, 200, reply.Code, reply.Body.String())
	require.EqualValues(t, 1, upstream.attempts.Load())
	require.Equal(t, "***", gjson.Get(reply.Body.String(), "choices.0.message.content").String())
	require.Equal(t, 200, post(chain).Code)
	require.EqualValues(t, 2, upstream.attempts.Load())
	drainGoPool(t)
	require.NoError(t, model.DB.First(fixture.user, fixture.user.Id).Error)
	require.NoError(t, model.DB.First(fixture.token, fixture.token.Id).Error)
	require.EqualValues(t, 98000, fixture.user.Quota)
	require.EqualValues(t, 1000, fixture.token.RemainQuota)
	stats, err := replay.ExactStats(t.Context())
	require.NoError(t, err)
	require.Zero(t, stats.Hits)
}
