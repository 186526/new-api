package metrics

import (
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// The label names of the allowance series. The vector declarations and the
// deletion that keeps a label flip from leaving residue read them from the same
// place, so a rename cannot leave the two out of step.
const (
	labelChannel           = "channel"
	labelChannelConfigured = "channel_configured"
	labelScope             = "scope"
	labelWindow            = "window"
	labelShouldAlert       = "should_alert"

	channelConfiguredTrue  = "true"
	channelConfiguredFalse = "false"
)

// channelConfiguredValue is the value the channel_configured label carries on
// the upstream allowance series: "true" for a series that belongs to a channel
// New API still has, "false" for the allowance a configured account keeps
// reporting after its channel was removed. A dashboard filters on it to keep
// those orphan series out of the channel rows.
func channelConfiguredValue(configured bool) string {
	if configured {
		return channelConfiguredTrue
	}
	return channelConfiguredFalse
}

// oppositeChannelConfigured returns the value a flipped publish replaces, so the
// series left under the previous value can be deleted.
func oppositeChannelConfigured(configured string) string {
	if configured == channelConfiguredTrue {
		return channelConfiguredFalse
	}
	return channelConfiguredTrue
}

// shouldAlertValue is the value the should_alert label carries: "true" only for
// a channel that is still in service, "false" for one that is not (status 3, auto
// disabled) and for every series that belongs to no channel at all. The alert
// rules filter on it so a disabled channel's frozen balance of zero stops firing
// the low-balance alert.
func shouldAlertValue(inService bool) string {
	return channelConfiguredValue(inService)
}

var (
	upstreamQuotaRemainingRatio = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_quota_remaining_ratio",
		Help: "Remaining fraction of an upstream quota window, from 0 to 1.",
	}, []string{labelChannel, labelScope, labelWindow, labelChannelConfigured, labelShouldAlert})

	upstreamQuotaResetTimestamp = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_quota_reset_timestamp_seconds",
		Help: "Unix time at which an upstream quota window resets.",
	}, []string{labelChannel, labelScope, labelWindow, labelChannelConfigured, labelShouldAlert})

	upstreamQuotaRefreshTimestamp = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_quota_refresh_timestamp_seconds",
		Help: "Unix time of the last successful upstream quota lookup.",
	}, []string{labelChannel, labelChannelConfigured, labelShouldAlert})

	upstreamQuotaWindowSeries = newQuotaWindowSeries(upstreamQuotaRemainingRatio, upstreamQuotaResetTimestamp)
)

// QuotaWindow is one upstream quota window that reports a remaining fraction
// instead of a currency amount, such as the Antigravity account quota.
type QuotaWindow struct {
	Scope          string
	Window         string
	RemainingRatio float64
	ResetAt        time.Time
}

// quotaWindowKey identifies one allowance series of a channel: the scope and
// window labels together. It is comparable, so the series one channel left in a
// gauge vector can be held as a set keyed by it.
type quotaWindowKey struct {
	scope  string
	window string
}

// quotaWindowSeries keeps the ratio and reset vectors in step with the
// windows each channel reports. A GaugeVec never deletes a series by itself, so
// without the record below a window that a later tick stops reporting keeps
// publishing the figure it was last written with, and a dashboard reads it as a
// window that still holds allowance.
type quotaWindowSeries struct {
	ratios *prometheus.GaugeVec
	resets *prometheus.GaugeVec

	mu        sync.Mutex
	byChannel map[string]map[quotaWindowKey]struct{}
}

func newQuotaWindowSeries(ratios, resets *prometheus.GaugeVec) *quotaWindowSeries {
	return &quotaWindowSeries{
		ratios:    ratios,
		resets:    resets,
		byChannel: make(map[string]map[quotaWindowKey]struct{}),
	}
}

// publishWindow is one window of the current tick: the ratio every window
// carries, and the reset time a window may lack.
type publishWindow struct {
	key            quotaWindowKey
	remainingRatio float64
	// resetAt is published only when the upstream reported one, so a window
	// without a reset time keeps whatever the reset vector already held.
	resetAt time.Time
}

// publish writes the windows of one channel and deletes the ratio and reset
// series of every window the previous tick left that this one no longer
// reports, whichever channel_configured value they were written with. The lock
// spans the writes and the deletions, so two publishes of the same channel
// cannot leave the record describing a vector that the next deletion misses.
func (s *quotaWindowSeries) publish(channel, configured, shouldAlert string, windows []publishWindow) {
	current := make(map[quotaWindowKey]struct{}, len(windows))
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, window := range windows {
		current[window.key] = struct{}{}
		s.ratios.WithLabelValues(channel, window.key.scope, window.key.window, configured, shouldAlert).Set(window.remainingRatio)
		if !window.resetAt.IsZero() {
			s.resets.WithLabelValues(channel, window.key.scope, window.key.window, configured, shouldAlert).Set(float64(window.resetAt.Unix()))
		}
	}
	for key := range s.byChannel[channel] {
		if _, kept := current[key]; kept {
			continue
		}
		labels := prometheus.Labels{
			labelChannel: channel,
			labelScope:   key.scope,
			labelWindow:  key.window,
		}
		s.ratios.DeletePartialMatch(labels)
		s.resets.DeletePartialMatch(labels)
	}
	s.byChannel[channel] = current
}

// UpstreamQuota groups the quota windows of one channel together with the time
// they were read.
type UpstreamQuota struct {
	Channel     string
	Windows     []QuotaWindow
	RefreshedAt time.Time
	// ChannelOrphaned marks the allowance of a configured account that no
	// channel carries any more. Those windows still publish, labelled
	// channel_configured="false", so a dashboard can keep them out of the channel
	// rows while the account stays configured. A caller that read the windows
	// from a channel it holds leaves it false, which publishes "true".
	ChannelOrphaned bool
	// Status is the channels.status of the channel the windows were read from,
	// 0 when the caller holds no channel. Only the in-service status lets the
	// should_alert label say "true"; see channelInService.
	Status int
}

// ObserveUpstreamQuota publishes a successful quota lookup. The refresh
// timestamp is published only here, so a channel whose lookup keeps failing
// shows an ageing timestamp instead of a fresh one.
func ObserveUpstreamQuota(quota UpstreamQuota) {
	if quota.Channel == "" {
		return
	}
	configured := channelConfiguredValue(!quota.ChannelOrphaned)
	shouldAlert := shouldAlertValue(channelInService(quota.Status, quota.ChannelOrphaned))
	worst := make(map[string]QuotaWindow, len(quota.Windows))
	for _, window := range quota.Windows {
		if window.Scope == "" || window.Window == "" {
			continue
		}
		key := window.Scope + "\x00" + window.Window
		if seen, exists := worst[key]; !exists || window.RemainingRatio < seen.RemainingRatio {
			worst[key] = window
		}
	}
	// The label belongs to the channel, not to a window, so the opposite value is
	// deleted for the whole channel before anything is written. A window can flip
	// on its own: the console fallback reports only the Vibe allowance when the
	// subscription page omits api_budget, so the api window can disappear while
	// the rest of the channel stays live, and the flip deletion alone would leave
	// it behind under the value it was last written with.
	//
	// The per-window deletion behind it reaches the other case: a window that
	// simply stops being reported, with no label flip at all — an Antigravity
	// group the upstream stops offering, a Mistral api_budget that reaches zero.
	// The trackers remember what this channel last left in each vector, so the
	// deletion is driven by the (scope, window) set of this tick rather than by
	// the label.
	//
	// Nothing is deleted when this tick publishes no window: a channel with
	// nothing publishable has no information about its windows this time, and
	// dropping the last figure would show it as gone rather than as unread.
	//
	// The should_alert label flips when a channel is auto disabled or re-enabled,
	// so its opposite value is deleted the same way; the caller reads the status
	// from the channel row on every tick, which is what makes the new value the
	// one that survives.
	if len(worst) > 0 {
		channelLabels := prometheus.Labels{labelChannel: quota.Channel}
		dropFlippedConfiguredSeries(upstreamQuotaRemainingRatio, configured, channelLabels)
		dropFlippedConfiguredSeries(upstreamQuotaResetTimestamp, configured, channelLabels)
		dropFlippedSeries(upstreamQuotaRemainingRatio, labelShouldAlert, shouldAlert, channelLabels)
		dropFlippedSeries(upstreamQuotaResetTimestamp, labelShouldAlert, shouldAlert, channelLabels)

		windows := make([]publishWindow, 0, len(worst))
		for _, window := range worst {
			windows = append(windows, publishWindow{
				key:            quotaWindowKey{scope: window.Scope, window: window.Window},
				remainingRatio: window.RemainingRatio,
				resetAt:        window.ResetAt,
			})
		}
		upstreamQuotaWindowSeries.publish(quota.Channel, configured, shouldAlert, windows)
	}
	if !quota.RefreshedAt.IsZero() {
		refreshLabels := prometheus.Labels{labelChannel: quota.Channel}
		dropFlippedConfiguredSeries(upstreamQuotaRefreshTimestamp, configured, refreshLabels)
		dropFlippedSeries(upstreamQuotaRefreshTimestamp, labelShouldAlert, shouldAlert, refreshLabels)
		upstreamQuotaRefreshTimestamp.WithLabelValues(quota.Channel, configured, shouldAlert).Set(float64(quota.RefreshedAt.Unix()))
	}
}

// dropFlippedConfiguredSeries deletes the series a previous publish left under
// the other channel_configured value. A GaugeVec keeps every series it ever
// created, so without the deletion a label flip leaves both values behind
// forever: the orphan series would outlive the channel that came back, and a
// dashboard filtering on channel_configured would keep excluding it.
func dropFlippedConfiguredSeries(vec *prometheus.GaugeVec, configured string, series prometheus.Labels) {
	labels := prometheus.Labels{
		labelChannelConfigured: oppositeChannelConfigured(configured),
	}
	for name, value := range series {
		labels[name] = value
	}
	vec.DeletePartialMatch(labels)
}

// dropFlippedSeries deletes the series a previous publish left under the other
// value of a binary label. A disabled channel's balance keeps being read, so
// without the deletion the series written while it was in service would stay
// behind with should_alert="true" and the alert would never stop firing.
func dropFlippedSeries(vec *prometheus.GaugeVec, label, value string, series prometheus.Labels) {
	labels := prometheus.Labels{label: oppositeChannelConfigured(value)}
	for name, extra := range series {
		labels[name] = extra
	}
	vec.DeletePartialMatch(labels)
}

// inServiceChannelStatus is the channels.status of a channel that serves
// requests. The metrics package cannot import constant, so the value is pinned
// here; pkg/metrics tests assert it against common.ChannelStatusEnabled.
const inServiceChannelStatus = 1

// channelInService reports whether a channel with the given status should raise
// alerts. A series that belongs to no channel never should.
func channelInService(status int, orphaned bool) bool {
	return !orphaned && status == inServiceChannelStatus
}
