package metrics

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

var (
	upstreamProbeSeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_upstream_probe_seconds",
		Help:    "Time from probe start to the first response byte of the Mistral chat endpoint, by channel.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
	}, []string{"channel", "model", "status"})

	upstreamProbeEnvoySeconds = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "newapi_upstream_probe_envoy_seconds",
		Help:    "The x-envoy-upstream-service-time the Mistral edge reports for a probe.",
		Buckets: []float64{0.1, 0.25, 0.5, 1, 2, 5, 10, 30, 60, 120, 300},
	}, []string{"channel"})

	upstreamProbeStatusTotal = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "newapi_upstream_probe_status_total",
		Help: "Mistral probe outcomes by HTTP status; transport failures use status 0.",
	}, []string{"channel", "status"})
)

// UpstreamProbe is one direct call to the Mistral chat endpoint. Status is zero
// when the request never received a response.
type UpstreamProbe struct {
	ChannelID   int
	ChannelName string
	Model       string
	Status      int
	Duration    time.Duration
	// EnvoyService is the service time the edge reported; HasEnvoyService is
	// false when the response carried no such header.
	EnvoyService    time.Duration
	HasEnvoyService bool
}

func ObserveUpstreamProbe(probe UpstreamProbe) {
	channel := labelName(probe.ChannelName, probe.ChannelID)
	status := strconv.Itoa(probe.Status)
	upstreamProbeSeconds.WithLabelValues(channel, probe.Model, status).Observe(probe.Duration.Seconds())
	upstreamProbeStatusTotal.WithLabelValues(channel, status).Inc()
	if probe.HasEnvoyService {
		upstreamProbeEnvoySeconds.WithLabelValues(channel).Observe(probe.EnvoyService.Seconds())
	}
}
