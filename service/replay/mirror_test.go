package replay

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/stretchr/testify/require"
)

type mirrorTestHost struct {
	reserveHost
	received Snapshot
}

func (host *mirrorTestHost) Probe(ctx context.Context, probe Probe, result *Result) {
	host.received = probe.Snapshot
	host.reserveHost.Probe(ctx, probe, result)
	if result.Error == "" {
		elapsed := int64(11)
		result.TTFTMillis = &elapsed
		result.Status = 200
	}
}

func mirrorFixture(t *testing.T) (Mirror, *mirrorTestHost) {
	t.Helper()
	policy := gatewaypolicy.Get()
	t.Cleanup(func() { gatewaypolicy.Publish(policy) })
	snapshot := replayFixture()
	snapshot.ResolvedModel = snapshot.Model
	rule := gatewaypolicy.TrafficExperiment{Version: "v1", Mode: "mirror", Model: snapshot.Model, ChannelID: 81, Percent: 100}
	current := gatewaypolicy.Defaults()
	current.ShadowQuota = 5
	current.Experiments = []gatewaypolicy.TrafficExperiment{rule}
	gatewaypolicy.Publish(current)
	first := int64(17)
	host := &mirrorTestHost{}
	return Mirror{Rule: rule, Input: snapshot, Baseline: Result{ChannelID: 80, Status: 200, TTFTMillis: &first}, Host: host}, host
}

func TestMirrorBudgetAndReportIsolation(t *testing.T) {
	primary, store := useStorage(t)
	mirror, host := mirrorFixture(t)
	ctx := t.Context()
	publish := func(id string) error {
		running, err := GetRun(ctx, id)
		require.NoError(t, err)
		require.Equal(t, "running", running.Status)
		return nil
	}
	run, err := mirror.Execute(ctx, publish)
	require.NoError(t, err)
	require.Equal(t, "completed", run.Status)
	require.Equal(t, 1, host.sent)
	require.NotContains(t, string(host.received.Input), "private")
	require.Empty(t, host.received.ID)
	require.EqualValues(t, 1, primary.DBSize(ctx).Val())
	for _, key := range store.Keys() {
		require.True(t, strings.HasPrefix(key, prefix+"run:"))
	}
	saved, err := GetRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, 3, saved.ReservedQuota)
	require.Equal(t, []int{80, 81}, saved.ChannelIDs)
	require.Len(t, saved.Results, 2)
	require.EqualValues(t, -6, *saved.Results[1].TTFTDelta)
	run, err = mirror.Execute(ctx, publish)
	require.NoError(t, err)
	require.Equal(t, "budget_exceeded", run.Error)
	require.Equal(t, 1, host.sent)
}

func TestMirrorCancelOrFailurePreventsSending(t *testing.T) {
	for _, mode := range []string{"cancel", "storage", "policy", "budget", "paused", "metadata", "capacity"} {
		t.Run(mode, func(t *testing.T) {
			if mode == "capacity" {
				t.Setenv("REPLAY_REPORT_MAX_BYTES", "100")
			}
			_, instance := useStorage(t)
			mirror, host := mirrorFixture(t)
			pause := func() {
				policy := gatewaypolicy.Get()
				policy.ReplayCapture = new(bool)
				gatewaypolicy.Publish(policy)
			}
			if mode == "paused" {
				pause()
			}
			if mode == "metadata" {
				mirror.Input.MetadataOnly = true
			}
			ctx := t.Context()
			run, err := mirror.Execute(ctx, func(id string) error {
				switch mode {
				case "cancel":
					_, err := Stop(ctx, id)
					return err
				case "storage":
					instance.Del(prefix + "run:" + id)
				case "policy":
					pause()
				case "budget":
					shared().Set(ctx, prefix+"budget:"+time.Now().UTC().Format("20060102"), "invalid", time.Minute)
				}
				return nil
			})
			require.Zero(t, host.sent)
			if mode == "capacity" || mode == "paused" || mode == "metadata" {
				require.Error(t, err)
				require.Empty(t, instance.Keys())
				return
			}
			require.NoError(t, err)
			require.NotEqual(t, "completed", run.Status)
		})
	}
}
