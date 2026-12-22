package metrics

import (
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	channelBalanceUSD = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_channel_balance_usd",
		Help: "Remaining upstream credit of a channel, in US dollars.",
	}, []string{labelChannel, labelChannelConfigured, labelShouldAlert})

	upstreamCreditsUsedUSD = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_credits_used_usd",
		Help: "Upstream credit consumed in a rolling window, in US dollars.",
	}, []string{"channel", "window"})

	upstreamCreditsCapUSD = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_credits_cap_usd",
		Help: "Upstream credit cap of a rolling window, in US dollars.",
	}, []string{"channel", "window"})

	upstreamCreditsResetTimestamp = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_credits_reset_timestamp_seconds",
		Help: "Unix time at which the upstream rolling window resets.",
	}, []string{"channel", "window"})

	upstreamCreditsRefreshTimestamp = prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "newapi_upstream_credits_refresh_timestamp_seconds",
		Help: "Unix time of the last successful upstream credit lookup.",
	}, []string{"channel"})
)

// CreditsWindow is one rolling usage window an upstream reports. A window
// without a cap carries no usable ratio, so it is not published.
type CreditsWindow struct {
	Name    string
	UsedUSD float64
	CapUSD  float64
	ResetAt time.Time
}

// ChannelBalance is one channel's remaining upstream credit together with the
// rolling windows the upstream reports for it.
type ChannelBalance struct {
	Channel      string
	RemainingUSD float64
	Windows      []CreditsWindow
	RefreshedAt  time.Time
	// Status is the channels.status of the channel the balance was read from.
	// An auto-disabled channel (status 3) keeps being swept, and its frozen
	// balance still publishes, but under should_alert="false".
	Status int
}

// setChannelBalance writes one balance series, deleting the series left under
// the other should_alert value first. The status is read from the channel row on
// every refresh, so a channel that flips between in service and disabled leaves
// only the series of its current state behind.
func setChannelBalance(channel string, shouldAlert string, remainingUSD float64) {
	if channel == "" {
		return
	}
	// Every balance series is published from a channel New API holds, so the
	// channel_configured label keeps its single value here. The label exists so a
	// dashboard can filter the whole upstream-allowance family the same way.
	dropFlippedSeries(channelBalanceUSD, labelShouldAlert, shouldAlert, prometheus.Labels{labelChannel: channel})
	channelBalanceUSD.WithLabelValues(channel, channelConfiguredValue(true), shouldAlert).Set(remainingUSD)
}

// ObserveChannelBalanceUSD publishes the remaining balance of a channel whose
// upstream answers a balance query but reports no rolling windows, so every
// provider New API can query shows up next to the credit-reporting ones.
func ObserveChannelBalanceUSD(channelName string, channelID, status int, remainingUSD float64) {
	setChannelBalance(labelName(channelName, channelID), shouldAlertValue(channelInService(status, false)), remainingUSD)
}

// ObserveChannelBalance publishes a successful upstream credit lookup. The
// refresh timestamp is published only here, so a channel whose lookup keeps
// failing shows an ageing timestamp instead of a fresh one.
func ObserveChannelBalance(balance ChannelBalance) {
	if balance.Channel == "" {
		return
	}
	setChannelBalance(balance.Channel, shouldAlertValue(channelInService(balance.Status, false)), balance.RemainingUSD)
	for _, window := range balance.Windows {
		if window.Name == "" || window.CapUSD <= 0 {
			continue
		}
		upstreamCreditsUsedUSD.WithLabelValues(balance.Channel, window.Name).Set(window.UsedUSD)
		upstreamCreditsCapUSD.WithLabelValues(balance.Channel, window.Name).Set(window.CapUSD)
		if !window.ResetAt.IsZero() {
			upstreamCreditsResetTimestamp.WithLabelValues(balance.Channel, window.Name).Set(float64(window.ResetAt.Unix()))
		}
	}
	if !balance.RefreshedAt.IsZero() {
		upstreamCreditsRefreshTimestamp.WithLabelValues(balance.Channel).Set(float64(balance.RefreshedAt.Unix()))
	}
}
