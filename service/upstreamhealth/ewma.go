package upstreamhealth

import (
	"context"
	"math"
	"strconv"
	"time"

	"github.com/186526/new-api/setting/gatewaypolicy"
)

func smooth(previous, sample float64) float64 {
	if previous == 0 {
		return sample
	}
	return .8*previous + .2*sample
}

func (report *Report) adjustEWMA(recent []observation, now time.Time) bool {
	if !gatewaypolicy.Get().HealthEWMA || len(recent) == 0 {
		return false
	}
	consecutive := 0
	for index, sample := range recent {
		failure := 0.
		if sample.Reason != "" {
			failure = 1
			consecutive++
		} else {
			consecutive = 0
			if sample.Millis > 0 {
				report.FirstEWMA = smooth(report.FirstEWMA, float64(sample.Millis))
			}
			if sample.TokenMillis > 0 {
				report.TokenEWMA = smooth(report.TokenEWMA, sample.TokenMillis)
			}
		}
		if index == 0 {
			report.ErrorEWMA = failure
		} else {
			report.ErrorEWMA = .8*report.ErrorEWMA + .2*failure
		}
	}
	report.lastSample = recent[len(recent)-1].At
	if consecutive >= 5 {
		delay := min(5*time.Minute, 30*time.Second<<min(4, consecutive-5))
		if now.Before(time.UnixMicro(report.lastSample).Add(delay)) {
			report.Multiplier = 0
			report.Reasons = append(report.Reasons, "paused")
			return true
		}
		report.Probe = true
		report.Reasons = append(report.Reasons, "probe")
	}
	if len(recent) >= minimumSamples {
		// Express first output and token time in seconds for a 100-token response.
		cost := (report.FirstEWMA + 100*report.TokenEWMA) / 1000
		report.Multiplier = math.Max(.05, (1-report.ErrorEWMA)/(1+cost))
		report.Reasons = append(report.Reasons, "ewma")
	}
	return true
}

// AcquireProbe runs only after a draw. A new observation creates a new probe generation.
func (report Report) AcquireProbe(parent context.Context) bool {
	if !report.Probe {
		return true
	}
	if client := shared(); client != nil {
		ctx, cancel := context.WithTimeout(parent, 75*time.Millisecond)
		defer cancel()
		acquired, err := client.SetNX(ctx, key(report.Route)+":probe:"+strconv.FormatInt(report.lastSample, 10), "1", Horizon).Result()
		return err == nil && acquired
	}
	local.Lock()
	defer local.Unlock()
	lane := local.lanes[report.Route]
	if lane == nil || lane.probed >= report.lastSample {
		return false
	}
	lane.probed = report.lastSample
	return true
}

func (attempt *Attempt) Record(ctx context.Context, route Route, reason string, tokens int64) {
	_, first := attempt.Result()
	sample := observation{Reason: reason}
	if first > 0 {
		sample.Millis = max(1, first.Milliseconds())
		elapsed := time.Since(attempt.started) - first
		if tokens > 1 && elapsed > 0 {
			sample.TokenMillis = float64(elapsed) / float64(time.Millisecond) / float64(tokens-1)
		}
	}
	record(ctx, route, sample)
}
