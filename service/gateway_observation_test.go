package service

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/model"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service/redaction"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/service/upstreamhealth"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func gatewayObservationFixture(t *testing.T) func(bool) (*gin.Context, func()) {
	t.Helper()
	prior, redis, secret := gatewaypolicy.Get(), common.RedisEnabled, common.CryptoSecret
	policy := gatewaypolicy.Defaults()
	policy.SamplePercent = 100
	gatewaypolicy.Publish(policy)
	common.RedisEnabled = false
	common.CryptoSecret = common.GetUUID()
	t.Cleanup(func() { gatewaypolicy.Publish(prior); common.RedisEnabled = redis; common.CryptoSecret = secret })
	return func(protected bool) (*gin.Context, func()) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/messages", strings.NewReader(`{"model":"demo","metadata":{"session_id":"opaque"},"messages":[{"role":"user","content":"private input"}]}`))
		if protected {
			c.Request = c.Request.WithContext((&redaction.Session{}).ProtectedContext(c.Request.Context()))
		}
		t.Cleanup(func() { common.CleanupBodyStorage(c) })
		return c, BeginGatewayObservation(c, false)
	}
}

func observeAttempt(t *testing.T, c *gin.Context, key string, body string) *relaycommon.RelayInfo {
	t.Helper()
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 7, UpstreamModelName: "demo", ApiKey: key}}
	req, err := http.NewRequestWithContext(c.Request.Context(), "POST", "https://example.invalid", bytes.NewReader([]byte(body)))
	require.NoError(t, err)
	ObserveGatewayHTTP(c, info, req, []byte(`{"model":"demo","system":"pre hook"}`))
	read, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, body, string(read))
	require.NoError(t, req.Body.Close())
	return info
}

func TestGatewayObservationSuccessAndIsolation(t *testing.T) {
	start := gatewayObservationFixture(t)
	for index, turn := range []struct {
		key, body string
		success   bool
	}{
		{"first", `{"model":"demo","system":"initial"}`, true},
		{"wrong", `{"model":"demo","system":"error"}`, false},
		{"second", `{"model":"other","system":"initial","messages":[{"role":"user","content":"next"}]}`, true},
	} {
		c, finish := start(false)
		require.NotEmpty(t, GatewaySession(c, nil))
		require.Equal(t, GatewaySession(c, nil), GatewaySession(c.Copy(), nil))
		observeAttempt(t, c.Copy(), "internal", turn.body)
		require.Empty(t, observation(c).snapshot.Attempts)
		info := observeAttempt(t, c, turn.key, turn.body)
		resp := &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"usage":{"cache_read_input_tokens":0}}`))}
		ObserveGatewayHTTPResponse(c, resp)
		_, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		other := model.NewLogOther()
		appendGatewayDiagnostics(c, info, other, !turn.success)
		doc := gjson.Parse(other.JSONString()).Get("admin_info")
		require.Equal(t, "0", doc.Get("cache_break.cache_read_tokens").Raw)
		if index == 2 {
			require.True(t, doc.Get("cache_break.key_changed").Bool())
			require.True(t, doc.Get("cache_break.model_changed").Bool())
			require.Equal(t, "appended", doc.Get("cache_break.output.kind").String())
			require.Equal(t, "unchanged", doc.Get("cache_break.input.kind").String())
		}
		CompleteGatewayRequest(c, info, turn.success)
		finish()
		require.False(t, doc.Get("replay_id").Exists())
		saved, err := replay.Load(c.Request.Context(), gjson.Get(other.JSONString(), "admin_info.replay_id").String())
		require.NoError(t, err)
		require.False(t, saved.MetadataOnly)
		require.Len(t, saved.Attempts, 1)
		require.NotContains(t, string(saved.Input), "private input")
		require.NotContains(t, string(saved.Attempts[0].Converted), "pre hook")
		require.NotContains(t, other.JSONString(), "private input")
	}
}

func TestGatewayObservationSamplesSemanticFailureBeforeSettlement(t *testing.T) {
	start := gatewayObservationFixture(t)
	policy := gatewaypolicy.Get()
	policy.SamplePercent = 0
	gatewaypolicy.Publish(policy)
	ctx, finish := start(false)
	ctx.Set("gateway_virtual_owner", ctx)
	ctx.Set("gateway_virtual_model", gin.H{"name": "demo", "model": "resolved"})
	info := &relaycommon.RelayInfo{OriginModelName: "resolved", RelayFormat: types.RelayFormatClaude, ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 7, UpstreamModelName: "upstream"}}
	attempt := upstreamhealth.Begin(ctx, time.Now())
	ObserveGatewayPayload(ctx, info, []byte(`{"model":"upstream","messages":[]}`), false)
	upstreamhealth.ObservePayload(ctx, nil)
	child := model.NewLogOther()
	appendGatewayDiagnostics(ctx.Copy(), info, child, false)
	require.NotContains(t, child.JSONString(), "virtual_model")
	require.NotContains(t, child.JSONString(), "replay_id")
	other := model.NewLogOther()
	appendGatewayDiagnostics(ctx, info, other, false)
	admin := gjson.Parse(other.JSONString()).Get("admin_info")
	require.Equal(t, "resolved", admin.Get("virtual_model.model").String())
	require.False(t, admin.Get("replay_id").Exists())
	health := HealthObservation{Context: ctx, Attempt: attempt, ChannelID: 7, Protocol: types.RelayFormatClaude}
	health.Finish(info, nil)
	CompleteGatewayRequest(ctx, info, true)
	require.False(t, observation(ctx).complete)
	finish()
	id := gjson.Get(other.JSONString(), "admin_info.replay_id").String()
	require.NotEmpty(t, id)
	snapshot, err := replay.Load(ctx.Request.Context(), id)
	require.NoError(t, err)
	require.Equal(t, "demo", snapshot.Model)
	require.Equal(t, "resolved", snapshot.ResolvedModel)
	require.Equal(t, "upstream", snapshot.Attempts[0].Model)
}

func TestGatewayObservationMetadataOnly(t *testing.T) {
	start := gatewayObservationFixture(t)
	c, finish := start(true)
	observeAttempt(t, c, "first", `{"model":"demo","system":"earlier"}`)
	info := observeAttempt(t, c, "second", `{"model":"demo","system":"later"}`)
	other := model.NewLogOther()
	appendGatewayDiagnostics(c, info, other, false)
	require.NotContains(t, other.JSONString(), "cache_break")
	CompleteGatewayRequest(c, info, true)
	finish()
	snapshot, err := replay.Load(c.Request.Context(), observation(c).snapshot.ID)
	require.NoError(t, err)
	require.True(t, snapshot.MetadataOnly)
	require.Empty(t, snapshot.Input)
	require.Len(t, snapshot.Attempts, 2)
	for _, attempt := range snapshot.Attempts {
		require.Empty(t, attempt.Converted)
		require.Empty(t, attempt.Outbound)
	}
}

func TestGatewayCaptureReasons(t *testing.T) {
	start := gatewayObservationFixture(t)
	for _, tc := range []struct {
		name                                     string
		warning, severe, complete, capture, want bool
	}{
		{"warning", true, false, true, true, false},
		{"no completion", false, false, false, true, false},
		{"error after cap", true, true, true, true, true},
		{"disabled", true, true, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := gatewaypolicy.Get()
			policy.SamplePercent = 0
			policy.ReplayCapture = &tc.capture
			gatewaypolicy.Publish(policy)
			ctx, finish := start(false)
			info := observeAttempt(t, ctx, "demo", `{"model":"demo"}`)
			if tc.warning {
				for index := 0; index < 33; index++ {
					info.RecordConversionDiagnostics(ctx, []types.ConversionDiagnostic{{Code: strings.Repeat("w", index+1), Severity: types.ConversionDiagnosticWarning}})
				}
			}
			if tc.severe {
				info.RecordConversionDiagnostics(ctx, []types.ConversionDiagnostic{{Code: "failure", Severity: types.ConversionDiagnosticError}})
			}
			other := model.NewLogOther()
			appendGatewayDiagnostics(ctx, info, other, false)
			if tc.complete {
				CompleteGatewayRequest(ctx, info, true)
			}
			finish()
			finish()
			_, err := replay.Load(ctx.Request.Context(), observation(ctx).snapshot.ID)
			require.Equal(t, tc.want, err == nil)
			require.Equal(t, tc.want, gjson.Get(other.JSONString(), "admin_info.replay_id").Exists())
		})
	}
}
