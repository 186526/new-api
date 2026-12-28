package upstreamhealth

import (
	"testing"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/alicebob/miniredis/v2"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestEWMAIsolationAndProbe(t *testing.T) {
	original := gatewaypolicy.Get()
	defer gatewaypolicy.Publish(original)
	policy, err := gatewaypolicy.Parse(`{"health_ewma":true}`)
	require.NoError(t, err)
	gatewaypolicy.Publish(policy)
	now := time.Now()
	var lane history
	for index := range 19 {
		lane.add(observation{At: now.Add(time.Duration(index-40) * time.Second).UnixMicro(), Millis: 100, TokenMillis: 10})
	}
	require.Equal(t, 1., lane.summarize(now).Multiplier)
	lane.add(observation{At: now.Add(-20 * time.Second).UnixMicro(), Millis: 600, TokenMillis: 60})
	report := lane.summarize(now)
	require.InDelta(t, 200., report.FirstEWMA, 0.001)
	require.InDelta(t, 20., report.TokenEWMA, 0.001)
	require.Less(t, report.Multiplier, 1.)
	for index := range 5 {
		lane.add(observation{At: now.Add(time.Duration(index-4) * time.Second).UnixMicro(), Reason: "empty"})
	}
	require.Zero(t, lane.summarize(now.Add(29*time.Second)).Multiplier)
	report = lane.summarize(now.Add(30 * time.Second))
	report.Route = Route{ChannelID: 4888, Model: "probe", Protocol: "claude"}
	require.True(t, report.Probe)
	require.Positive(t, report.Multiplier)
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previous, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = previous, enabled; require.NoError(t, client.Close()) })
	require.True(t, report.AcquireProbe(t.Context()))
	require.False(t, report.AcquireProbe(t.Context()))
	lane.add(observation{At: now.Add(31 * time.Second).UnixMicro(), Reason: "empty"})
	require.Zero(t, lane.summarize(now.Add(90*time.Second)).Multiplier)
	lane.add(observation{At: now.Add(92 * time.Second).UnixMicro(), Millis: 100})
	require.False(t, lane.summarize(now.Add(92*time.Second)).Probe)
	require.Positive(t, lane.summarize(now.Add(92*time.Second)).Multiplier)
}
