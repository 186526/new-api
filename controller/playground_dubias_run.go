package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	"github.com/186526/new-api/constant"
	"github.com/186526/new-api/middleware"
	"github.com/186526/new-api/model"
	"github.com/186526/new-api/pkg/dubias"
	"github.com/186526/new-api/service"
	lmfpd "github.com/Ikaleio/dubias/sdk/go"
	"github.com/gin-gonic/gin"
)

var (
	dubiasPool     dubias.Pool
	errDubiasAuth  = errors.New("authorization")
	errDubiasPrice = errors.New("pricing")
	errDubiasLease = errors.New("lease")
	errDubiasDrain = errors.New("draining")
)

type dubiasEvent struct {
	name    string
	payload gin.H
}
type dubiasRun struct {
	plan     dubiasPlan
	owner    service.AuthIdentity
	lease    *model.DubiasRunLease
	requests []dubias.Request
	ip       string
	slots    int
	drain    <-chan struct{}
	stop     context.CancelCauseFunc
	events   chan dubiasEvent
	samples  [3]dubias.Sample
	receipts [3]*service.DubiasObservation
	probes   []*service.DubiasObservation
	probeMu  sync.Mutex
}

func PlaygroundDubiasRun(c *gin.Context) {
	var input struct {
		Ticket string `json:"ticket"`
	}
	if !readDubiasRequest(c, &input, 512) {
		return
	}
	owner, valid := middleware.GetSessionAuthIdentity(c)
	if !valid || len(input.Ticket) != 43 {
		dubiasInvalid(c, 400)
		return
	}
	run := &dubiasRun{owner: owner, ip: c.ClientIP(), slots: 1, events: make(chan dubiasEvent, 8)}
	signal, _ := c.Get("dubias_drain")
	run.drain, _ = signal.(<-chan struct{})
	if err := run.validate(c, input.Ticket); err != nil {
		dubiasRoundError(c, err)
		return
	}
	if run.plan.Options.Parallel {
		run.slots = 3
	}
	if !dubiasPool.Acquire(run.slots) {
		dubiasRoundError(c, model.ErrDubiasBusy)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Minute)
	defer cancel()
	lease, err := model.ClaimDubiasQuote(ctx, owner, input.Ticket)
	if err != nil {
		dubiasPool.Release(run.slots, false)
		dubiasRoundError(c, err)
		return
	}
	run.lease = lease
	defer run.release()
	stream := dubiasStream{writer: c.Writer}
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache, no-store")
	c.Header("X-Accel-Buffering", "no")
	if !stream.write(dubiasEvent{"started", gin.H{"group": run.plan.Group, "model": run.plan.Options.Model}}) {
		dubiasPool.Release(run.slots, false)
		return
	}
	run.serve(ctx, &stream)
}

func (run *dubiasRun) validate(c *gin.Context, ticket string) error {
	raw, err := model.LoadDubiasQuote(c.Request.Context(), run.owner, ticket)
	if err != nil {
		return err
	}
	if json.Unmarshal([]byte(raw), &run.plan) != nil || len(run.plan.Challenges) != 3 || run.plan.Group != common.GetContextKeyString(c, constant.ContextKeyUsingGroup) || !run.plan.Options.Valid() {
		return model.ErrDubiasConflict
	}
	groups, err := run.plan.groups(c.Request.Context(), common.GetContextKeyString(c, constant.ContextKeyUserGroup))
	if err != nil {
		return err
	}
	if len(groups) == 0 || !slices.Equal(groups, run.plan.Candidates) {
		return model.ErrDubiasConflict
	}
	digest := run.plan.Digest
	_, run.requests, err = run.plan.prepare(c)
	if err != nil {
		return err
	}
	if digest != run.plan.Digest {
		return model.ErrDubiasConflict
	}
	return nil
}

func (run *dubiasRun) release() {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := run.lease.Release(ctx); err != nil {
		common.SysError(common.LogText("failed to release Dubias lease: %s", err.Error()))
	}
}

type dubiasStream struct {
	writer gin.ResponseWriter
	seq    int
}

func (stream *dubiasStream) write(event dubiasEvent) bool {
	frame := ": keepalive\n\n"
	if event.name != "" {
		stream.seq++
		event.payload["seq"] = stream.seq
		raw, err := json.Marshal(event.payload)
		if err != nil {
			return false
		}
		frame = fmt.Sprintf("event: %s\ndata: %s\n\n", event.name, raw)
	}
	// Gin Flush drops transport errors. The initial frame must be flushed successfully before dispatch.
	var transport http.ResponseWriter = stream.writer
	if wrapped, ok := transport.(interface{ Unwrap() http.ResponseWriter }); ok {
		transport = wrapped.Unwrap()
	}
	ctl := http.NewResponseController(transport)
	if err := ctl.SetWriteDeadline(time.Now().Add(5 * time.Second)); err == nil {
		defer ctl.SetWriteDeadline(time.Time{})
	}
	_, err := stream.writer.Write([]byte(frame))
	return err == nil && ctl.Flush() == nil
}

func (run *dubiasRun) serve(parent context.Context, stream *dubiasStream) {
	ctx, stop := context.WithCancelCause(parent)
	run.stop = stop
	defer stop(nil)
	done := make(chan struct{})
	go func() { defer close(done); defer close(run.events); run.execute(ctx) }()
	defer func() { stop(nil); <-done }()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	drain := run.drain
	var timeout <-chan time.Time
	for {
		select {
		case <-drain:
			drain = nil
			timer := time.NewTimer(max(0, time.Duration(common.GetEnvOrDefault("SHUTDOWN_TIMEOUT_SECONDS", 120)-10)*time.Second))
			defer timer.Stop()
			timeout = timer.C
		case <-timeout:
			stop(errDubiasDrain)
		case <-ticker.C:
			renewCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
			err := run.lease.Renew(renewCtx)
			cancel()
			if err != nil {
				stop(errDubiasLease)
			}
			if !stream.write(dubiasEvent{}) {
				return
			}
		case event, open := <-run.events:
			if !open {
				stream.write(run.terminal(ctx))
				return
			}
			if !stream.write(event) {
				return
			}
		}
	}
}

func (run *dubiasRun) emit(ctx context.Context, event dubiasEvent) {
	select {
	case run.events <- event:
	case <-ctx.Done():
	}
}
func (run *dubiasRun) stopped(ctx context.Context) bool {
	select {
	case <-run.drain:
		return true
	default:
		return ctx.Err() != nil
	}
}

func (run *dubiasRun) execute(ctx context.Context) {
	outputs := run.detect(ctx)
	if ctx.Err() != nil {
		return
	}
	scorer, err := dubias.Detector(ctx)
	if err != nil {
		run.stop(err)
		return
	}
	analysis, err := scorer.Analyze(ctx, outputs)
	if err != nil {
		run.stop(err)
		return
	}
	ranking := dubiasResult{Group: run.plan.Group, BuiltAt: scorer.BuiltAt(), Decision: analysis.Decision, UsedOutputs: analysis.UsedOutputs, Results: analysis.Results[:min(3, len(analysis.Results))]}
	run.emit(ctx, dubiasEvent{"ranking", gin.H{"ranking": ranking}})
	if !run.plan.Options.Tokenizer || run.stopped(ctx) {
		return
	}
	result := dubias.Probe(ctx, run.plan.Options.Model, run.slots, run.probe)
	run.emit(ctx, dubiasEvent{"tokenizer", gin.H{"sent": len(run.probes), "result": result}})
}

func (run *dubiasRun) detect(ctx context.Context) []lmfpd.Output {
	defer dubiasPool.Release(run.slots, false)
	outputs := make([]lmfpd.Output, 3)
	for index, req := range run.requests {
		outputs[index].ExpectedCount = req.Expected
	}
	var workers sync.WaitGroup
	for index, request := range run.requests {
		if run.stopped(ctx) {
			break
		}
		sample := func() {
			run.emit(ctx, dubiasEvent{"sample", gin.H{"sample": dubias.Sample{Index: index + 1, Status: "running"}}})
			start := time.Now()
			reply := run.dispatch(ctx, request)
			run.receipts[index] = reply.observation
			outputs[index] = lmfpd.Output{Text: reply.text, ExpectedCount: request.Expected}
			receipt, _ := reply.observation.Snapshot()
			run.samples[index] = dubias.Sample{Index: index + 1, Status: reply.status, Duration: time.Since(start).Milliseconds(), Numbers: len(lmfpd.ParseNumbers(reply.text)), Receipt: receipt}
			run.emit(ctx, dubiasEvent{"sample", gin.H{"sample": run.samples[index]}})
		}
		if run.slots == 1 {
			sample()
		} else {
			workers.Go(sample)
		}
	}
	workers.Wait()
	return outputs
}

func (run *dubiasRun) probe(ctx context.Context, text string) dubias.ProbeUsage {
	if run.stopped(ctx) || !dubiasPool.AcquireProbe(ctx) {
		return dubias.ProbeUsage{}
	}
	defer dubiasPool.Release(1, true)
	request, err := run.plan.Options.Build(text, 0, nil)
	if err != nil || run.stopped(ctx) {
		return dubias.ProbeUsage{}
	}
	reply := run.dispatch(ctx, request)
	run.probeMu.Lock()
	defer run.probeMu.Unlock()
	run.probes = append(run.probes, reply.observation)
	run.emit(ctx, dubiasEvent{"tokenizer", gin.H{"sent": len(run.probes)}})
	return reply.usage
}

func (run *dubiasRun) terminal(ctx context.Context) dubiasEvent {
	total, extra, incomplete := 0, 0, false
	add := func(receipt dubias.Receipt) {
		extra += receipt.Extra
		if receipt.Quota == nil || receipt.State == "partial" || receipt.State == "unknown" {
			incomplete = true
		}
		if receipt.Quota != nil {
			total += *receipt.Quota
		}
	}
	for index, observation := range run.receipts {
		if observation == nil {
			run.samples[index] = dubias.Sample{Index: index + 1, Status: "unsent", Receipt: dubias.Receipt{State: "not_needed", Quota: new(int)}}
			continue
		}
		run.samples[index].Receipt, _ = observation.Snapshot()
		add(run.samples[index].Receipt)
	}
	for _, observation := range run.probes {
		receipt, _ := observation.Snapshot()
		add(receipt)
	}
	event := dubiasEvent{"done", gin.H{"samples": run.samples, "quota": total + extra, "extra": extra, "incomplete": incomplete}}
	if run.stopped(ctx) {
		event.name = "error"
		reason := "unavailable"
		switch cause := context.Cause(ctx); cause {
		case errDubiasAuth, errDubiasPrice, errDubiasLease:
			reason = cause.Error()
		case context.DeadlineExceeded:
			reason = "timeout"
		case context.Canceled:
			reason = "canceled"
		case errDubiasDrain, nil:
			reason = "draining"
		}
		event.payload["reason"] = reason
	}
	return event
}
