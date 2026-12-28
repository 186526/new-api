package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/relaykit/dto"
	"github.com/186526/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

const partialTestModel = "claude-partial-test"

type partialStreamCase struct {
	name   string
	events []string
	waive  bool
	charge int
}

func TestRelayClaudePartialAccounting(t *testing.T) {
	const start = `{"type":"message_start","message":{"id":"msg_partial","type":"message","role":"assistant","model":"claude-partial-test","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}`
	const delta = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"partial content"}}`
	const failure = `{"type":"error","error":{"type":"overloaded_error","message":"partial upstream failure"}}`
	for _, scenario := range []partialStreamCase{
		{name: "before output", events: []string{start, failure}},
		{name: "partial output", events: []string{start, delta, failure}, charge: 1000},
		{name: "partial output with waiver", events: []string{start, delta, failure}, waive: true, charge: 1000},
		{name: "empty body default", charge: 1000},
		{name: "empty body waived", waive: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			fixture := preparePartialBilling(t)
			if scenario.waive && len(scenario.events) == 0 {
				common.RetryTimes = 0
			}
			var attempts atomic.Int32
			upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, req *http.Request) {
				attempts.Add(1)
				writer.Header().Set("Content-Type", "text/event-stream")
				for _, data := range scenario.events {
					_, _ = fmt.Fprintf(writer, "data: %s\n\n", data)
				}
			}))
			t.Cleanup(upstream.Close)
			result := relayPartialStream(t, fixture, upstream.URL, scenario.waive)
			require.EqualValues(t, 1, attempts.Load(), result.Body.String())
			if len(scenario.events) > 0 {
				require.Equal(t, 1, strings.Count(result.Body.String(), "partial upstream failure"), result.Body.String())
			}
			if len(scenario.events) == 3 {
				require.Contains(t, result.Body.String(), "partial content")
			}
			if scenario.waive && len(scenario.events) == 0 {
				require.Equal(t, http.StatusBadGateway, result.Code, result.Body.String())
			}
			_, drained := model.WaitDetachedQuotaWork(5 * time.Second)
			require.True(t, drained)
			var charges []int
			if scenario.charge > 0 {
				charges = []int{scenario.charge}
			}
			assertResponsesWSAccounting(t, fixture, charges)
		})
	}
}

func preparePartialBilling(t *testing.T) *responsesWSBillingTest {
	t.Helper()
	user, token := setupResponsesWSRequestTest(t)
	prevTimeout, prevRetry := constant.StreamingTimeout, common.RetryTimes
	prevBatch, prevLog, prevCount, prevQuota := common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit
	constant.StreamingTimeout, common.RetryTimes = 30, 2
	common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = false, true, false, 500000
	t.Cleanup(func() {
		constant.StreamingTimeout, common.RetryTimes = prevTimeout, prevRetry
		common.BatchUpdateEnabled, common.LogConsumeEnabled, constant.CountToken, common.QuotaPerUnit = prevBatch, prevLog, prevCount, prevQuota
	})
	withTieredBillingConfig(t, map[string]string{partialTestModel: "tiered_expr"}, map[string]string{partialTestModel: `tier("base",fixed(0.002))`})
	require.NoError(t, model.DB.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.UserAccessToken{}))
	require.NoError(t, model.LOG_DB.AutoMigrate(&model.Log{}))
	require.NoError(t, model.DB.Model(user).Updates(map[string]any{"quota": 100000, "setting": `{"billing_preference":"wallet_only"}`}).Error)
	require.NoError(t, model.DB.Model(token).Update("remain_quota", 3000).Error)
	t.Cleanup(func() { require.NoError(t, model.LOG_DB.Where("token_id = ?", token.Id).Delete(&model.Log{}).Error) })
	return &responsesWSBillingTest{user: user, token: token}
}

func registerPartialTestChannel(t *testing.T, upstream string, waive bool, priority int64) {
	t.Helper()
	channel := &model.Channel{Name: "claude-partial", Key: "fixture", Status: common.ChannelStatusEnabled, Type: constant.ChannelTypeAnthropic, Group: "default", Models: partialTestModel, BaseURL: &upstream, Priority: &priority}
	channel.SetSetting(dto.ChannelSettings{NoChargeEmptyFailure: waive})
	require.NoError(t, model.DB.Create(channel).Error)
	require.NoError(t, model.DB.Create(&model.Ability{ChannelId: channel.Id, Model: partialTestModel, Group: "default", Enabled: true, Priority: &priority}).Error)
	t.Cleanup(func() {
		require.NoError(t, model.DB.Where("channel_id = ?", channel.Id).Delete(&model.Ability{}).Error)
		require.NoError(t, model.DB.Delete(channel).Error)
	})
}

func relayPartialStream(t *testing.T, fixture *responsesWSBillingTest, upstream string, waive bool) *httptest.ResponseRecorder {
	t.Helper()
	registerPartialTestChannel(t, upstream, waive, 1)
	engine := gin.New()
	engine.POST("/v1/messages", middleware.TokenAuth(), middleware.Distribute(), func(ctx *gin.Context) {
		ctx.Set(common.RequestIdKey, "partial-test")
		Relay(ctx, types.RelayFormatClaude)
	})
	request := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"stream":true,"messages":[{"role":"user","content":"test"}],"max_tokens":32,"model":"claude-partial-test"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	result := httptest.NewRecorder()
	engine.ServeHTTP(result, request)
	return result
}

func TestRelayClaudeRetriesBeforeDelivery(t *testing.T) {
	fixture := preparePartialBilling(t)
	var firstCalls, nextCalls atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		firstCalls.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(writer, "data: "+`{"type":"error","error":{"type":"overloaded_error","message":"retry early"}}`+"\n\n")
	}))
	t.Cleanup(first.Close)
	next := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		nextCalls.Add(1)
		writer.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(writer, `data: {"type":"message_start","message":{"id":"msg_success","type":"message","role":"assistant","model":"claude-partial-test","content":[],"usage":{"input_tokens":10,"output_tokens":0}}}

data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"healthy reply"}}

data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}

data: {"type":"message_stop"}

`)
	}))
	t.Cleanup(next.Close)
	registerPartialTestChannel(t, next.URL, false, 0)
	recorder := relayPartialStream(t, fixture, first.URL, false)
	require.EqualValues(t, 1, firstCalls.Load())
	require.EqualValues(t, 1, nextCalls.Load(), recorder.Body.String())
	require.Contains(t, recorder.Body.String(), "healthy reply")
	require.NotContains(t, recorder.Body.String(), "retry early")
	assertResponsesWSAccounting(t, fixture, []int{1000})
}
