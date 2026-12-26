package replay

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestGatewayReplayChannelReport(t *testing.T) {
	run := Run{RunRequest: RunRequest{Mode: "live", ChannelIDs: []int{9, 1, 4}}, BaselineChannelID: 9}
	warm, slow, fast, zero := int64(1000), int64(120), int64(10), int64(0)
	run.append(Result{ChannelID: 9, SnapshotID: "warm", Warmup: true, TTFTMillis: &warm})
	run.append(Result{ChannelID: 1, SnapshotID: "warm", Warmup: true, TTFTMillis: &zero})
	require.Empty(t, run.Channels)
	for _, turn := range []struct {
		id            string
		first, second *int64
	}{{"first", &slow, &fast}, {"second", &fast, &zero}, {"third", &fast, nil}} {
		run.append(Result{ChannelID: 9, SnapshotID: turn.id, TTFTMillis: turn.first, Status: 200, Terminal: "completed"})
		run.append(Result{ChannelID: 1, SnapshotID: turn.id, TTFTMillis: turn.second, Status: 200, Terminal: "limit", CachePresent: true})
		run.append(Result{ChannelID: 4, SnapshotID: turn.id, Error: "upstream_status", Status: 403})
	}
	require.Nil(t, run.Results[1].Changed)
	require.Equal(t, int64(-110), *run.Results[3].TTFTDelta)
	require.Nil(t, run.Results[4].TTFTDelta)
	require.Len(t, run.Channels, 3)
	require.Equal(t, 3, run.Channels[0].Samples)
	require.Equal(t, slow, *run.Channels[0].P95)
	require.Equal(t, fast, *run.Channels[0].P50)
	require.Nil(t, run.Channels[0].P50Delta)
	report := run.Channels[1]
	require.Equal(t, 2, report.TTFTCount)
	require.Equal(t, zero, *report.Min)
	require.Equal(t, fast, *report.Max)
	require.Equal(t, -fast, *report.P50Delta)
	require.Equal(t, fast-slow, *report.P95Delta)
	require.ElementsMatch(t, []string{"terminal", "cache_present", "ttft_ms"}, report.ChangedFields)
	require.Equal(t, report.ChangedFields, run.Results[3].ChangedFields)
	require.Nil(t, run.Channels[2].P95)
	require.Nil(t, run.Channels[2].P95Delta)
	require.Contains(t, run.Channels[2].ChangedFields, "status")
}
