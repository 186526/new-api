package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/common"
	relaycommon "github.com/186526/new-api/relay/common"
	"github.com/186526/new-api/relaykit/types"
	"github.com/186526/new-api/service"
	"github.com/186526/new-api/service/replay"
	"github.com/186526/new-api/setting/gatewaypolicy"

	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// Use one session per bucket. Two turns in each session must receive the
// same sampling decision even when diagnostics repeat within a turn.
func replaySampleSessions(t *testing.T) []string {
	t.Helper()
	sessions := make([]string, 100)
	remaining := len(sessions)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", nil)
	for candidate := 0; remaining > 0 && candidate < 10000; candidate++ {
		id := strconv.Itoa(candidate)
		ctx.Request.Header.Set("X-Session-Id", id)
		principal := service.GatewaySession(ctx, nil)
		hash, err := strconv.ParseUint(common.GenerateHMAC("sample:" + principal)[:8], 16, 32)
		require.NoError(t, err)
		bucket := hash % 100
		if sessions[bucket] == "" {
			sessions[bucket] = id
			remaining--
		}
	}
	require.Zero(t, remaining)
	return sessions
}

type replaySampleCase struct {
	name     string
	percent  int
	severity types.ConversionDiagnosticSeverity
	expected int64
}

func (scenario replaySampleCase) observe(t *testing.T, session string) time.Duration {
	const body = `{"model":"replay-test","messages":[{"role":"user","content":"hello"}]}`
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
	ctx.Request.Header.Set("X-Session-Id", session)
	defer common.CleanupBodyStorage(ctx)
	info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAI, OriginModelName: "replay-test", ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, UpstreamModelName: "replay-test"}}
	diagnostic := types.ConversionDiagnostic{Code: "test", Severity: scenario.severity}
	start := time.Now()
	finish := service.BeginGatewayObservation(ctx, false)
	service.ObserveGatewayPayload(ctx, info, []byte(body), false)
	info.RecordConversionDiagnostics(ctx, []types.ConversionDiagnostic{diagnostic, diagnostic})
	service.CompleteGatewayRequest(ctx, info, true)
	finish()
	return time.Since(start)
}

type replayFootprint struct {
	records, bytes, sets, memory int64
}

func replayRedisStats(t *testing.T, archive *redis.Client) replayFootprint {
	t.Helper()
	const index = "gateway:replay:v1:index"
	ctx := t.Context()
	var stats replayFootprint
	count, err := archive.ZCard(ctx, index).Result()
	require.NoError(t, err)
	stats.records = count
	if count > 0 {
		stats.bytes, err = archive.HGet(ctx, index+":sizes", "@bytes").Int64()
		require.NoError(t, err)
	}
	for _, section := range []string{"memory", "commandstats"} {
		raw, err := archive.Info(ctx, section).Result()
		require.NoError(t, err)
		for line := range strings.SplitSeq(raw, "\r\n") {
			if value, ok := strings.CutPrefix(line, "used_memory:"); ok {
				stats.memory, err = strconv.ParseInt(value, 10, 64)
				require.NoError(t, err)
			}
			if value, ok := strings.CutPrefix(line, "cmdstat_set:calls="); ok {
				calls, _, _ := strings.Cut(value, ",")
				stats.sets, err = strconv.ParseInt(calls, 10, 64)
				require.NoError(t, err)
			}
		}
	}
	require.Positive(t, stats.memory)
	return stats
}

func (scenario replaySampleCase) measure(t *testing.T, archive *redis.Client, sessions []string) {
	policy := gatewaypolicy.Get()
	policy.SamplePercent = scenario.percent
	policy.CacheDiff = false
	gatewaypolicy.Publish(policy)
	before := replayRedisStats(t, archive)
	times := make([]time.Duration, 0, 2*len(sessions))
	for range 2 {
		for _, session := range sessions {
			times = append(times, scenario.observe(t, session))
		}
	}
	after := replayRedisStats(t, archive)
	slices.Sort(times)
	observed := after.records - before.records
	metrics := map[string]int64{
		"requests":                 int64(len(times)),
		"snapshots":                observed,
		"encrypted_bytes":          after.bytes - before.bytes,
		"redis_set_calls":          after.sets - before.sets,
		"redis_memory_delta_bytes": after.memory - before.memory,
	}
	for _, percent := range []int{50, 95, 99} {
		metrics[fmt.Sprintf("observation_p%d_ns", percent)] = times[percent*len(times)/100-1].Nanoseconds()
	}
	t.Logf("REPLAY_MEASURE %s", common.GetJsonString(map[string]any{"name": scenario.name, "metrics": metrics}))
	require.Equal(t, scenario.expected, observed)
	require.Equal(t, observed*2, after.sets-before.sets)
	if scenario.percent == 1 {
		snapshots, err := replay.List(t.Context(), 2)
		require.NoError(t, err)
		require.Len(t, snapshots, 2)
		require.NotEmpty(t, snapshots[0].Session)
		require.Equal(t, snapshots[0].Session, snapshots[1].Session)
	}
}

func TestReplaySamplingWithRedis(t *testing.T) {
	gin.SetMode(gin.TestMode)
	archive := replayDatabases(t)
	sessions := replaySampleSessions(t)
	for _, scenario := range []replaySampleCase{
		{"warning-0", 0, types.ConversionDiagnosticWarning, 0},
		{"warning-1", 1, types.ConversionDiagnosticWarning, 2},
		{"warning-100", 100, types.ConversionDiagnosticWarning, 200},
		{"error-0", 0, types.ConversionDiagnosticError, 200},
	} {
		t.Run(scenario.name, func(t *testing.T) { scenario.measure(t, archive, sessions) })
	}
	keys, err := common.RDB.DBSize(t.Context()).Result()
	require.NoError(t, err)
	require.Zero(t, keys)
}
