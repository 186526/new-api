package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func trafficTestChannel(t *testing.T, name string, upstream *relayRetryUpstream) int {
	t.Helper()
	channel := &model.Channel{Name: name, Type: constant.ChannelTypeOpenAI, Key: "fixture", Status: common.ChannelStatusEnabled, Group: "default", Models: partialTestModel, BaseURL: &upstream.server.URL}
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: partialTestModel, Group: "default", Enabled: true}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("channel_id=?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Unscoped().Delete(channel).Error)
	})
	return channel.Id
}

func TestTrafficCanaryRelayChargesCaller(t *testing.T) {
	fixture := preparePartialBilling(t)
	disableRelayRetryPerfMetrics(t)
	startExactTestStorage(t)
	previous := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(previous) })
	baseline := newRelayRetryUpstream(t, func(_ int32, writer http.ResponseWriter, _ *http.Request) { relayRetryFailure(writer, 503) })
	candidate := newRelayRetryUpstream(t, func(_ int32, writer http.ResponseWriter, _ *http.Request) { relayRetryAnswer(writer) })
	trafficTestChannel(t, "control", baseline)
	target := trafficTestChannel(t, "canary", candidate)
	policy := gatewaypolicy.Defaults()
	policy.Replay = false
	policy.CacheDiff = false
	policy.Experiments = []gatewaypolicy.TrafficExperiment{{
		Version: "trial", Mode: "canary", Percent: 100, ChannelID: target, Model: partialTestModel,
		TokenID: fixture.token.Id, UserID: fixture.user.Id, Group: "default",
	}}
	gatewaypolicy.Publish(policy)
	engine := gin.New()
	engine.POST("/v1/chat/completions", middleware.BodyStorageCleanup(), middleware.TokenAuth(), func(ctx *gin.Context) {
		ctx.Set(common.RequestIdKey, common.GetUUID())
		finish := service.BeginGatewayObservation(ctx, false)
		defer finish()
		ctx.Next()
	}, middleware.Distribute(), func(ctx *gin.Context) {
		Relay(ctx, types.RelayFormatOpenAI)
	})
	t.Cleanup(func() { drainGoPool(t) })
	request := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"claude-partial-test","messages":[{"role":"user","content":"hello"}]}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("X-Session-Id", "stable")
	output := httptest.NewRecorder()
	engine.ServeHTTP(output, request)
	require.Equal(t, http.StatusOK, output.Code, output.Body.String())
	require.Equal(t, "ok", gjson.Get(output.Body.String(), "choices.0.message.content").String())
	require.Zero(t, baseline.attempts.Load())
	require.EqualValues(t, 1, candidate.attempts.Load())
	assertResponsesWSAccounting(t, fixture, []int{1000})
	require.Eventually(t, func() bool {
		reports := service.TrafficReports(t.Context())
		return len(reports) == 1 && reports[0].Candidate.Successes == 1 && reports[0].Candidate.Quota == 1000
	}, time.Second, 10*time.Millisecond)
}

func TestTrafficMirrorExercisesProbeWithoutProductionDebits(t *testing.T) {
	db := probePairDB(t)
	captured := make(chan string, 1)
	host := gatewayReplayHost{transport: probeFixtureTransport{
		"traffic.invalid": probePairServer(t, captured, []string{
			`{"choices":[{"delta":{"content":"mirror answer"},"finish_reason":"stop"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1}}`, "[DONE]",
		}),
	}}
	endpoint := "https://traffic.invalid"
	channel := model.Channel{Type: constant.ChannelTypeOpenAI, Key: "fixture", Name: "mirror", BaseURL: &endpoint, Models: "deepseek-flash", Status: common.ChannelStatusEnabled}
	require.NoError(t, db.Create(&channel).Error)
	rule := gatewaypolicy.TrafficExperiment{Version: "one", Mode: "mirror", Percent: 100, ChannelID: channel.Id, Model: channel.Models}
	policy := gatewaypolicy.Get()
	policy.Experiments = []gatewaypolicy.TrafficExperiment{rule}
	gatewaypolicy.Publish(policy)
	input := []byte(`{"model":"deepseek-flash","messages":[{"role":"user","content":"private content"}]}`)
	mirror := replay.Mirror{
		Rule: rule, Host: host,
		Input:    replay.Snapshot{ID: common.GetUUID(), Model: channel.Models, ResolvedModel: channel.Models, Path: "/v1/chat/completions", Session: "test", Input: input},
		Baseline: replay.Result{ChannelID: channel.Id + 1, Status: 200, Terminal: "completed"},
	}
	run, err := mirror.Execute(t.Context(), func(string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, "completed", run.Status, run.Error)
	require.Positive(t, run.ReservedQuota)
	require.Len(t, captured, 1)
	body := <-captured
	require.NotContains(t, body, "private content")
	require.Equal(t, "false", gjson.Get(body, "store").Raw)
	require.Len(t, run.Results, 2)
	require.Equal(t, channel.Id, run.Results[1].ChannelID)
	require.EqualValues(t, 1, *run.Results[1].OutputTokens)
	// The fixture deliberately provides no user or token tables.
	require.EqualValues(t, 1, common.RDB.DBSize(t.Context()).Val())
	require.Nil(t, db.First(&channel, channel.Id).Error)
	require.Zero(t, channel.UsedQuota)
}
