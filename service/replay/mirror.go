package replay

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/186526/new-api/common"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/186526/new-api/setting/gatewaypolicy"
)

// Mirror pairs a single sanitized input with the production result. The
// production channel is never called a second time. No snapshot is created.
type Mirror struct {
	Rule     gatewaypolicy.TrafficExperiment
	Input    Snapshot
	Baseline Result
	Host
}

func (mirror Mirror) enabled() bool {
	policy := gatewaypolicy.Get()
	return mirror.Rule.Mode == "mirror" && mirror.Rule.Percent > 0 && policy.CaptureEnabled() &&
		policy.ShadowQuota > 0 && slices.Contains(policy.Experiments, mirror.Rule)
}

func (mirror Mirror) Probe(ctx context.Context, probe Probe, result *Result) {
	reserve := probe.Reserve
	probe.Reserve = func(amount int) error {
		if !mirror.enabled() {
			return context.Canceled
		}
		if err := reserve(amount); err != nil {
			return err
		}
		if !mirror.enabled() {
			return context.Canceled
		}
		return ctx.Err()
	}
	mirror.Host.Probe(ctx, probe, result)
}

// Execute uses the same paid-probe gate and report capacity as manual tests.
// The publisher exposes the run ID only after reserving terminal space.
func (mirror Mirror) Execute(parent context.Context, publish func(string) error) (run Run, err error) {
	if !mirror.enabled() || !common.RunsRelay() {
		return Run{}, ErrDisabled
	}
	if !StorageAvailable() || StorageClient() == nil || shared() == nil {
		return Run{}, ErrStorage
	}
	if mirror.Input.MetadataOnly || len(mirror.Input.Input) == 0 || mirror.Baseline.ChannelID == mirror.Rule.ChannelID ||
		mirror.Input.ResolvedModel != mirror.Rule.Model || mirror.Input.Session == "" {
		return Run{}, ErrInvalid
	}
	snapshot, err := prepare(mirror.Input)
	if err != nil || snapshot.MetadataOnly || snapshot.ResolvedModel == "" {
		return Run{}, ErrInvalid
	}
	ctx, cancel := context.WithTimeout(parent, jobTimeout)
	defer cancel()
	run = Run{ID: common.GetUUID(), Status: "running", CreatedAt: time.Now().Unix(),
		RunRequest:        RunRequest{Mode: "live", ChannelIDs: []int{mirror.Rule.ChannelID}, MaxQuota: gatewaypolicy.Get().ShadowQuota},
		BaselineChannelID: mirror.Baseline.ChannelID}
	if err := run.persist(ctx, "start"); err != nil {
		return Run{}, err
	}
	appmetrics.ObserveReplay("task", "started")
	defer func() {
		if recover() != nil {
			run.Error = "worker_failed"
			err = errors.New("mirror worker failed")
		}
		run.finish(ctx)
	}()
	if err = publish(run.ID); err != nil {
		run.Error = "storage_failed"
		return run, err
	}
	mirror.executeProbe(ctx, &run, snapshot)
	return run, nil
}

func (mirror Mirror) executeProbe(ctx context.Context, run *Run, snapshot Snapshot) {
	// A sample describes a comparison only, never a stored snapshot ID.
	snapshot.ID = ""
	baseline := mirror.Baseline
	baseline.SnapshotID = ""
	run.probe(ctx, mirror, snapshot, false)
	if len(run.Results) == 0 {
		return
	}
	if run.Results[0].Error != "" && run.Error == "" {
		run.Error = run.Results[0].Error
	}
	run.ChannelIDs = []int{baseline.ChannelID, mirror.Rule.ChannelID}
	run.Results = append([]Result{baseline}, run.Results...)
	run.reportLive()
}
