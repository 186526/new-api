package replay

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/186526/new-api/setting/gatewaypolicy"
	"github.com/go-redis/redis/v8"
)

const jobTimeout = 2 * time.Minute

var slots = make(chan struct{}, 2)
var active sync.Map

func (request *RunRequest) validate() error {
	if !enabled() || !common.RunsAdmin() {
		return ErrDisabled
	}
	if len(request.SnapshotIDs) == 0 || len(request.SnapshotIDs) > 8 {
		return ErrInvalid
	}
	for index, id := range request.SnapshotIDs {
		if !validID.MatchString(id) || slices.Contains(request.SnapshotIDs[:index], id) {
			return ErrInvalid
		}
	}
	if request.Mode == "offline" {
		if len(request.ChannelIDs) > 0 || request.MaxQuota != 0 || request.Warmup {
			return ErrInvalid
		}
		return nil
	}
	if request.Mode != "live" || len(request.ChannelIDs) == 0 || len(request.ChannelIDs) > 4 || len(request.ChannelIDs)*len(request.SnapshotIDs) > 16 {
		return ErrInvalid
	}
	for index, id := range request.ChannelIDs {
		if id <= 0 || slices.Contains(request.ChannelIDs[:index], id) {
			return ErrInvalid
		}
	}
	quota := gatewaypolicy.Get().ShadowQuota
	if request.MaxQuota == 0 {
		request.MaxQuota = quota
	}
	if request.MaxQuota <= 0 || request.MaxQuota > quota || shared() == nil {
		return ErrBudget
	}
	return nil
}

func prepareRun(ctx context.Context, request RunRequest) ([]Snapshot, error) {
	turns := make([]Snapshot, 0, len(request.SnapshotIDs))
	for _, id := range request.SnapshotIDs {
		snap, err := Load(ctx, id)
		if err != nil {
			return nil, err
		}
		if snap.MetadataOnly || sourceProtocol(snap.Path) == "" {
			return nil, ErrInvalid
		}
		if request.Warmup && (snap.Session == "" || len(turns) > 0 && turns[0].Session != snap.Session) {
			return nil, ErrInvalid
		}
		turns = append(turns, snap)
	}
	// Preserve caller order for older snapshots with second-resolution timestamps.
	slices.SortStableFunc(turns, compareTime)
	return turns, nil
}

func Start(ctx context.Context, request RunRequest, host Host) (Run, error) {
	if err := request.validate(); err != nil {
		return Run{}, err
	}
	if !StorageAvailable() {
		return Run{}, ErrStorage
	}
	select {
	case slots <- struct{}{}:
	default:
		return Run{}, ErrBusy
	}
	turns, err := prepareRun(ctx, request)
	if err != nil {
		<-slots
		return Run{}, err
	}
	request.SnapshotIDs = make([]string, len(turns))
	for index, turn := range turns {
		request.SnapshotIDs[index] = turn.ID
	}
	request.ChannelIDs = slices.Clone(request.ChannelIDs)
	run := Run{ID: common.GetUUID(), RunRequest: request, Status: "running", CreatedAt: time.Now().Unix(), Results: []Result{}}
	if run.Mode == "live" {
		run.BaselineChannelID = request.ChannelIDs[0]
	}
	if err := run.persist(ctx, "start"); err != nil {
		<-slots
		appmetrics.ObserveReplay("failure", "task_start")
		return Run{}, err
	}
	appmetrics.ObserveReplay("task", "started")
	jobCtx, cancel := context.WithTimeout(context.Background(), jobTimeout)
	active.Store(run.ID, cancel)
	client := shared()
	go func(worker Run) {
		var listener sync.WaitGroup
		defer func() { cancel(); listener.Wait(); active.Delete(worker.ID); <-slots }()
		if client != nil {
			listener.Go(func() { watchCancel(jobCtx, worker.ID, cancel, client) })
		}
		worker.execute(jobCtx, host, turns)
	}(run)
	return run, nil
}

func (run *Run) save(ctx context.Context) error {
	return run.persist(ctx, "update")
}

func (run *Run) persist(ctx context.Context, action string) error {
	// Let an in-flight worker spend its existing reservation on the final state.
	if action != "finish" && !StorageAvailable() {
		return ErrStorage
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key := prefix + "run:" + run.ID
	data, err := seal(key, run)
	if action == "finish" && errors.Is(err, ErrInvalid) {
		run.Status, run.Error = "failed", "report_too_large"
		run.Results, run.Channels = []Result{}, nil
		data, err = seal(key, run)
	}
	if err != nil {
		return err
	}
	if state := storage.Load(); state != nil && state.client != nil {
		return state.reports.apply(ctx, state.client, recordWrite{
			action: action, id: run.ID, data: data, created: run.CreatedAt,
		})
	}
	if !localOnly() {
		return ErrStorage
	}
	jobs.put(run.ID, localRecord{data: data, expires: time.Unix(run.CreatedAt, 0).Add(retention)})
	return nil
}

func GetRun(ctx context.Context, id string) (Run, error) {
	if !validID.MatchString(id) {
		return Run{}, ErrInvalid
	}
	var run Run
	err := jobs.read(ctx, prefix+"run:"+id, id, &run)
	if err == nil && run.Status == "running" && time.Since(time.Unix(run.CreatedAt, 0)) > jobTimeout+3*time.Second {
		run.Status = "failed"
		run.Error = "timeout"
	}
	return run, err
}

func Stop(ctx context.Context, id string) (Run, error) {
	run, err := GetRun(ctx, id)
	if !errors.Is(err, ErrStorage) && (err != nil || run.Status != "running") {
		return run, err
	}
	if err != nil {
		run = Run{ID: id}
	}
	if cancel, ok := active.Load(id); ok {
		cancel.(context.CancelFunc)()
	}
	if client := shared(); client != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := client.Set(ctx, prefix+"cancel:"+id, "1", jobTimeout).Err(); err != nil {
			return Run{}, err
		}
	} else if err != nil {
		return Run{}, err
	}
	run.Status = "cancelling"
	return run, nil
}

func watchCancel(ctx context.Context, id string, cancel context.CancelFunc, client *redis.Client) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			found, err := client.Exists(ctx, prefix+"cancel:"+id).Result()
			if err != nil || found > 0 || !enabled() {
				cancel()
				return
			}
		}
	}
}

func (run *Run) execute(ctx context.Context, host Host, turns []Snapshot) {
	defer func() {
		if recover() != nil {
			run.Error = "worker_failed"
		}
		run.finish(ctx)
	}()
	for index, snap := range turns {
		if ctx.Err() != nil || !enabled() {
			return
		}
		if run.Mode == "offline" {
			if len(snap.Attempts) == 0 {
				run.append(Result{SnapshotID: snap.ID, Error: "baseline_missing"})
			}
			for _, attempt := range snap.Attempts {
				if ctx.Err() != nil {
					return
				}
				run.append(compare(ctx, host, snap, attempt))
			}
		} else {
			if !run.probe(ctx, host, snap, run.Warmup && index < len(turns)-1) {
				return
			}
		}
		if err := run.save(ctx); err != nil {
			run.Error = "storage_failed"
			return
		}
	}
}

func (run *Run) probe(ctx context.Context, host Host, snap Snapshot, warmup bool) bool {
	for _, id := range run.ChannelIDs {
		if ctx.Err() != nil || !enabled() {
			return false
		}
		result := Result{SnapshotID: snap.ID, ChannelID: id, Model: snap.Model, Warmup: warmup, Terminal: "missing"}
		session := snap.ID
		if run.Warmup {
			session = snap.Session
		}
		cancelled := false
		storageFailed := false
		probe := Probe{Snapshot: snap, Session: common.GenerateHMAC(run.ID + ":" + session + ":" + strconv.Itoa(id)), Reserve: func(amount int) error {
			if err := run.reserve(ctx, amount); err != nil {
				cancelled = errors.Is(err, context.Canceled)
				return err
			}
			result.ReservedQuota = amount
			err := run.save(ctx)
			storageFailed = err != nil
			return err
		}}
		host.Probe(ctx, probe, &result)
		if storageFailed {
			run.Error = "storage_failed"
			return false
		}
		if cancelled {
			run.Status = "cancelled"
			return false
		}
		run.append(result)
		if result.Error == "budget_exceeded" || result.Error == "budget_unavailable" || result.ProjectedQuota != nil && *result.ProjectedQuota > result.ReservedQuota {
			run.Error = "budget_exceeded"
			return false
		}
	}
	return true
}

func (run *Run) append(result Result) {
	if result.ProjectedQuota != nil {
		run.ProjectedQuota += *result.ProjectedQuota
	}
	run.Results = append(run.Results, result)
	if run.Mode == "live" && !result.Warmup {
		run.reportLive()
	}
}

func (run *Run) finish(ctx context.Context) {
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		run.Status = "failed"
		run.Error = "timeout"
	case ctx.Err() != nil || !enabled() || run.Status == "cancelled":
		run.Status = "cancelled"
	case run.Error != "":
		run.Status = "failed"
	default:
		run.Status = "completed"
		if !slices.ContainsFunc(run.Results, func(item Result) bool { return !item.Warmup && item.Error == "" }) {
			run.Status = "failed"
		}
	}
	run.FinishedAt = time.Now().Unix()
	if err := run.persist(context.Background(), "finish"); err != nil {
		appmetrics.ObserveReplay("failure", "task_finish")
		common.SysError(common.LogText("failed to persist replay run %s", run.ID))
		return
	}
	appmetrics.ObserveReplay("task", run.Status)
}
