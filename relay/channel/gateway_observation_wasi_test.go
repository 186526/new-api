//go:build hookjs_wasi

package channel

import (
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/internal/replaytest"
	"github.com/186526/new-api/pkg/hookjs"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func installObservationScript(t *testing.T) {
	t.Helper()
	previous, _ := hookjs.LoadedSetting()
	t.Cleanup(func() {
		scripts, err := hookjs.ParseScripts(previous)
		require.NoError(t, err)
		require.NoError(t, hookjs.LoadSetting(previous, scripts))
	})
	const config = `{"fields":[{"key":"","binding":"channel:29","mode":"upstream_request","script":"function upstreamRequestHook(input){input.body.max_tokens=24;input.body.model='alternate';return {action:'rewrite',body:input.body}}"}]}`
	scripts, err := hookjs.ParseScripts(config)
	require.NoError(t, err)
	require.NoError(t, hookjs.LoadSetting(config, scripts))
	require.NotNil(t, hookjs.ChannelUpstreamScript(29, hookjs.ModeUpstreamRequest))
	require.Nil(t, hookjs.ChannelUpstreamScript(30, hookjs.ModeUpstreamRequest))
	require.Nil(t, hookjs.GlobalUpstreamScript(hookjs.ModeUpstreamRequest))
}

func TestGatewayObservationAfterChannelScript(t *testing.T) {
	installObservationScript(t)
	previous, secret := gatewaypolicy.Get(), common.CryptoSecret
	originalDB, enabled := common.RDB, common.RedisEnabled
	primary, archive := miniredis.RunT(t), miniredis.RunT(t)
	for _, instance := range []*miniredis.Miniredis{primary, archive} {
		identity := common.GetUUID()
		replaytest.SetArchiveInfo(instance, identity)
	}
	client := redis.NewClient(&redis.Options{Addr: primary.Addr()})
	t.Cleanup(func() {
		gatewaypolicy.Publish(previous)
		common.CryptoSecret, common.RDB, common.RedisEnabled = secret, originalDB, enabled
		require.NoError(t, client.Close())
	})
	common.CryptoSecret, common.RDB, common.RedisEnabled = common.GetUUID(), client, true
	t.Setenv("REPLAY_REDIS_CONN_STRING", "redis://"+archive.Addr())
	t.Cleanup(replay.StartStorage())
	require.True(t, replay.StorageAvailable())
	policy := gatewaypolicy.Defaults()
	policy.SamplePercent = 100
	gatewaypolicy.Publish(policy)
	service.InitHttpClient()
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		body, err := io.ReadAll(request.Body)
		if err != nil || gjson.GetBytes(body, "max_tokens").Int() != 24 || gjson.GetBytes(body, "model").String() != "alternate" {
			t.Errorf("did not receive the channel rewrite: %v", err)
		}
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer server.Close()
	ctx, _ := newChatContextWithStorage(t, []byte(`{"model":"client","max_tokens":4,"messages":[{"role":"user","content":"private"}]}`))
	finish := service.BeginGatewayObservation(ctx, false)
	info := streamChatInfo()
	info.ChannelId, info.RelayFormat, info.IsStream = 29, types.RelayFormatOpenAI, false
	info.OriginModelName, info.UpstreamModelName = "client", "provider"
	converted := []byte(`{"model":"provider","max_tokens":12,"messages":[{"role":"user","content":"private"}]}`)
	health := service.HealthObservation{Context: ctx, Attempt: upstreamhealth.Begin(ctx, time.Now()), ChannelID: info.ChannelId, Protocol: "openai"}
	resp, err := DoApiRequestWithBody(&upstreamBodyAdaptor{BaseURL: server.URL}, ctx, info, converted)
	require.NoError(t, err)
	_, err = io.ReadAll(resp.Body)
	require.NoError(t, resp.Body.Close())
	require.NoError(t, err)
	health.Finish(info, nil)
	require.EqualValues(t, 1, calls.Load())
	service.CompleteGatewayRequest(ctx, info, true)
	finish()
	verifyRecordedStages(t)
	reports := upstreamhealth.Reports(t.Context(), []upstreamhealth.Candidate{
		{Route: upstreamhealth.Route{ChannelID: info.ChannelId, Model: "alternate", Protocol: health.Protocol}},
		{Route: upstreamhealth.Route{ChannelID: info.ChannelId, Model: "provider", Protocol: health.Protocol}},
	}, true)
	require.Equal(t, 1, reports[0].Samples)
	require.Zero(t, reports[1].Samples)
	require.Equal(t, "provider", info.UpstreamModelName)
}

func verifyRecordedStages(t *testing.T) {
	t.Helper()
	recent, err := replay.List(t.Context(), 1)
	require.NoError(t, err)
	require.Len(t, recent, 1)
	snap, err := replay.Load(t.Context(), recent[0].ID)
	require.NoError(t, err)
	require.Len(t, snap.Attempts, 1)
	attempt := snap.Attempts[0]
	require.EqualValues(t, 4, gjson.GetBytes(snap.Input, "max_tokens").Int())
	require.EqualValues(t, 12, gjson.GetBytes(attempt.Converted, "max_tokens").Int())
	require.EqualValues(t, 24, gjson.GetBytes(attempt.Outbound, "max_tokens").Int())
	require.Equal(t, http.StatusOK, attempt.Status)
	require.Equal(t, "alternate", attempt.Model)
	for _, body := range [][]byte{snap.Input, attempt.Converted, attempt.Outbound} {
		require.NotContains(t, string(body), "private")
	}
}
