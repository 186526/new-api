package upstreamhealth

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestSharedHealthAndQuota(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	old, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = old, enabled; _ = client.Close() })
	ctx := t.Context()
	candidate := Candidate{Route: Route{ChannelID: 821, Model: "m", Protocol: "openai"}, Account: Account("test"), Ledger: "api"}
	now := time.Now()
	quota := Quota{ChannelID: 821, Account: candidate.Account, Updated: now.Unix(), Windows: []Window{{Ledger: "api", Remaining: .72, ResetAt: now.Add(time.Minute).Unix()}}}
	PublishQuota(ctx, quota)
	for range 20 {
		Record(ctx, candidate.Route, "", time.Second)
	}
	// Simulate a second process reading the shared data.
	local.Lock()
	delete(local.lanes, candidate.Route)
	delete(local.quota, candidate.ChannelID)
	local.Unlock()
	require.Contains(t, ActiveRoutes(ctx), candidate.Route)
	report := Reports(ctx, []Candidate{candidate}, true)[0]
	require.Equal(t, 20, report.Samples)
	require.Equal(t, 20, report.Trend[9].Samples)
	require.Equal(t, 1.5, report.Multiplier)
	require.NotNil(t, report.Remaining)
	require.Equal(t, .72, *report.Remaining)
	for range 10 {
		Record(ctx, candidate.Route, "empty", 0)
	}
	report = Reports(ctx, []Candidate{candidate}, false)[0]
	require.Equal(t, .1, report.Multiplier)
	require.Equal(t, 10, report.Failures)
	require.Equal(t, "empty", report.LastFailure)
	require.Equal(t, 30, report.Samples)
}

func TestQuotaMatching(t *testing.T) {
	now := time.Now()
	candidate := Candidate{Route: Route{ChannelID: 2, Model: "gemini-3"}, Account: "x", Ledger: "api"}
	for _, tc := range []struct {
		account, model, family, ledger string
		ratio                          float64
		reset                          time.Duration
		want                           float64
	}{
		{"x", "", "gemini", "api", 1, time.Minute, 1.5},
		{"x", "", "claude", "api", 1, time.Minute, 1},
		{"x", "gemini-4", "", "api", 1, time.Minute, 1},
		{"x", "gemini-3", "", "vibe", 1, time.Minute, 1},
		{"y", "gemini-3", "", "api", 1, time.Minute, 1},
		{"x", "gemini-3", "", "api", .09, time.Minute, 1},
		{"x", "gemini-3", "", "api", 0, time.Minute, 1},
		{"x", "gemini-3", "", "api", 1, -time.Minute, 1},
		{"x", "gemini-3", "", "api", 1, 2 * time.Hour, 1},
	} {
		quota := Quota{ChannelID: 2, Updated: now.Unix(), Account: tc.account, Windows: []Window{{Model: tc.model, Family: tc.family, Ledger: tc.ledger, Remaining: tc.ratio, ResetAt: now.Add(tc.reset).Unix()}}}
		report := Report{Multiplier: 1, Counts: Counts{Samples: 30}}
		report.applyQuota(now, candidate, quota)
		require.Equal(t, tc.want, report.Multiplier)
		if tc.ratio == 0 {
			require.NotNil(t, report.Remaining)
			require.Zero(t, *report.Remaining)
		}
	}
}

func TestObserveHTTPDoesNotReadEarlyOrShareAttempt(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	attempt := Begin(ctx, time.Now())
	body := strings.NewReader(`{"choices":[]}`)
	resp := &http.Response{StatusCode: 200, Body: io.NopCloser(body)}
	initial := resp.Body
	ObserveHTTP(ctx.Copy(), resp)
	require.Equal(t, initial, resp.Body)
	require.Nil(t, StreamObserver(ctx.Copy()))
	ObserveHTTP(ctx, resp)
	require.EqualValues(t, body.Size(), body.Len())
	raw, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, `{"choices":[]}`, string(raw))
	reason, _ := attempt.Result()
	require.Equal(t, "empty", reason)
}

func TestFirstMeaningfulOutput(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	attempt := Begin(ctx, time.Now().Add(-time.Second))
	stream := StreamObserver(ctx)
	stream(`{"type":"ping"}`)
	stream(`{"choices":[{"delta":{"role":"assistant","content":""}}]}`)
	_, first := attempt.Result()
	require.Zero(t, first)
	stream(`{"type":"content_block_delta","delta":{"text":"abc"}}`)
	reason, first := attempt.Result()
	require.Empty(t, reason)
	require.GreaterOrEqual(t, first, time.Second)
	require.Equal(t, "missing_terminal", CheckStream([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\ndata: [DONE]")))
	require.Empty(t, CheckStream([]byte("data: {\"type\":\"content_block_delta\",\"delta\":{\"text\":\"hi\"}}\n\ndata: {\"type\":\"message_stop\"}")))
}

func TestHealthPolicySwitches(t *testing.T) {
	original := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(original) })
	for _, policy := range []gatewaypolicy.Policy{{Enabled: true}, {Health: true}} {
		gatewaypolicy.Publish(policy)
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		require.Nil(t, Begin(ctx, time.Now()))
		require.Empty(t, ActiveRoutes(t.Context()))
	}
}
