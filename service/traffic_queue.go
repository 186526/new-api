package service

import (
	"context"
	"sync"
	"time"

	"github.com/186526/new-api/common"
	appmetrics "github.com/186526/new-api/pkg/metrics"
	"github.com/186526/new-api/service/replay"
)

type trafficQueue struct {
	kind    string
	mu      sync.Mutex
	workers int
	pending chan func(context.Context)
}

var (
	mirrorQueue = trafficQueue{kind: "mirror", pending: make(chan func(context.Context), 8)}
	canaryQueue = trafficQueue{kind: "canary", pending: make(chan func(context.Context), 64)}
)

// Workers exist only while a proxy has pending work. An experiment never
// blocks the production response on an upstream or a Redis round trip.
func (queue *trafficQueue) enqueue(work func(context.Context)) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	select {
	case queue.pending <- work:
		if queue.workers < 2 {
			queue.workers++
			go queue.drain()
		}
	default:
		appmetrics.ObserveReplay(queue.kind, "queue_full")
	}
}

func (queue *trafficQueue) drain() {
	for {
		queue.mu.Lock()
		select {
		case next := <-queue.pending:
			queue.mu.Unlock()
			queue.process(next)
		default:
			queue.workers--
			queue.mu.Unlock()
			return
		}
	}
}

func (queue *trafficQueue) process(work func(context.Context)) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	defer func() {
		if recover() != nil {
			appmetrics.ObserveReplay(queue.kind, "worker_failed")
		}
	}()
	work(ctx)
}

func compareTraffic(ctx context.Context, mirror replay.Mirror, baseline TrafficSample) {
	series := experimentSeries(mirror.Rule)
	run, err := mirror.Execute(ctx, func(id string) error {
		return series.merge(ctx, "run", id)
	})
	if err != nil {
		appmetrics.ObserveReplay("mirror", "unavailable")
		return
	}
	if len(run.Results) != 2 || run.Results[1].ReservedQuota == 0 {
		appmetrics.ObserveReplay("mirror", "not_sent")
		return
	}
	result := run.Results[1]
	candidate := TrafficSample{Requests: 1}
	if run.Status == "completed" {
		candidate.Successes = 1
	}
	if result.TotalMillis != nil {
		candidate.Latency = *result.TotalMillis
	}
	if result.InputTokens != nil {
		candidate.Input = int64(*result.InputTokens)
	}
	if result.OutputTokens != nil {
		candidate.Output = int64(*result.OutputTokens)
	}
	if result.ProjectedQuota != nil {
		candidate.Quota = int64(*result.ProjectedQuota)
	}
	if result.CacheReadTokens != nil {
		candidate.Cached = int64(*result.CacheReadTokens)
	}
	if series.merge(ctx, "baseline", common.GetJsonString(baseline), "candidate", common.GetJsonString(candidate)) != nil {
		appmetrics.ObserveReplay("mirror", "storage")
	}
}
