package upstreamhealth

import (
	"cmp"
	"math"
	"slices"
	"time"
)

const (
	Horizon        = 10 * time.Minute
	minimumSamples = 20
	// Keep a bounded latency reference independent of traffic volume. All
	// attempts in the window still count towards the error rate and trend.
	latencyHistory = 256
)

type Route struct {
	ChannelID int    `json:"channel_id"`
	Model     string `json:"model"`
	Protocol  string `json:"protocol"`
}

type observation struct {
	TokenMillis float64 `json:"token_ms,omitempty"`
	At          int64   `json:"t"`
	Millis      int64   `json:"ms,omitempty"`
	Reason      string  `json:"error,omitempty"`
}

type Counts struct {
	Samples  int `json:"samples"`
	Failures int `json:"failures"`
}

type Report struct {
	FirstEWMA  float64 `json:"first_ewma_ms,omitempty"`
	TokenEWMA  float64 `json:"token_ewma_ms,omitempty"`
	ErrorEWMA  float64 `json:"error_ewma,omitempty"`
	Probe      bool    `json:"probe,omitempty"`
	lastSample int64
	Route
	Counts
	FailureRate float64    `json:"failure_rate"`
	P90Millis   int64      `json:"p90_ms"`
	Multiplier  float64    `json:"multiplier"`
	Reasons     []string   `json:"reasons"`
	LastFailure string     `json:"last_failure,omitempty"`
	Trend       [10]Counts `json:"trend"`
	ResetAt     int64      `json:"reset_at,omitempty"`
	Remaining   *float64   `json:"remaining_ratio,omitempty"`
	Ledger      string     `json:"ledger,omitempty"`
}

type history struct {
	probed   int64
	bySecond map[int64]Counts
	recent   []observation
	updated  int64
}

func (h *history) add(sample observation) {
	second := sample.At / 1e6
	if h.bySecond == nil {
		h.bySecond = make(map[int64]Counts)
	}
	if second > h.updated {
		for ts := range h.bySecond {
			if ts <= second-600 {
				delete(h.bySecond, ts)
			}
		}
		h.updated = second
	}
	counts := h.bySecond[second]
	counts.Samples++
	if sample.Reason != "" {
		counts.Failures++
	}
	h.bySecond[second] = counts
	h.recent = append(h.recent, sample)
	if len(h.recent) > latencyHistory {
		h.recent = h.recent[1:]
	}
}

func (h *history) summarize(now time.Time) Report {
	var report Report
	for ts, counts := range h.bySecond {
		age := now.Unix() - ts
		if age < 0 || age >= 600 {
			continue
		}
		minute := &report.Trend[9-age/60]
		minute.Samples += counts.Samples
		minute.Failures += counts.Failures
		report.Samples += counts.Samples
		report.Failures += counts.Failures
	}
	start := now.Add(-Horizon).UnixMicro()
	recent := make([]observation, 0, len(h.recent))
	for _, sample := range h.recent {
		if sample.At > start {
			recent = append(recent, sample)
		}
	}
	slices.SortStableFunc(recent, func(left, right observation) int { return cmp.Compare(left.At, right.At) })
	report.evaluateAt(recent, now)
	return report
}

func (report *Report) evaluateAt(recent []observation, now time.Time) {
	report.Multiplier = 1
	report.Reasons = []string{}
	if report.Samples > 0 {
		report.FailureRate = float64(report.Failures) / float64(report.Samples)
	}
	var latencies []int64
	for _, sample := range recent {
		if sample.Reason != "" {
			report.LastFailure = sample.Reason
			continue
		}
		if sample.Millis > 0 {
			latencies = append(latencies, sample.Millis)
		}
	}
	// Exclude the three being evaluated. Otherwise three outliers among
	// twenty attempts would raise their own threshold above the regression.
	if len(latencies) > 3 {
		latencies = latencies[:len(latencies)-3]
	}
	if len(latencies) > 0 {
		slices.Sort(latencies)
		report.P90Millis = latencies[(9*len(latencies)-1)/10]
	}
	if report.adjustEWMA(recent, now) || report.Samples < minimumSamples {
		return
	}
	switch {
	case report.FailureRate >= .30:
		report.Multiplier = .1
	case report.FailureRate >= .10:
		report.Multiplier = .5
	}
	if report.Multiplier != 1 {
		report.Reasons = append(report.Reasons, "failure_rate")
	}
	if report.P90Millis > 0 && len(latencies) >= minimumSamples-3 && consecutiveSlow(recent, report.P90Millis) {
		report.Multiplier *= .5
		report.Reasons = append(report.Reasons, "slow_output")
	}
}

func consecutiveSlow(recent []observation, p90 int64) bool {
	if len(recent) < 3 {
		return false
	}
	for _, sample := range recent[len(recent)-3:] {
		if sample.Reason != "" || sample.Millis <= 3*p90 {
			return false
		}
	}
	return true
}

type Window struct {
	Model     string  `json:"model,omitempty"`
	Family    string  `json:"family,omitempty"`
	Ledger    string  `json:"ledger,omitempty"`
	Name      string  `json:"window"`
	Remaining float64 `json:"remaining_ratio"`
	ResetAt   int64   `json:"reset_at"`
}

type Quota struct {
	ChannelID int      `json:"channel_id"`
	Account   string   `json:"account"`
	Updated   int64    `json:"updated_at"`
	Windows   []Window `json:"windows"`
}

type Candidate struct {
	Route
	Account string
	Ledger  string
}

func (report *Report) applyQuota(now time.Time, candidate Candidate, quota Quota) {
	if quota.ChannelID != candidate.ChannelID || candidate.Account == "" || candidate.Account != quota.Account ||
		quota.Updated <= now.Add(-Horizon).Unix() || quota.Updated > now.Unix() {
		return
	}
	best := int64(math.MaxInt64)
	remaining := 1.0
	for _, window := range quota.Windows {
		if !window.matches(candidate) || window.ResetAt <= now.Unix() || window.Remaining < 0 || window.Remaining > 1 || math.IsNaN(window.Remaining) {
			continue
		}
		best = min(best, window.ResetAt)
		remaining = min(remaining, window.Remaining)
	}
	if best == math.MaxInt64 {
		return
	}
	report.ResetAt, report.Remaining, report.Ledger = best, &remaining, candidate.Ledger
	// Never rescue a degraded channel or spend a second, exhausted window.
	if report.Samples >= minimumSamples && report.Multiplier == 1 && remaining >= .10 && best <= now.Add(time.Hour).Unix() {
		report.Multiplier = 1.5
		report.Reasons = append(report.Reasons, "quota_reset")
	}
}

func (window Window) matches(candidate Candidate) bool {
	if window.Ledger != candidate.Ledger {
		return false
	}
	if window.Model != "" {
		return window.Model == candidate.Model
	}
	if window.Family != "" {
		return len(candidate.Model) > len(window.Family) && candidate.Model[:len(window.Family)+1] == window.Family+"-"
	}
	return true
}
