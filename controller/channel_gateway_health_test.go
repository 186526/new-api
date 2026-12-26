package controller

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/upstreamhealth"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func TestGatewayHealthEmptyResponsesStillSettlesOnce(t *testing.T) {
	fixture := newResponsesWSBillingTest(t, `tier("request", fixed(0.002))`, func(*websocket.Conn, *http.Request) {})
	var calls atomic.Int64
	fixture.httpUpstream = func(writer http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writer.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(writer, `{"object":"response","status":"completed","output":[],"text":{"format":{"type":"text"}},"usage":{"input_tokens":42,"output_tokens":1,"total_tokens":43}}`)
	}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, fixture.gatewayURL+"/v1/responses", strings.NewReader(`{"model":"ws-billing","input":"hello"}`))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer sk-"+fixture.token.Key)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	require.NoError(t, err)
	defer response.Body.Close()
	raw, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, response.StatusCode)
	require.Contains(t, string(raw), `"output":[]`)
	select {
	case <-fixture.httpDone:
	case <-time.After(3 * time.Second):
		t.Fatal("relay did not complete")
	}
	fixture.closeAndWait(t)
	waitPerfCounters(t, 1)
	require.EqualValues(t, 1, calls.Load())
	route := upstreamhealth.Route{ChannelID: fixture.channel.Id, Model: "gpt-4o", Protocol: types.RelayFormatOpenAIResponses}
	report := upstreamhealth.Reports(t.Context(), []upstreamhealth.Candidate{{Route: route}}, true)[0]
	require.Equal(t, 1, report.Samples)
	require.Equal(t, "empty", report.LastFailure)
	assertResponsesWSAccounting(t, fixture, []int{1000})
}

func TestGatewayHealthSemanticAttempt(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	info := &relaycommon.RelayInfo{OriginModelName: "test", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 803, UpstreamModelName: "target"}}
	health := beginChannelHealth(ctx, 803, time.Now())
	response := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("<html>sign in</html>"))}
	upstreamhealth.ObserveHTTP(ctx, response)
	_, err := io.ReadAll(response.Body)
	require.NoError(t, err)
	require.Equal(t, perfmetrics.OutcomeFailure, health.finish(info, nil))
	require.True(t, ctx.GetBool("gateway_semantic_failure"))
	health = beginChannelHealth(ctx, 803, time.Now())
	require.False(t, ctx.GetBool("gateway_semantic_failure"))
	require.Equal(t, perfmetrics.OutcomeIgnored, health.finish(info, types.NewError(io.EOF, types.ErrorCodeInvalidRequest)))
	health = beginChannelHealth(ctx, 803, time.Now())
	info.StreamStatus = relaycommon.NewStreamStatus()
	info.StreamStatus.RequireProtocolTerminal()
	info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonEOF, nil)
	require.Equal(t, perfmetrics.OutcomeFailure, health.finish(info, nil))
	require.True(t, ctx.GetBool("gateway_semantic_failure"))
	require.Error(t, health.validate(info, []byte("data: {}"), true))
}

func TestGatewayHealthReport(t *testing.T) {
	db := setupModelListControllerTestDB(t)
	channel := &model.Channel{Id: 80001, Name: "test", Key: "private-test-value", Type: constant.ChannelTypeOpenAI, Weight: common.GetPointer(uint(50))}
	require.NoError(t, db.Create(channel).Error)
	route := upstreamhealth.Route{ChannelID: channel.Id, Model: "target", Protocol: "openai"}
	for range 20 {
		upstreamhealth.Record(t.Context(), route, "empty", 0)
	}
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest("GET", "/api/option/gateway_health", nil)
	GatewayHealth(ctx)
	require.Equal(t, 200, recorder.Code)
	require.NotContains(t, recorder.Body.String(), channel.Key)
	var result struct {
		Success bool               `json:"success"`
		Data    []gatewayHealthRow `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &result))
	require.True(t, result.Success)
	require.Len(t, result.Data, 1)
	require.Equal(t, route, result.Data[0].Route)
	require.Equal(t, .1, result.Data[0].Multiplier)
	require.Equal(t, result.Data[0].BaseWeight*.1, result.Data[0].EffectiveWeight)
}

func TestGatewayHealthWindowPublication(t *testing.T) {
	now := time.Now()
	reset := now.Add(30 * time.Minute)
	command := &model.Channel{Id: 91801, Type: constant.ChannelTypeOpenAI, Key: "one", Setting: common.GetPointer(`{"balance_source":"commandcode"}`)}
	credit := commandCodeCredits{}
	credit.Credits.MonthlyCredits = 12
	credit.WindowLimits.FiveHour = commandCodeCreditWindow{Cap: 10, Used: 3, ResetAt: reset.UnixMilli()}
	publishCommandCodeWindows(command, []commandCodeCredits{credit})
	mistral := &model.Channel{Id: 91802, Type: constant.ChannelTypeMistral, Key: "two"}
	publishMistralWindows(mistral, &service.MistralQuota{FetchedAt: now, Budgets: []service.MistralBudget{{Scope: "api", UsagePercentage: 30, ResetAt: reset}}})
	agy := &model.Channel{Id: 91803, Type: constant.ChannelTypeAntigravity, Key: `{"refresh_token":"test-refresh"}`}
	publishAntigravityWindows(agy, &service.AntigravityUsage{FetchedAt: now.Unix(), Groups: []service.AntigravityUsageGroup{{DisplayName: "Gemini Models", Buckets: []service.AntigravityUsageBucket{{Window: "weekly", RemainingFraction: .7, ResetTime: reset.Format(time.RFC3339)}}}}})
	for _, channel := range []*model.Channel{command, mistral, agy} {
		route := upstreamhealth.Route{ChannelID: channel.Id, Model: "gemini-4", Protocol: "openai"}
		for range 20 {
			upstreamhealth.Record(t.Context(), route, "", time.Second)
		}
		candidate := service.HealthCandidate(nil, channel, route)
		report := upstreamhealth.Reports(t.Context(), []upstreamhealth.Candidate{candidate}, true)[0]
		require.Equal(t, 1.5, report.Multiplier, channel.Id)
		require.Equal(t, reset.Unix(), report.ResetAt)
		require.NotNil(t, report.Remaining)
		require.InDelta(t, .7, *report.Remaining, .001)
		channel.ChannelInfo.IsMultiKey = true
		require.Empty(t, service.HealthCandidate(nil, channel, route).Account)
	}
}
